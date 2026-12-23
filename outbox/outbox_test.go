package outbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/testenv"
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
	natsEnv.Stop()
	os.Exit(code)
}

// newTable creates an empty outbox table with CreateTable for the test and
// returns its store.
func newTable(t *testing.T) (*gorm.DB, *Store) {
	t.Helper()
	db := mysql.DB(t)
	name := fmt.Sprintf("outbox_t%d", tables.Add(1))
	require.NoError(t, CreateTable(db, name))
	return db, NewStore(name, nil)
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
	require.NoError(t, err)
}

// pending returns the topics not yet handled, in ID order.
func pending(t *testing.T, db *gorm.DB, s *Store) []string {
	t.Helper()
	var topics []string
	require.NoError(t, db.Table(s.Table()).Where("published_at IS NULL").Order("id").Pluck("topic", &topics).Error)
	return topics
}

func count(t *testing.T, db *gorm.DB, s *Store) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Table(s.Table()).Count(&n).Error)
	return n
}

func topicsOf(msgs []*Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Topic)
	}
	return out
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
		require.NoError(t, s.Add(tx, "rolled-back", []byte("x")))
		return errors.New("roll back")
	})
	assert.Equal(t, []string{"a"}, pending(t, db, s))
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
	require.NoError(t, err)
	var got []*Message
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		got, err = s.LockPending(tx, 10)
		return err
	})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, binary, got[0].Payload)
	assert.Empty(t, got[1].Payload)
}

func TestJSONPayloadReadableInSQL(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	var topic string
	err := db.Table(s.Table()).Select("JSON_UNQUOTE(JSON_EXTRACT(CONVERT(payload USING utf8mb4), '$.topic'))").Scan(&topic).Error
	require.NoError(t, err)
	assert.Equal(t, "a", topic)
}

func TestProcessBatchHandsOverInOrderOnce(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	h := &recorder{ok: -1}
	w := newWorker(t, db, s, Config{BatchSize: 10}, h)

	n, err := processBatch(w)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, []string{"a", "b", "c"}, h.seen)
	assert.Empty(t, pending(t, db, s))

	n, err = processBatch(w)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "the second batch is empty")
	assert.Equal(t, []string{"a", "b", "c"}, h.seen)
}

func TestProcessBatchMarksWhatTheHandlerFinished(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c")
	h := &recorder{ok: 1, err: errors.New("b failed")}
	w := newWorker(t, db, s, Config{BatchSize: 10}, h)

	n, err := processBatch(w)
	require.Error(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"b", "c"}, pending(t, db, s))

	h.ok, h.err = -1, nil
	n, err = processBatch(w)
	require.NoError(t, err, "retry")
	assert.Equal(t, 2, n)
	assert.Equal(t, []string{"a", "b", "c"}, h.seen)
}

func TestProcessBatchClampsTheHandlersCount(t *testing.T) {
	for name, n := range map[string]int{"negative": -3, "too many": 99} {
		t.Run(name, func(t *testing.T) {
			db, s := newTable(t)
			add(t, db, s, "a", "b")
			h := HandlerFunc(func(context.Context, []*Message) (int, error) { return n, nil })
			got, err := processBatch(newWorker(t, db, s, Config{BatchSize: 10}, h))
			require.NoError(t, err)
			assert.Equal(t, min(max(n, 0), 2), got)
		})
	}
}

func TestDrainContinuesWhileBatchesAreFull(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d", "e")
	h := &recorder{ok: -1}
	newWorker(t, db, s, Config{BatchSize: 2}, h).Drain(context.Background())
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, h.seen)
	assert.Empty(t, pending(t, db, s))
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
	assert.Equal(t, 1, calls, "the handler is called once")
	assert.Equal(t, []string{"c", "d"}, pending(t, db, s))
}

