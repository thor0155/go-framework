package outbox

import (
	"github.com/cockroachdb/errors"
	"gorm.io/gorm"
)

// CreateTable creates an outbox table, schema version 1, in MySQL 8+. Call it
// from the service's own migration, in the transaction of its other tables:
//
//	Migrate:  func(tx *gorm.DB) error { return outbox.CreateTable(tx, outbox.DefaultTable) },
//	Rollback: func(tx *gorm.DB) error { return outbox.DropTable(tx, outbox.DefaultTable) },
//
// The (published_at) index serves a Worker of the whole table, the
// (topic, published_at) index a Worker of a Scope.
//
// What CreateTable creates never changes, so a migration that calls it gives
// the same table whenever it runs. A later schema version will come as a
// separate function that upgrades a version 1 table, for a new migration to
// call.
func CreateTable(tx *gorm.DB, table string) error {
	if table == "" {
		table = DefaultTable
	}
	q := tx.Statement.Quote
	ddl := "CREATE TABLE " + q(table) + ` (
	id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
	topic        VARCHAR(64)     NOT NULL,
	payload      MEDIUMBLOB      NOT NULL,
	created_at   DATETIME(3)     NOT NULL,
	published_at DATETIME(3)     NULL,
	PRIMARY KEY (id),
	INDEX ` + q("idx_"+table+"_published_at") + ` (published_at),
	INDEX ` + q("idx_"+table+"_topic_published_at") + ` (topic, published_at)
)`
	return errors.WithStack(tx.Exec(ddl).Error)
}

// AddHeaders upgrades an outbox table to schema version 2: the headers
// column, where Add keeps the trace context of the change that wrote a
// message (see the package documentation). Call it from a migration of its
// own, after the one that created the table, or right after CreateTable in
// a new service:
//
//	Migrate:  func(tx *gorm.DB) error { return outbox.AddHeaders(tx, outbox.DefaultTable) },
//	Rollback: func(tx *gorm.DB) error { return outbox.DropHeaders(tx, outbox.DefaultTable) },
//
// A process that runs before the migration keeps working without the column,
// and one that started before it finds the column after a restart.
func AddHeaders(tx *gorm.DB, table string) error {
	if table == "" {
		table = DefaultTable
	}
	q := tx.Statement.Quote
	if err := tx.Exec("ALTER TABLE " + q(table) + " ADD COLUMN headers BLOB NULL AFTER payload").Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// DropHeaders takes an outbox table back to schema version 1.
func DropHeaders(tx *gorm.DB, table string) error {
	if table == "" {
		table = DefaultTable
	}
	q := tx.Statement.Quote
	if err := tx.Exec("ALTER TABLE " + q(table) + " DROP COLUMN headers").Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// DropTable drops an outbox table created by CreateTable.
func DropTable(tx *gorm.DB, table string) error {
	if table == "" {
		table = DefaultTable
	}
	return errors.WithStack(tx.Exec("DROP TABLE " + tx.Statement.Quote(table)).Error)
}
