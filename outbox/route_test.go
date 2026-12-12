package outbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

func TestNewWorkerChecksRoutes(t *testing.T) {
	db := func() *gorm.DB { return nil }
	s := NewStore("")
	h := &recorder{ok: -1}
	for name, routes := range map[string][]Route{
		"no route":      nil,
		"no handler":    {{Topics: []string{"a"}}},
		"topic twice":   {{Topics: []string{"a"}, Handler: h}, {Topics: []string{"b", "a"}, Handler: h}},
		"two catch-all": {{Handler: h}, {Handler: h}},
	} {
		if _, err := NewWorker(s, Config{}, db, zap.NewNop(), routes...); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := NewWorker(nil, Config{}, db, zap.NewNop(), Route{Handler: h}); err == nil {
		t.Error("no store: want an error")
	}
}

func TestRoutesSplitTopics(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event.a", "sms", "event.b", "mail")
	mail, sms, rest := &recorder{ok: -1}, &recorder{ok: -1}, &recorder{ok: -1}
	w, err := NewWorker(s, Config{}, func() *gorm.DB { return db }, zap.NewNop(),
		Route{Topics: []string{"mail"}, Handler: mail},
		Route{Handler: rest},
		Route{Topics: []string{"sms"}, Handler: sms},
	)
	if err != nil {
		t.Fatal(err)
	}
	w.Drain(context.Background())
	equal(t, "mail route", mail.seen, []string{"mail", "mail"})
	equal(t, "sms route", sms.seen, []string{"sms"})
	equal(t, "catch-all route", rest.seen, []string{"event.a", "event.b"})
	equal(t, "pending", pending(t, db, s), nil)
}

func TestUnroutedTopicsStayPending(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "other")
	mail := &recorder{ok: -1}
	w, err := NewWorker(s, Config{}, func() *gorm.DB { return db }, zap.NewNop(),
		Route{Topics: []string{"mail"}, Handler: mail})
	if err != nil {
		t.Fatal(err)
	}
	w.Drain(context.Background())
	equal(t, "pending", pending(t, db, s), []string{"other"})
}

// A route stuck on more messages than a batch holds must not hold back the
// others.
func TestAStuckRouteDoesNotHoldBackOthers(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "mail", "mail", "mail", "event")
	stuck := &recorder{ok: 0, err: errors.New("smtp down")}
	events := &recorder{ok: -1}
	w, err := NewWorker(s, Config{BatchSize: 2}, func() *gorm.DB { return db }, zap.NewNop(),
		Route{Topics: []string{"mail"}, Handler: stuck},
		Route{Handler: events},
	)
	if err != nil {
		t.Fatal(err)
	}
	w.Drain(context.Background())
	equal(t, "events", events.seen, []string{"event"})
	equal(t, "pending", pending(t, db, s), []string{"mail", "mail", "mail", "mail"})
}

func TestRouteBatchSizeOverridesConfig(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "mail", "mail")
	var sizes []int
	h := HandlerFunc(func(_ context.Context, msgs []*Message) (int, error) {
		sizes = append(sizes, len(msgs))
		return len(msgs), nil
	})
	w, err := NewWorker(s, Config{BatchSize: 100}, func() *gorm.DB { return db }, zap.NewNop(),
		Route{Topics: []string{"mail"}, Handler: h, BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.Drain(context.Background())
	if fmt.Sprint(sizes) != "[1 1 1]" { // the empty look after them calls no handler
		t.Fatalf("batch sizes %v, want [1 1 1]", sizes)
	}
}

func TestWorkerRunsRoutesUntilClosed(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event")
	mail, events := &syncRecorder{}, &syncRecorder{}
	w, err := NewWorker(s, Config{Interval: 20 * time.Millisecond}, func() *gorm.DB { return db }, zap.NewNop(),
		Route{Topics: []string{"mail"}, Handler: mail},
		Route{Handler: events},
	)
	if err != nil {
		t.Fatal(err)
	}
	if w.Name() == "" {
		t.Fatal("a lifecycle server needs a name")
	}
	go w.Start()
	deadline := time.Now().Add(5 * time.Second)
	for len(pending(t, db, s)) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(append(mail.topics(), events.topics()...), ","); got != "mail,event" {
		t.Fatalf("handled %q", got)
	}
}