func TestLockPendingSkipsLockedRows(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a", "b", "c", "d")

	tx1 := db.Begin()
	defer tx1.Rollback()
	held, err := s.LockPending(tx1, 2)
	require.NoError(t, err)
	require.Len(t, held, 2)

	tx2 := db.Begin()
	defer tx2.Rollback()
	rest, err := s.LockPending(tx2, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"c", "d"}, topicsOf(rest), "tx2 skips the rows tx1 holds")
}

func TestPurgeDeletesExpiredHandledRows(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "old1", "old2", "old3", "recent", "pending")
	now := time.Now()
	set := func(topic string, at time.Time) {
		require.NoError(t, db.Table(s.Table()).Where("topic = ?", topic).Update("published_at", at).Error)
	}
	for _, topic := range []string{"old1", "old2", "old3"} {
		set(topic, now.Add(-8*24*time.Hour))
	}
	set("recent", now.Add(-time.Hour))

	w := newWorker(t, db, s, Config{PurgeBatch: 2}, &recorder{ok: -1})
	n, err := w.Purge(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	var left []string
	require.NoError(t, db.Table(s.Table()).Order("id").Pluck("topic", &left).Error)
	assert.Equal(t, []string{"recent", "pending"}, left)
}

func TestNegativeRetentionKeepsEverything(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "a")
	require.NoError(t, db.Table(s.Table()).Where("1 = 1").Update("published_at", time.Now().Add(-365*24*time.Hour)).Error)
	w := newWorker(t, db, s, Config{Retention: -1}, &recorder{ok: -1})
	n, err := w.Purge(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
	assert.EqualValues(t, 1, count(t, db, s))
}

func TestWorkerProcessesAndPurgesUntilClosed(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "new", "old")
	require.NoError(t, db.Table(s.Table()).Where("topic = ?", "old").Update("published_at", time.Now().Add(-8*24*time.Hour)).Error)
	w := newWorker(t, db, s, Config{Interval: 20 * time.Millisecond, PurgeInterval: 20 * time.Millisecond}, &syncRecorder{})
	go w.Start()
	assert.Eventually(t, func() bool { return len(pending(t, db, s)) == 0 && count(t, db, s) == 1 },
		5*time.Second, 20*time.Millisecond, "new handled and old purged")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, w.Close(ctx))
}

func TestCreateAndDropTable(t *testing.T) {
	db := mysql.DB(t)
	name := fmt.Sprintf("outbox_t%d", tables.Add(1))
	require.NoError(t, CreateTable(db, name))
	type column struct{ Name, Type, Nullable string }
	var cols []column
	err := db.Raw(`SELECT column_name AS name, column_type AS type, is_nullable AS nullable
		FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ?
		ORDER BY ordinal_position`, name).Scan(&cols).Error
	require.NoError(t, err)
	want := []column{
		{"id", "bigint unsigned", "NO"}, {"topic", "varchar(64)", "NO"}, {"payload", "mediumblob", "NO"},
		{"created_at", "datetime(3)", "NO"}, {"published_at", "datetime(3)", "YES"},
	}
	assert.Equal(t, want, cols)
	type indexCol struct {
		Index string
		Seq   int
		Col   string
	}
	var idx []indexCol
	err = db.Raw(`SELECT index_name AS `+"`index`"+`, seq_in_index AS seq, column_name AS col
		FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ?
		ORDER BY index_name, seq_in_index`, name).Scan(&idx).Error
	require.NoError(t, err)
	wantIdx := []indexCol{ // information_schema sorts case-insensitively
		{"idx_" + name + "_published_at", 1, "published_at"},
		{"idx_" + name + "_topic_published_at", 1, "topic"},
		{"idx_" + name + "_topic_published_at", 2, "published_at"},
		{"PRIMARY", 1, "id"},
	}
	assert.Equal(t, wantIdx, idx)
	assert.Error(t, CreateTable(db, name), "creating an existing table fails, not changes it")
	require.NoError(t, DropTable(db, name))
	assert.False(t, db.Migrator().HasTable(name), "the table is dropped")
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
