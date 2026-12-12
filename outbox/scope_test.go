package outbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestScopeRefusesOtherTopics(t *testing.T) {
	db, s := newTable(t)
	mail := s.Scope("mail.send", "mail.bounce")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := mail.Add(tx, "mail.send", []byte("{}")); err != nil {
			return err
		}
		if err := mail.Add(tx, "round.settled", []byte("{}")); err == nil {
			t.Error("a scope must refuse a topic it does not name")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "pending", pending(t, db, s), []string{"mail.send"})
	equal(t, "topics", mail.Topics(), []string{"mail.send", "mail.bounce"})
	if s.Topics() != nil || mail.Table() != s.Table() {
		t.Fatal("the whole table has no topics, and a scope keeps the table")
	}
}

func TestScopePanicsWithoutTopicsOrOnAScope(t *testing.T) {
	for name, f := range map[string]func(){
		"no topics":      func() { NewStore("").Scope() },
		"scope of scope": func() { NewStore("").Scope("a").Scope("a") },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("want a panic")
				}
			}()
			f()
		})
	}
}

func TestScopedWorkersSplitTopics(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event.a", "sms", "event.b", "mail")
	mail, events := &recorder{ok: -1}, &recorder{ok: -1}
	newWorker(t, db, s.Scope("mail"), Config{}, mail).Drain(context.Background())
	newWorker(t, db, s.Scope("event.a", "event.b"), Config{}, events).Drain(context.Background())
	equal(t, "mail worker", mail.seen, []string{"mail", "mail"})
	equal(t, "event worker", events.seen, []string{"event.a", "event.b"})
	equal(t, "pending", pending(t, db, s), []string{"sms"}) // in no scope
}

// A scope stuck on more messages than a batch holds must not hold back
// another.
func TestAStuckScopeDoesNotHoldBackOthers(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "mail", "mail", "mail", "event")
	stuck := &recorder{ok: 0, err: errors.New("smtp down")}
	events := &recorder{ok: -1}
	newWorker(t, db, s.Scope("mail"), Config{BatchSize: 2}, stuck).Drain(context.Background())
	newWorker(t, db, s.Scope("event"), Config{BatchSize: 2}, events).Drain(context.Background())
	equal(t, "events", events.seen, []string{"event"})
	equal(t, "pending", pending(t, db, s), []string{"mail", "mail", "mail", "mail"})
}

func TestScopedPurgeDeletesOnlyItsTopics(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event")
	if err := db.Table(s.Table()).Where("1 = 1").Update("published_at", time.Now().Add(-8*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if n, err := newWorker(t, db, s.Scope("mail"), Config{}, &recorder{ok: -1}).Purge(context.Background()); err != nil || n != 1 {
		t.Fatalf("purged %d: %v", n, err)
	}
	var left []string
	if err := db.Table(s.Table()).Pluck("topic", &left).Error; err != nil {
		t.Fatal(err)
	}
	equal(t, "left", left, []string{"event"})
}

func TestWorkerNamesItsScope(t *testing.T) {
	db, s := newTable(t)
	h := &recorder{ok: -1}
	if got := newWorker(t, db, s, Config{}, h).Name(); got != "outbox-worker" {
		t.Fatalf("whole table: %q", got)
	}
	if got := newWorker(t, db, s.Scope("a", "b"), Config{}, h).Name(); !strings.Contains(got, "a,b") {
		t.Fatalf("scope: %q", got)
	}
}
