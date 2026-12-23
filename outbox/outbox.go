// Package outbox is a transactional outbox: messages are written to a table in
// the same transaction as the business change they describe, and a Worker
// hands them to a Handler afterwards: publishing to NATS JetStream (JetStreamHandler) or any
// other processing. A message therefore exists if and only if its change
// committed.
//
// A service has one outbox table and one Store for it. With one Worker, build
// it from that Store: it handles every topic. When parts of the service handle
// their messages differently, give each part a Scope of the Store, naming its
// topics, and a Worker of its own built from that scope:
//
//	store := outbox.NewStore(outbox.DefaultTable)
//	mail := store.Scope("mail.send")   // Add refuses other topics
//	mailWorker := outbox.NewWorker(mail, cfg, mysql.Session, mailHandler, logger)
//
// Each Worker locks and handles only its scope's topics, so a slow or failing
// Handler holds back only its own. Do not also build a Worker from the whole
// Store then: it would take the scopes' messages too.
//
// Payloads are bytes: producer and consumer of a topic agree on the format
// (JSON, msgpack, protobuf...) as part of the topic's schema.
//
// Delivery is at least once: a message is marked done only after its Handler
// reported it handled, so a crash in between hands it over again. Consumers
// deduplicate by an ID in the payload.
//
// Create the table (DefaultTable unless configured) with CreateTable, then
// AddHeaders, from a migration of the service. Its shape in MySQL 8+:
//
//	CREATE TABLE outbox (
//	  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
//	  topic        VARCHAR(64) NOT NULL,
//	  payload      MEDIUMBLOB NOT NULL,
//	  headers      BLOB NULL,              -- AddHeaders, schema version 2
//	  created_at   DATETIME(3) NOT NULL,
//	  published_at DATETIME(3) NULL,
//	  INDEX idx_outbox_published_at (published_at),
//	  INDEX idx_outbox_topic_published_at (topic, published_at)
//	);
//
// A BLOB stores only the payload's length plus a few bytes, so MEDIUMBLOB
// (16 MB) costs no more than BLOB (64 KB) for small messages; it leaves room
// above NATS's default 1 MB message limit. To read a JSON payload in SQL, use
// CONVERT(payload USING utf8mb4). published_at is set when the message was
// handled, whatever the Handler does.
//
// headers carry the trace (package tracing) of the change that wrote the
// message across to whoever handles it: Add stores the trace context of its
// transaction's context, and JetStreamHandler sends it with the message, so
// the consumer's span (tracing's StartConsume) joins the same trace. A table
// without the column (schema version 1) works as before, without it.
//
// Pending rows are locked with SELECT ... FOR UPDATE SKIP LOCKED, so several
// replicas can run a Worker. A Worker hands its messages over in ID order;
// with several replicas, batches run in parallel and the order across them is
// not kept. Handled rows are deleted after Config.Retention.
package outbox

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/otel/propagation"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DefaultTable is the table name used when none is configured.
const DefaultTable = "outbox"

// Message is one outbox row.
type Message struct {
	ID      uint64 `gorm:"primaryKey"`
	Topic   string
	Payload []byte
	// Headers is the trace context of the change that wrote the message, a
	// JSON object (traceparent, tracestate, baggage); nil when it was in no
	// trace or the table has no headers column.
	Headers     []byte
	CreatedAt   time.Time
	PublishedAt *time.Time
}

// TraceCarrier is the trace context m.Headers holds, for a
// tracing.Propagator's Extract; nil when it holds none.
func (m *Message) TraceCarrier() propagation.TextMapCarrier {
	if len(m.Headers) == 0 {
		return nil
	}
	var c propagation.MapCarrier
	if json.Unmarshal(m.Headers, &c) != nil {
		return nil
	}
	return c
}

// Store reads and writes the outbox table, or with Scope the messages of some
// topics in it.
type Store struct {
	table   string
	topics  []string // nil: every topic
	headers *columnCheck
	tracing tracing.Propagator
}

// columnCheck remembers whether the table has the headers column, once it
// was found out; a Store and its scopes share it.
type columnCheck struct {
	mu    sync.Mutex
	known bool
	has   bool
}

// NewStore uses table, or DefaultTable when table is empty. Add keeps the
// trace context of each message's change through tr (package tracing):
// nothing when tracing is inactive; nil means tracing.Disabled.
func NewStore(table string, tr tracing.Propagator) *Store {
	if table == "" {
		table = DefaultTable
	}
	if tr == nil {
		tr = tracing.Disabled()
	}
	return &Store{table: table, headers: &columnCheck{}, tracing: tr}
}

