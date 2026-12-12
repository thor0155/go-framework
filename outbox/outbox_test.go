package outbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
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

// newTable creates an empty outbox table with CreateTable for the test and
// returns its store.
func newTable(t *testing.T) (*gorm.DB, *Store) {
	t.Helper()
	db := mysql.DB(t)
	name := fmt.Sprintf("outbox_t%d", tables.Add(1))
	if err := CreateTable(db, name); err != nil {
		t.Fatal(err)
	}
	return db, NewStore(name)
}

func add(t *testing.T, db *gorm.DB, s *Store, topics ...string) {
	t.Helper()
	err := db.Transaction(func(tx *gorm.DB) error {
		for _, topic := range topics {
			if err := s.Add(tx, topic, []byte(`{"topic":"`+topic+`"}`)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pending returns the topics not yet handled, in ID order.
func pending(t *testing.T, db *gorm.DB, s *Store) []string {
	t.Helper()
	var topics []string
	if err := db.Table(s.Table()).Where("published_at IS NULL").Order("id").Pluck("topic", &topics).Error; err != nil {
		t.Fatal(err)
	}
	return topics
}

func count(t *testing.T, db *gorm.DB, s *Store) int64 {
	t.Helper()
	var n int64
	if err := db.Table(s.Table()).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func topicsOf(msgs []*Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Topic)
	}
	return out
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func newWorker(t *testing.T, db *gorm.DB, s *Store, cfg Config, h Handler) *Worker {
	t.Helper()
	return NewWorker(s, cfg, func() *gorm.DB { return db }, h, zap.NewNop())
}

func processBatch(w *Worker) (int, error) { return w.ProcessBatch(context.Background()) }

// recorder handles the first `ok` messages of each call (all when ok < 0)
// and fails with err.
type recorder struct {
	seen []string
	ok   int
	err  error
}

func (r *recorder) Handle(_ context.Context, msgs []*Message) (int, error) {
	n := len(msgs)
	if r.ok >= 0 && r.ok < n {
		n = r.ok
	}
	r.seen = append(r.seen, topicsOf(msgs[:n])...)
	return n, r.err
}

func TestAddIsPartOfTheTransaction(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	_ = db.Transaction(func(tx *gorm.DB) error {
		if err := s.Add(tx, "rolled-back", []byte("x")); err != nil {
			t.Fatal(err)
		}
		return errors.New("roll back")
	})
	equal(t, "pending", pending(t, db, s), []string{"a"})
}

func TestPayloadIsStoredAsIs(t *testing.T) {
	db, s := newTable(t)
	binary := []byte{0x82, 0xa1, 'n', 0x01, 0xff, 0x00, 0xc0} // not UTF-8
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := s.Add(tx, "bin", binary); err != nil {
			return err
		}
		return s.Add(tx, "empty", nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []*Message
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		got, err = s.LockPending(tx, 10)
		return err
	})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d: %v", len(got), err)
	}
	if !bytes.Equal(got[0].Payload, binary) || len(got[1].Payload) != 0 {
		t.Fatalf("payloads %x, %x", got[0].Payload, got[1].Payload)
	}
}

func TestJSONPayloadReadableInSQL(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	var topic string
	err := db.Table(s.Table()).Select("JSON_UNQUOTE(JSON_EXTRACT(CONVERT(payload USING utf8mb4), '$.topic'))").Scan(&topic).Error
	if err != nil || topic != "a" {
		t.Fatalf("topic %q: %v", topic, err)
	}
}

func TestProcessBatchHandsOverInOrderOnce(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	h := &recorder{ok: -1}
	w := newWorker(t, db, s, Config{BatchSize: 10}, h)

	if n, err := processBatch(w); err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	equal(t, "handled", h.seen, []string{"a", "b", "c"})
	equal(t, "pending", pending(t, db, s), nil)

	if n, err := processBatch(w); err != nil || n != 0 {
		t.Fatalf("second batch n=%d err=%v", n, err)
	}
	equal(t, "handled", h.seen, []string{"a", "b", "c"})
}

func TestProcessBatchMarksWhatTheHandlerFinished(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	h := &recorder{ok: 1, err: errors.New("b failed")}
	w := newWorker(t, db, s, Config{BatchSize: 10}, h)

	if n, err := processBatch(w); err == nil || n != 1 {
		t.Fatalf("n=%d err=%v, want 1 and the error", n, err)
	}
	equal(t, "pending", pending(t, db, s), []string{"b", "c"})

	h.ok, h.err = -1, nil
	if n, err := processBatch(w); err != nil || n != 2 {
		t.Fatalf("retry n=%d err=%v", n, err)
	}
	equal(t, "handled", h.seen, []string{"a", "b", "c"})
}

func TestProcessBatchClampsTheHandlersCount(t *testing.T) {
	for name, n := range map[string]int{"negative": -3, "too many": 99} {
		t.Run(name, func(t *testing.T) {
			db, s := newTable(t)
			add(t, db, s, "a", "b")
			h := HandlerFunc(func(context.Context, []*Message) (int, error) { return n, nil })
			got, err := processBatch(newWorker(t, db, s, Config{BatchSize: 10}, h))
			if err != nil {
				t.Fatal(err)
			}
			if want := min(max(n, 0), 2); got != want {
				t.Fatalf("done %d, want %d", got, want)
			}
		})
	}
}

func TestDrainContinuesWhileBatchesAreFull(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d", "e")
	h := &recorder{ok: -1}
	newWorker(t, db, s, Config{BatchSize: 2}, h).Drain(context.Background())
	equal(t, "handled", h.seen, []string{"a", "b", "c", "d", "e"})
	equal(t, "pending", pending(t, db, s), nil)
}

func TestDrainStopsOnAnError(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d")
	calls := 0
	h := HandlerFunc(func(_ context.Context, msgs []*Message) (int, error) {
		calls++
		return len(msgs), errors.New("logged, then stop")
	})
	newWorker(t, db, s, Config{BatchSize: 2}, h).Drain(context.Background())
	if calls != 1 {
		t.Fatalf("handler called %d times, want 1", calls)
	}
	equal(t, "pending", pending(t, db, s), []string{"c", "d"})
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
	equal(t, "tx2 locked", topicsOf(rest), []string{"c", "d"})
}

func TestPurgeDeletesExpiredHandledRows(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "old1", "old2", "old3", "recent", "pending")
	now := time.Now()
	set := func(topic string, at time.Time) {
		if err := db.Table(s.Table()).Where("topic = ?", topic).Update("published_at", at).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, topic := range []string{"old1", "old2", "old3"} {
		set(topic, now.Add(-8*24*time.Hour))
	}
	set("recent", now.Add(-time.Hour))

	w := newWorker(t, db, s, Config{PurgeBatch: 2}, &recorder{ok: -1})
	if n, err := w.Purge(context.Background()); err != nil || n != 3 {
		t.Fatalf("purged %d: %v", n, err)
	}
	var left []string
	if err := db.Table(s.Table()).Order("id").Pluck("topic", &left).Error; err != nil {
		t.Fatal(err)
	}
	equal(t, "left", left, []string{"recent", "pending"})
}

func TestNegativeRetentionKeepsEverything(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	if err := db.Table(s.Table()).Where("1 = 1").Update("published_at", time.Now().Add(-365*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	w := newWorker(t, db, s, Config{Retention: -1}, &recorder{ok: -1})
	if n, err := w.Purge(context.Background()); err != nil || n != 0 || count(t, db, s) != 1 {
		t.Fatalf("purged %d: %v", n, err)
	}
}

func TestWorkerProcessesAndPurgesUntilClosed(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "new", "old")
	if err := db.Table(s.Table()).Where("topic = ?", "old").Update("published_at", time.Now().Add(-8*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	w := newWorker(t, db, s, Config{Interval: 20 * time.Millisecond, PurgeInterval: 20 * time.Millisecond}, &syncRecorder{})
	go w.Start()
	deadline := time.Now().Add(5 * time.Second)
	for (len(pending(t, db, s)) > 0 || count(t, db, s) > 1) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pending(t, db, s)) != 0 || count(t, db, s) != 1 {
		t.Fatalf("pending %v, rows %d; want new handled and old purged", pending(t, db, s), count(t, db, s))
	}
}

func TestCreateAndDropTable(t *testing.T) {
	db := mysql.DB(t)
	name := fmt.Sprintf("outbox_t%d", tables.Add(1))
	if err := CreateTable(db, name); err != nil {
		t.Fatal(err)
	}
	type column struct{ Name, Type, Nullable string }
	var cols []column
	err := db.Raw(`SELECT column_name AS name, column_type AS type, is_nullable AS nullable
		FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ?
		ORDER BY ordinal_position`, name).Scan(&cols).Error
	if err != nil {
		t.Fatal(err)
	}
	want := []column{
		{"id", "bigint unsigned", "NO"}, {"topic", "varchar(64)", "NO"}, {"payload", "mediumblob", "NO"},
		{"created_at", "datetime(3)", "NO"}, {"published_at", "datetime(3)", "YES"},
	}
	if fmt.Sprint(cols) != fmt.Sprint(want) {
		t.Fatalf("columns %v, want %v", cols, want)
	}
	type indexCol struct {
		Index string
		Seq   int
		Col   string
	}
	var idx []indexCol
	err = db.Raw(`SELECT index_name AS `+"`index`"+`, seq_in_index AS seq, column_name AS col
		FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ?
		ORDER BY index_name, seq_in_index`, name).Scan(&idx).Error
	if err != nil {
		t.Fatal(err)
	}
	wantIdx := []indexCol{ // information_schema sorts case-insensitively
		{"idx_" + name + "_published_at", 1, "published_at"},
		{"idx_" + name + "_topic_published_at", 1, "topic"},
		{"idx_" + name + "_topic_published_at", 2, "published_at"},
		{"PRIMARY", 1, "id"},
	}
	if fmt.Sprint(idx) != fmt.Sprint(wantIdx) {
		t.Fatalf("indexes %v, want %v", idx, wantIdx)
	}
	if err := CreateTable(db, name); err == nil {
		t.Fatal("creating an existing table must fail, not change it")
	}
	if err := DropTable(db, name); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasTable(name) {
		t.Fatal("table still exists")
	}
}

// syncRecorder is a recorder safe for the Worker's concurrent loops.
type syncRecorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *syncRecorder) Handle(_ context.Context, msgs []*Message) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, topicsOf(msgs)...)
	return len(msgs), nil
}

func (r *syncRecorder) topics() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}
