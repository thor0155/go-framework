// Package outbox is a transactional outbox: messages are written to a table in
// the same transaction as the business change they describe, and a Worker
// hands them to a Handler afterwards: publishing to NATS (NATSHandler) or any
// other processing. A message therefore exists if and only if its change
// committed.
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
//	  INDEX idx_outbox_published_at (published_at)
//	);
//
// A BLOB stores only the payload's length plus a few bytes, so MEDIUMBLOB
// (16 MB) costs no more than BLOB (64 KB) for small messages; it leaves room
// above NATS's default 1 MB message limit. To read a JSON payload in SQL, use
// CONVERT(payload USING utf8mb4). published_at is set when the message was
// handled, whatever the Handler does.
//
// Pending rows are locked with SELECT ... FOR UPDATE SKIP LOCKED, so several
// replicas can run the Worker. Handled rows are deleted after Config.Retention.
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

// Store reads and writes the outbox table.
type Store struct {
	table string
}

// NewStore uses table, or DefaultTable when table is empty.
func NewStore(table string) *Store {
	if table == "" {
		table = DefaultTable
	}
	return &Store{table: table}
}

// Table returns the table name.
func (s *Store) Table() string { return s.table }

// Add writes payload for topic inside the caller's transaction tx.
func (s *Store) Add(tx *gorm.DB, topic string, payload []byte) error {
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
	err := tx.Table(s.table).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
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
	err := db.Table(s.table).Where("published_at < ?", before).Order("published_at").Limit(limit).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return 0, errors.WithStack(err)
	}
	return len(ids), errors.WithStack(db.Table(s.table).Where("id IN ?", ids).Delete(&Message{}).Error)
}
