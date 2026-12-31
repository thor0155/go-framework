package postgres

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/testenv"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var env testenv.Postgres

func TestMain(m *testing.M) {
	code := m.Run()
	env.Stop()
	os.Exit(code)
}

func TestConfigApplyDefaults(t *testing.T) {
	cfg := Config{Host: "pg", Port: 5433, ConnectTimeout: time.Second}
	cfg.ApplyDefaults()
	assert.Equal(t, Config{Host: "pg", Port: 5433, ConnectTimeout: time.Second,
		User: "postgres", DBName: "postgres", SSLMode: "prefer", TimeZone: "UTC"}, cfg)
}

func TestConnConfig(t *testing.T) {
	cfg := &Config{Host: "pg", User: "app", Password: `p@ss:/?#% '\`, DBName: "app_db", SSLMode: "disable",
		StatementTimeout: 1500 * time.Millisecond}
	cfg.ApplyDefaults()
	cc, _, err := connConfig(cfg)
	require.NoError(t, err)
	assert.Equal(t, "pg", cc.Host)
	assert.EqualValues(t, 5432, cc.Port)
	assert.Equal(t, "app", cc.User)
	assert.Equal(t, cfg.Password, cc.Password, "no character is special")
	assert.Equal(t, "app_db", cc.Database)
	assert.Nil(t, cc.TLSConfig)
	assert.Equal(t, 5*time.Second, cc.ConnectTimeout)
	assert.Equal(t, "UTC", cc.RuntimeParams["timezone"])
	assert.Equal(t, "1500", cc.RuntimeParams["statement_timeout"])
}

func TestConnConfigRefusesBadValues(t *testing.T) {
	for _, cfg := range []*Config{{SSLMode: "nope"}, {TimeZone: "Nowhere/Land"}} {
		cfg.Password = "s3cret"
		cfg.ApplyDefaults()
		_, _, err := connConfig(cfg)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "s3cret")
	}
}

// component is the component on the test container's database, opened
// through tr.
func component(t *testing.T, tr tracing.SQLBinder, change func(*Config)) DB {
	t.Helper()
	cc, err := pgx.ParseConfig(env.DB(t).Dialector.(*gormpostgres.Dialector).DSN)
	require.NoError(t, err)
	cfg := &Config{Active: true, Host: cc.Host, Port: int(cc.Port), User: cc.User, Password: cc.Password, DBName: cc.Database}
	if change != nil {
		change(cfg)
	}
	cfg.ApplyDefaults()
	p := New(cfg, tr, zap.NewNop())
	require.NoError(t, p.Init())
	t.Cleanup(func() { assert.NoError(t, p.Close(context.Background())) })
	return p
}

func TestTimeZone(t *testing.T) {
	p := component(t, nil, func(c *Config) { c.TimeZone = "Asia/Tokyo" })
	var row struct {
		Zone string
		At   time.Time
	}
	require.NoError(t, p.Session().Raw(
		"SELECT current_setting('timezone') AS zone, TIMESTAMPTZ '2026-01-02 03:04:05+00' AS at").Scan(&row).Error)
	assert.Equal(t, "Asia/Tokyo", row.Zone)
	assert.Equal(t, "2026-01-02T12:04:05+09:00", row.At.Format(time.RFC3339))
}

func TestStatementTimeout(t *testing.T) {
	p := component(t, nil, func(c *Config) { c.StatementTimeout = 50 * time.Millisecond })
	err := p.Session().Exec("SELECT pg_sleep(10)").Error
	var pe *pgconn.PgError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "57014", pe.Code) // query_canceled
}

func TestInitFailsWithoutAServer(t *testing.T) {
	cfg := &Config{Active: true, Host: "127.0.0.1", Port: 1, Password: "s3cret", ConnectTimeout: time.Second}
	cfg.ApplyDefaults()
	p := New(cfg, nil, zap.NewNop())
	err := p.Init()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cret")
	assert.NoError(t, p.Close(context.Background()), "nothing to close")
}

func TestClose(t *testing.T) {
	p := component(t, nil, nil)
	require.NoError(t, p.Close(context.Background()))
	assert.Error(t, p.Session().Exec("SELECT 1").Error)
}

func TestGormigrate(t *testing.T) {
	type gadget struct {
		ID   uint64 `gorm:"primaryKey;autoIncrement"`
		Name string `gorm:"size:32;not null;uniqueIndex"`
	}
	gdb := component(t, nil, nil).Session()
	m := gormigrate.New(gdb, gormigrate.DefaultOptions, []*gormigrate.Migration{{
		ID:       "1",
		Migrate:  func(tx *gorm.DB) error { return tx.AutoMigrate(&gadget{}) },
		Rollback: func(tx *gorm.DB) error { return tx.Migrator().DropTable(&gadget{}) },
	}})
	require.NoError(t, m.Migrate())
	require.NoError(t, m.Migrate(), "again: nothing to do")
	g := gadget{Name: "a"}
	require.NoError(t, gdb.Create(&g).Error)
	assert.NotZero(t, g.ID)
	require.NoError(t, m.RollbackLast())
	assert.False(t, gdb.Migrator().HasTable(&gadget{}))
}

// Two transactions update rows 1 and 2 in opposite orders, each waiting on
// its first run until both hold their first row: PostgreSQL rolls one back,
// and db.Transaction runs it again.
func TestTransactionRetriesDeadlock(t *testing.T) {
	gdb := component(t, nil, nil).Session()
	require.NoError(t, gdb.Exec("CREATE TABLE acct (id INT PRIMARY KEY, n INT NOT NULL)").Error)
	t.Cleanup(func() { env.DB(t).Exec("DROP TABLE acct") })
	require.NoError(t, gdb.Exec("INSERT INTO acct VALUES (1, 0), (2, 0)").Error)

	var (
		errs   [2]error
		runs   atomic.Int32
		locked sync.WaitGroup
		done   sync.WaitGroup
	)
	locked.Add(2)
	for i, order := range [2][2]int{{1, 2}, {2, 1}} {
		done.Go(func() {
			first := true
			errs[i] = db.Transaction(gdb, func(tx *gorm.DB) error {
				runs.Add(1)
				if err := tx.Exec("UPDATE acct SET n = n + 1 WHERE id = ?", order[0]).Error; err != nil {
					return err
				}
				if first {
					first = false
					locked.Done()
					locked.Wait()
				}
				return tx.Exec("UPDATE acct SET n = n + 1 WHERE id = ?", order[1]).Error
			}, db.TxBackoff(time.Millisecond))
		})
	}
	done.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.EqualValues(t, 3, runs.Load(), "the deadlock victim ran again")
	var n []int
	require.NoError(t, gdb.Raw("SELECT n FROM acct ORDER BY id").Scan(&n).Error)
	assert.Equal(t, []int{2, 2}, n, "both transactions applied once")
}

func attr(s sdktrace.ReadOnlySpan, key string) string {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return a.Value.Emit()
		}
	}
	return ""
}

func TestStatementsJoinTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	p := component(t, rec, nil)
	require.NoError(t, p.Session().Exec("SELECT 1").Error)
	assert.Empty(t, rec.Ended(), "outside a trace: none")

	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	var n int
	require.NoError(t, p.Session().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw("SELECT ?::int + 1", 41).Scan(&n).Error
	}))
	req.End()
	assert.Equal(t, 42, n)

	var query sdktrace.ReadOnlySpan
	names := map[string]bool{}
	for _, s := range rec.Ended() {
		names[s.Name()] = true
		if strings.Contains(attr(s, "db.query.text"), "+ 1") {
			query = s
		}
	}
	assert.True(t, names["sql.conn.begin_tx"] && names["sql.tx.commit"], "the transaction: %v", names)
	require.NotNil(t, query, "the statement: %v", names)
	assert.Equal(t, trace.SpanKindClient, query.SpanKind())
	assert.Equal(t, req.SpanContext().TraceID(), query.SpanContext().TraceID())
	assert.Equal(t, "SELECT $1::int + 1", attr(query, "db.query.text"), "the SQL, never the values")
	assert.Equal(t, "postgresql", attr(query, "db.system.name"))
}