// Scope returns a Store of the same table limited to topics: Add refuses
// other topics, and a Worker built from it handles only these. Scope panics
// without topics, or on a Store that is already a scope.
func (s *Store) Scope(topics ...string) *Store {
	if len(topics) == 0 {
		panic("outbox: Scope needs a topic")
	}
	if s.topics != nil {
		panic("outbox: Scope of a scope")
	}
	return &Store{table: s.table, topics: append([]string(nil), topics...), headers: s.headers, tracing: s.tracing}
}

// Table returns the table name.
func (s *Store) Table() string { return s.table }

// Topics returns the scope's topics, or nil for the whole table.
func (s *Store) Topics() []string { return append([]string(nil), s.topics...) }

func (s *Store) inScope(topic string) bool {
	if s.topics == nil {
		return true
	}
	for _, t := range s.topics {
		if t == topic {
			return true
		}
	}
	return false
}

// query starts a statement on the table, limited to the scope's topics.
func (s *Store) query(db *gorm.DB) *gorm.DB {
	q := db.Table(s.table)
	if s.topics != nil {
		q = q.Where("topic IN ?", s.topics)
	}
	return q
}

// Add writes payload for topic inside the caller's transaction tx. A scope
// refuses a topic it does not name. The message keeps the trace context of
// tx's context (db.WithContext(ctx).Transaction(...)) when the table has the
// headers column.
func (s *Store) Add(tx *gorm.DB, topic string, payload []byte) error {
	if !s.inScope(topic) {
		return errors.Newf("outbox: topic %q is not in the scope %v", topic, s.topics)
	}
	if payload == nil {
		payload = []byte{} // the column is NOT NULL
	}
	m := &Message{Topic: topic, Payload: payload, CreatedAt: time.Now()}
	if h := s.traceHeaders(tx.Statement.Context); h != nil {
		has, err := s.hasHeaders(tx)
		if err != nil {
			return err
		}
		if has {
			m.Headers = h
		}
	}
	q := tx.Table(s.table)
	if m.Headers == nil {
		q = q.Omit("headers") // also for a table without the column
	}
	if err := q.Create(m).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// traceHeaders is ctx's trace context as Message.Headers, nil when ctx is
// in no trace or tracing is inactive.
func (s *Store) traceHeaders(ctx context.Context) []byte {
	if ctx == nil {
		return nil
	}
	c := propagation.MapCarrier{}
	s.tracing.Inject(ctx, c)
	if len(c) == 0 {
		return nil
	}
	b, _ := json.Marshal(c) // a map of strings always marshals
	return b
}

// hasHeaders reports whether the table has the headers column, asking the
// database the first time only.
func (s *Store) hasHeaders(tx *gorm.DB) (bool, error) {
	c := s.headers
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.known {
		var n int64
		err := tx.Raw("SELECT COUNT(*) FROM information_schema.columns "+
			"WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'headers'", s.table).Scan(&n).Error
		if err != nil {
			return false, errors.Wrap(err, "outbox: look for the headers column")
		}
		c.known, c.has = true, n > 0
	}
	return c.has, nil
}

// LockPending locks up to limit pending messages, oldest first, skipping rows
// another transaction holds. tx must be a transaction.
func (s *Store) LockPending(tx *gorm.DB, limit int) ([]*Message, error) {
	var list []*Message
	err := s.query(tx).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("published_at IS NULL").Order("id").Limit(limit).Find(&list).Error
	return list, errors.WithStack(err)
}

// MarkDone records that the messages ids were handled at at.
func (s *Store) MarkDone(tx *gorm.DB, ids []uint64, at time.Time) error {
	return errors.WithStack(tx.Table(s.table).Where("id IN ?", ids).Update("published_at", at).Error)
}

// Purge deletes up to limit messages handled before before and returns how
// many it deleted.
func (s *Store) Purge(db *gorm.DB, before time.Time, limit int) (int, error) {
	var ids []uint64
	err := s.query(db).Where("published_at < ?", before).Order("published_at").Limit(limit).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return 0, errors.WithStack(err)
	}
	return len(ids), errors.WithStack(db.Table(s.table).Where("id IN ?", ids).Delete(&Message{}).Error)
}
