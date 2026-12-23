package db_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func attr(s sdktrace.ReadOnlySpan, key string) (string, bool) {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return a.Value.Emit(), true
		}
	}
	return "", false
}

// mysqlComponent is the db component on the test container's database,
// opened through tr.
func mysqlComponent(t *testing.T, tr tracing.MySQLBinder) db.MysqlDB {
	t.Helper()
	dsn, err := mysql.ParseDSN(mysqlEnv.DB(t).Dialector.(*gormmysql.Dialector).DSN)
	require.NoError(t, err)
	host, port, _ := strings.Cut(dsn.Addr, ":")
	cfg := &db.MySQLConfig{Active: true, Host: host, User: dsn.User, Password: dsn.Passwd, DBName: dsn.DBName,
		Charset: "utf8mb4", ParseTime: true, Loc: "UTC"}
	cfg.ApplyDefaults()
	_, err = fmt.Sscan(port, &cfg.Port)
	require.NoError(t, err)
	m := db.NewMysqlDB(cfg, tr, zap.NewNop())
	require.NoError(t, m.Init())
	t.Cleanup(func() {
		if sqlDB, err := m.Client().DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return m
}

// redisComponent is the db component on the test container's Redis, bound
// to tr.
func redisComponent(t *testing.T, tr tracing.RedisBinder) db.RedisDB {
	t.Helper()
	addr := redisEnv.Client(t).(*redis.Client).Options().Addr
	cfg := &db.RedisConfig{Active: true, Endpoints: []string{addr}}
	cfg.ApplyDefaults()
	r := db.NewRedisDB(cfg, tr, zap.NewNop())
	require.NoError(t, r.Init())
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

// request starts a server span, the trace the database calls join.
func request(rec *tracingtest.Recorder) (context.Context, trace.Span) {
	return rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
}

func TestMySQLStatementsJoinTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	m := mysqlComponent(t, rec)
	ctx, req := request(rec)
	var n int
	require.NoError(t, m.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw("SELECT ? + 1", 41).Scan(&n).Error
	}))
	req.End()
	assert.Equal(t, 42, n)

	var query sdktrace.ReadOnlySpan
	names := map[string]bool{}
	for _, s := range rec.Ended() {
		names[s.Name()] = true
		if text, ok := attr(s, "db.query.text"); ok && strings.Contains(text, "+ 1") {
			query = s
		}
	}
	assert.True(t, names["sql.conn.begin_tx"] && names["sql.tx.commit"], "the transaction: %v", names)
	require.NotNil(t, query, "the statement: %v", names)
	assert.Equal(t, trace.SpanKindClient, query.SpanKind())
	assert.Equal(t, req.SpanContext().TraceID(), query.SpanContext().TraceID())
	text, _ := attr(query, "db.query.text")
	assert.Equal(t, "SELECT ? + 1", text, "the SQL, never the values")
	system, _ := attr(query, "db.system.name")
	assert.Equal(t, "mysql", system)
	assert.False(t, names["sql.conn.prepare"] || names["sql.rows"], "no span for preparing or reading rows")
}

// Background work, outside any trace, starts none.
func TestMySQLOutsideATrace(t *testing.T) {
	rec := tracingtest.New(t)
	m := mysqlComponent(t, rec)
	require.NoError(t, m.Client().WithContext(context.Background()).Exec("SELECT 1").Error)
	assert.Empty(t, rec.Ended())
}

func TestRedisCommandsJoinTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	r := redisComponent(t, rec)
	ctx, req := request(rec)
	require.NoError(t, r.Client().Set(ctx, "trace-test", "secret-value", 0).Err())
	req.End()

	set := rec.Named("set")
	require.Len(t, set, 1)
	assert.Equal(t, trace.SpanKindClient, set[0].SpanKind())
	assert.Equal(t, req.SpanContext().TraceID(), set[0].SpanContext().TraceID())
	for _, a := range set[0].Attributes() {
		assert.NotContains(t, a.Value.Emit(), "secret-value", "never the values: %s", a.Key)
	}
}

// Inactive, the database is opened with the plain driver and Redis is not
// hooked: no span, even inside a trace.
func TestMySQLAndRedisUntracedWhenInactive(t *testing.T) {
	rec := tracingtest.New(t)
	m := mysqlComponent(t, tracing.Disabled())
	r := redisComponent(t, nil)
	ctx, req := request(rec)
	require.NoError(t, m.Client().WithContext(ctx).Exec("SELECT 1").Error)
	require.NoError(t, r.Client().Set(ctx, "trace-test-off", "v", 0).Err())
	req.End()
	require.Len(t, rec.Ended(), 1)
	assert.Equal(t, "request", rec.Ended()[0].Name(), "only the test's own span")
}
