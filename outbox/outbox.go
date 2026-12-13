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
// Create the table (DefaultTable unless configured) with CreateTable from a
// migration of the service. Its shape in MySQL 8+:
//
//	CREATE TABLE outbox (
//	  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
//	  topic        VARCHAR(64) NOT NULL,
//	  payload      MEDIUMBLOB NOT NULL,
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
// Pending rows are locked with SELECT ... FOR UPDATE SKIP LOCKED, so several
// replicas can run a Worker. A Worker hands its messages over in ID order;
// with several replicas, batches run in parallel and the order across them is
// not kept. Handled rows are deleted after Config.Retention.
package outbox

import (
	"time"

	"github.com/cockroachdb/errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DefaultTable is the table name used when none is configured.
const DefaultTable = "outbox"

// Message is one outbox row.
type Message struct {
	ID          uint64 `gorm:"primaryKey"`
	Topic       string
	Payload     []byte
	CreatedAt   time.Time
	PublishedAt *time.Time
}

// Store reads and writes the outbox table, or with Scope the messages of some
// topics in it.
type Store struct {
	table  string
	topics []string // nil: every topic
}

// NewStore uses table, or DefaultTable when table is empty.
func NewStore(table string) *Store {
	if table == "" {
		table = DefaultTable
	}
	return &Store{table: table}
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
	return &Store{table: s.table, topics: append([]string(nil), topics...)}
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
// refuses a topic it does not name.
func (s *Store) Add(tx *gorm.DB, topic string, payload []byte) error {
	if !s.inScope(topic) {
		return errors.Newf("outbox: topic %q is not in the scope %v", topic, s.topics)
	}
	if payload == nil {
		payload = []byte{} // the column is NOT NULL
	}
	m := &Message{Topic: topic, Payload: payload, CreatedAt: time.Now()}
	return errors.WithStack(tx.Table(s.table).Create(m).Error)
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
