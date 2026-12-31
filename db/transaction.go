package db

import (
	"context"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/cockroachdb/errors"
	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// MySQL error numbers after which the whole transaction can run again.
const (
	errLockWaitTimeout = 1205 // ER_LOCK_WAIT_TIMEOUT
	errDeadlock        = 1213 // ER_LOCK_DEADLOCK
)

// PostgreSQL SQLSTATEs after which the whole transaction can run again.
const (
	stateSerializationFailure = "40001"
	stateDeadlockDetected     = "40P01"
)

// Retryable reports whether err, or an error it wraps, is a MySQL deadlock
// (1213) or lock wait timeout (1205), or a PostgreSQL deadlock (40P01) or
// serialization failure (40001): a failure of the transaction's timing, not
// of its logic, which running the whole transaction again can get past.
func Retryable(err error) bool {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number == errDeadlock || me.Number == errLockWaitTimeout
	}
	// pgx's *pgconn.PgError, without building pgx into every program
	var pe interface {
		error
		SQLState() string
	}
	if errors.As(err, &pe) {
		state := pe.SQLState()
		return state == stateSerializationFailure || state == stateDeadlockDetected
	}
	return false
}

// TxOption changes how [Transaction] retries.
type TxOption func(*txConfig)

type txConfig struct {
	attempts int
	backoff  time.Duration
}

// TxAttempts sets how many times [Transaction] runs the transaction in all,
// the first run included; at least 1. The default is 3.
func TxAttempts(n int) TxOption {
	return func(c *txConfig) { c.attempts = max(n, 1) }
}

// TxBackoff sets the wait before the first retry; each retry waits 1.5
// times as long as the one before, give or take half, so transactions that
// collided do not collide again. The default is 10ms.
func TxBackoff(d time.Duration) TxOption {
	return func(c *txConfig) { c.backoff = d }
}

// Transaction runs fn in a transaction on db, as db.Transaction does, and
// runs the whole transaction again when it fails with a deadlock or a lock
// wait timeout ([Retryable]). InnoDB resolves a deadlock by rolling back one
// of the transactions, and the MySQL manual asks applications to be ready to
// retry one: under concurrency it happens even when every transaction locks
// in a sound order. PostgreSQL does the same with deadlocks, and with
// serialization failures at the stricter isolation levels.
//
// fn may run more than once, so it must have no effect outside the
// transaction (no messages sent, no shared state changed) before it returns;
// write those to the database (an outbox) or do them after Transaction.
//
// Inside a transaction already (db is a tx), the failure has rolled back the
// outer transaction too and only the outermost one can run again, so fn runs
// once in a savepoint, as db.Transaction does, and the error goes up to it.
//
// The wait before a retry ends early, with the context's error, when db's
// context is done.
func Transaction(db *gorm.DB, fn func(tx *gorm.DB) error, opts ...TxOption) error {
	if committer, ok := db.Statement.ConnPool.(gorm.TxCommitter); ok && committer != nil {
		return db.Transaction(fn)
	}
	cfg := txConfig{attempts: 3, backoff: 10 * time.Millisecond}
	for _, o := range opts {
		o(&cfg)
	}
	ctx := db.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	// The waiting is backoff's: exponential, with jitter, cut short when the
	// context is done. What to retry, and that a retry is a new transaction,
	// is this function's.
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = cfg.backoff
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		err := db.Transaction(fn)
		if err != nil && !Retryable(err) {
			return struct{}{}, backoff.Permanent(err)
		}
		return struct{}{}, err
	}, backoff.WithBackOff(b), backoff.WithMaxTries(uint(cfg.attempts)), backoff.WithMaxElapsedTime(0))
	// Retry unwraps a permanent error, except on the last try.
	if p, ok := err.(*backoff.PermanentError); ok {
		err = p.Unwrap()
	}
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return errors.WithStack(err)
	}
	return err
}
