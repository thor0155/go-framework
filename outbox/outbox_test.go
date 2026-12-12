package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thor0155/go-framework/internal/testenv"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var (
	mysql  testenv.MySQL
	tables atomic.Int64 // names each test's table
)

func TestMain(m *testing.M) {
	code := m.Run()
	mysql.Stop()
	os.Exit(code)
}

// newTable creates an empty outbox table for the test and returns its store.
func newTable(t *testing.T) (*gorm.DB, *Store) {
	t.Helper()
	db := mysql.DB(t)
	name := fmt.Sprintf("outbox_t%d", tables.Add(1))
	ddl := "CREATE TABLE " + name + ` (
		id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
		topic VARCHAR(64) NOT NULL,
		payload JSON NOT NULL,
		created_at DATETIME(3) NOT NULL,
		published_at DATETIME(3) NULL,
		INDEX (published_at))`
	if err := db.Exec("DROP TABLE IF EXISTS " + name).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(ddl).Error; err != nil {
		t.Fatal(err)
	}
	return db, NewStore(name)
}

func add(t *testing.T, db *gorm.DB, s *Store, topics ...string) {
	t.Helper()
	err := db.Transaction(func(tx *gorm.DB) error {
		for i, topic := range topics {
			if err := s.Add(tx, topic, map[string]int{"n": i}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pending returns the topics not yet published, in ID order.
func pending(t *testing.T, db *gorm.DB, s *Store) []string {
	t.Helper()
	var topics []string
	if err := db.Table(s.Table()).Where("published_at IS NULL").Order("id").Pluck("topic", &topics).Error; err != nil {
		t.Fatal(err)
	}
	return topics
}

type fakePub struct {
	sent     []string
	failAt   int // the publish call (1-based) that fails; 0 never
	calls    int
	flushErr error
}

func (p *fakePub) Publish(subject string, _ []byte) error {
	p.calls++
	if p.calls == p.failAt {
		return errors.New("publish down")
	}
	p.sent = append(p.sent, subject)
	return nil
}

func (p *fakePub) FlushTimeout(time.Duration) error { return p.flushErr }

func newWorker(db *gorm.DB, s *Store, batch int, pub Publisher) *Worker {
	return NewWorker(Config{Table: s.Table(), BatchSize: batch},
		func() *gorm.DB { return db }, func() Publisher { return pub }, zap.NewNop())
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestAddIsPartOfTheTransaction(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	_ = db.Transaction(func(tx *gorm.DB) error {
		if err := s.Add(tx, "rolled-back", 1); err != nil {
			t.Fatal(err)
		}
		return errors.New("roll back")
	})
	equal(t, "pending", pending(t, db, s), []string{"a"})

	var m Message
	if err := db.Table(s.Table()).Take(&m).Error; err != nil {
		t.Fatal(err)
	}
	var payload map[string]int
	if err := json.Unmarshal([]byte(m.Payload), &payload); err != nil || payload["n"] != 0 {
		t.Fatalf("payload %q: %v", m.Payload, err)
	}
}

func TestPublishBatchPublishesInOrderOnce(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	pub := &fakePub{}
	w := newWorker(db, s, 10, pub)

	n, err := w.PublishBatch(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	equal(t, "sent", pub.sent, []string{"a", "b", "c"})
	equal(t, "pending", pending(t, db, s), nil)

	if n, err = w.PublishBatch(context.Background()); err != nil || n != 0 {
		t.Fatalf("second batch n=%d err=%v", n, err)
	}
	equal(t, "sent", pub.sent, []string{"a", "b", "c"})
}

func TestPublishBatchKeepsWhatWasSent(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	pub := &fakePub{failAt: 2}
	w := newWorker(db, s, 10, pub)

	if n, err := w.PublishBatch(context.Background()); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	equal(t, "pending", pending(t, db, s), []string{"b", "c"})

	if n, err := w.PublishBatch(context.Background()); err != nil || n != 2 {
		t.Fatalf("retry n=%d err=%v", n, err)
	}
	equal(t, "sent", pub.sent, []string{"a", "b", "c"})
}

func TestPublishBatchMarksNothingUnconfirmed(t *testing.T) {
	for name, pub := range map[string]Publisher{
		"first publish fails": &fakePub{failAt: 1},
		"flush fails":         &fakePub{flushErr: errors.New("flush timeout")},
		"not connected":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			db, s := newTable(t)
			add(t, db, s, "a", "b")
			if n, err := newWorker(db, s, 10, pub).PublishBatch(context.Background()); err == nil || n != 0 {
				t.Fatalf("n=%d err=%v, want an error", n, err)
			}
			equal(t, "pending", pending(t, db, s), []string{"a", "b"})
		})
	}
}

func TestDrainContinuesWhileBatchesAreFull(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d", "e")
	pub := &fakePub{}
	newWorker(db, s, 2, pub).Drain(context.Background())
	equal(t, "sent", pub.sent, []string{"a", "b", "c", "d", "e"})
	equal(t, "pending", pending(t, db, s), nil)
}

func TestLockPendingSkipsLockedRows(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d")

	tx1 := db.Begin()
	defer tx1.Rollback()
	held, err := s.LockPending(tx1, 2)
	if err != nil || len(held) != 2 {
		t.Fatalf("tx1 locked %d: %v", len(held), err)
	}

	tx2 := db.Begin()
	defer tx2.Rollback()
	rest, err := s.LockPending(tx2, 10)
	if err != nil {
		t.Fatal(err)
	}
	var topics []string
	for _, m := range rest {
		topics = append(topics, m.Topic)
	}
	equal(t, "tx2 locked", topics, []string{"c", "d"})
}

func TestWorkerRunsUntilClosed(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	pub := &fakePub{}
	w := NewWorker(Config{Table: s.Table(), Interval: 20 * time.Millisecond},
		func() *gorm.DB { return db }, func() Publisher { return pub }, zap.NewNop())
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
	equal(t, "pending", pending(t, db, s), nil)
}
