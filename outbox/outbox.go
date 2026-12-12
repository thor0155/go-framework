// Package outbox is a transactional outbox: events are written to a table in
// the same transaction as the business change they describe, and a Worker
// publishes them to NATS afterwards. An event therefore exists if and only if
// its change committed.
//
// Delivery is at least once: an event is marked published only after NATS
// accepted it, so a crash in between publishes it again. Consumers
// deduplicate by an ID in the payload.
//
// The table (DefaultTable unless configured) has this shape in MySQL:
//
//	CREATE TABLE outbox (
//	  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
//	  topic        VARCHAR(64) NOT NULL,
//	  payload      JSON NOT NULL,
//	  created_at   DATETIME(3) NOT NULL,
//	  published_at DATETIME(3) NULL,
//	  INDEX idx_outbox_published_at (published_at)
//	);
//
// Pending rows are locked with SELECT ... FOR UPDATE SKIP LOCKED, so several
// replicas can run the Worker (MySQL 8+).
package outbox

import (
	"encoding/json"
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
	Payload     string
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

// Add writes payload, encoded as JSON, for topic inside the caller's
// transaction tx.
func (s *Store) Add(tx *gorm.DB, topic string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return errors.WithStack(err)
	}
	m := &Message{Topic: topic, Payload: string(b), CreatedAt: time.Now()}
	return errors.WithStack(tx.Table(s.table).Create(m).Error)
}

// LockPending locks up to limit unpublished messages, oldest first, skipping
// rows another transaction holds. tx must be a transaction.
func (s *Store) LockPending(tx *gorm.DB, limit int) ([]*Message, error) {
	var list []*Message
	err := tx.Table(s.table).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("published_at IS NULL").Order("id").Limit(limit).Find(&list).Error
	return list, errors.WithStack(err)
}

// MarkPublished records that the messages ids were published at at.
func (s *Store) MarkPublished(tx *gorm.DB, ids []uint64, at time.Time) error {
	return errors.WithStack(tx.Table(s.table).Where("id IN ?", ids).Update("published_at", at).Error)
}
