package db_test

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/testenv"
	"gorm.io/gorm"
)

var (
	mysqlEnv testenv.MySQL
	redisEnv testenv.Redis
)

func TestMain(m *testing.M) {
	code := m.Run()
	mysqlEnv.Stop()
	redisEnv.Stop()
	os.Exit(code)
}

var deadlock = &mysql.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock"}

func TestRetryable(t *testing.T) {
	assert.True(t, db.Retryable(deadlock))
	assert.True(t, db.Retryable(errors.Wrap(deadlock, "settle")), "wrapped")
	assert.True(t, db.Retryable(&mysql.MySQLError{Number: 1205}), "lock wait timeout")
	assert.False(t, db.Retryable(&mysql.MySQLError{Number: 1062}), "duplicate entry")
	assert.True(t, db.Retryable(errors.Wrap(&pgconn.PgError{Code: "40P01"}, "settle")), "PostgreSQL deadlock")
	assert.True(t, db.Retryable(&pgconn.PgError{Code: "40001"}), "PostgreSQL serialization failure")
	assert.False(t, db.Retryable(&pgconn.PgError{Code: "23505"}), "PostgreSQL unique violation")
	assert.False(t, db.Retryable(errors.New("boom")))
	assert.False(t, db.Retryable(nil))
}

// accounts creates a table with rows 1 and 2, named after the test.
func accounts(t *testing.T) (*gorm.DB, string) {
	gdb := mysqlEnv.DB(t)
	name := "acct_" + strings.ToLower(strings.NewReplacer("/", "_", "-", "_").Replace(t.Name()))
	require.NoError(t, gdb.Exec("CREATE TABLE "+name+" (id INT PRIMARY KEY, n INT NOT NULL)").Error)
	t.Cleanup(func() { gdb.Exec("DROP TABLE " + name) })
	require.NoError(t, gdb.Exec("INSERT INTO "+name+" VALUES (1, 0), (2, 0)").Error)
	return gdb, name
}

// crossLocks runs two transactions that update rows 1 and 2 in opposite
// orders, each waiting on its first run until both hold their first row: a
// deadlock InnoDB breaks by rolling one back. It returns their errors and how
// many times each transaction body ran.
func crossLocks(t *testing.T, gdb *gorm.DB, table string, tx func(*gorm.DB, func(*gorm.DB) error) error) ([2]error, [2]int32) {
	var (
		errs   [2]error
		runs   [2]int32
		locked sync.WaitGroup
		done   sync.WaitGroup
	)
	locked.Add(2)
	for i, order := range [2][2]int{{1, 2}, {2, 1}} {
		done.Add(1)
		go func() {
			defer done.Done()
			errs[i] = tx(gdb, func(tx *gorm.DB) error {
				run := atomic.AddInt32(&runs[i], 1)
				if err := tx.Exec("UPDATE "+table+" SET n = n + 1 WHERE id = ?", order[0]).Error; err != nil {
					return err
				}
				if run == 1 {
					locked.Done()
					locked.Wait()
				}
				return tx.Exec("UPDATE "+table+" SET n = n + 1 WHERE id = ?", order[1]).Error
			})
		}()
	}
	done.Wait()
	return errs, runs
}

func counts(t *testing.T, gdb *gorm.DB, table string) []int {
	var n []int
	require.NoError(t, gdb.Raw("SELECT n FROM "+table+" ORDER BY id").Scan(&n).Error)
	return n
}

func TestTransactionWithoutRetryDeadlocks(t *testing.T) {
	gdb, table := accounts(t)
	errs, _ := crossLocks(t, gdb, table, func(gdb *gorm.DB, fn func(*gorm.DB) error) error {
		return gdb.Transaction(fn)
	})
	failed := 0
	for _, err := range errs {
		if err != nil {
			failed++
			assert.True(t, db.Retryable(err), "%v", err)
		}
	}
	assert.Equal(t, 1, failed, "InnoDB rolls back one of the two")
	assert.Equal(t, []int{1, 1}, counts(t, gdb, table), "only the survivor's updates")
}

func TestTransactionRetriesDeadlock(t *testing.T) {
	gdb, table := accounts(t)
	errs, runs := crossLocks(t, gdb, table, func(gdb *gorm.DB, fn func(*gorm.DB) error) error {
		return db.Transaction(gdb, fn, db.TxBackoff(time.Millisecond))
	})
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, int32(3), runs[0]+runs[1], "the deadlock victim ran again")
	assert.Equal(t, []int{2, 2}, counts(t, gdb, table), "both transactions applied once")
}

func TestTransactionGivesUpAfterAttempts(t *testing.T) {
	gdb := mysqlEnv.DB(t)
	runs := 0
	err := db.Transaction(gdb, func(*gorm.DB) error {
		runs++
		return deadlock
	}, db.TxAttempts(2), db.TxBackoff(time.Millisecond))
	assert.ErrorIs(t, err, deadlock)
	assert.Equal(t, 2, runs)
}

func TestTransactionDoesNotRetryOtherErrors(t *testing.T) {
	gdb := mysqlEnv.DB(t)
	boom := errors.New("boom")
	runs := 0
	err := db.Transaction(gdb, func(*gorm.DB) error {
		runs++
		return boom
	})
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, 1, runs)
}

func TestTransactionStopsWaitingWhenContextIsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gdb := mysqlEnv.DB(t).WithContext(ctx)
	runs := 0
	start := time.Now()
	err := db.Transaction(gdb, func(*gorm.DB) error {
		runs++
		cancel()
		return deadlock
	}, db.TxBackoff(time.Hour))
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, runs)
	assert.Less(t, time.Since(start), time.Minute, "did not wait out the backoff")
}

// Within an outer transaction the deadlock has rolled it back too: only the
// outermost transaction can run again.
func TestTransactionInsideATransactionRunsOnce(t *testing.T) {
	gdb := mysqlEnv.DB(t)
	runs := 0
	err := gdb.Transaction(func(tx *gorm.DB) error {
		return db.Transaction(tx, func(*gorm.DB) error {
			runs++
			return deadlock
		})
	})
	assert.ErrorIs(t, err, deadlock)
	assert.Equal(t, 1, runs)
}
