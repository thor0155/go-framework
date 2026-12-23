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
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// spansOf returns the ended spans of trace id.
func spansOf(id trace.TraceID) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range tracingtest.Recorder().Ended() {
		if s.SpanContext().TraceID() == id {
			out = append(out, s)
		}
	}
	return out
}

func attr(s sdktrace.ReadOnlySpan, key string) (string, bool) {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return a.Value.Emit(), true
		}
	}
	return "", false
}

// mysqlComponent is the db component on the test container's database.
func mysqlComponent(t *testing.T) db.MysqlDB {
	t.Helper()
	dsn, err := mysql.ParseDSN(mysqlEnv.DB(t).Dialector.(*gormmysql.Dialector).DSN)
	require.NoError(t, err)
	host, port, _ := strings.Cut(dsn.Addr, ":")
	cfg := &db.MySQLConfig{Active: true, Host: host, User: dsn.User, Password: dsn.Passwd, DBName: dsn.DBName,
		Charset: "utf8mb4", ParseTime: true, Loc: "UTC"}
	cfg.ApplyDefaults()
	_, err = fmt.Sscan(port, &cfg.Port)
	require.NoError(t, err)
	m := db.NewMysqlDB(cfg, zap.NewNop())
	require.NoError(t, m.Init())
	t.Cleanup(func() {
		if sqlDB, err := m.Client().DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return m
}

func TestMySQLStatementsJoinTheTrace(t *testing.T) {
	tracingtest.Recorder()
	m := mysqlComponent(t)
	ctx, req := otel.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	var n int
	require.NoError(t, m.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw("SELECT ? + 1", 41).Scan(&n).Error
	}))
	req.End()
	assert.Equal(t, 42, n)

	spans := spansOf(req.SpanContext().TraceID())
	var query sdktrace.ReadOnlySpan
	names := map[string]bool{}
	for _, s := range spans {
		names[s.Name()] = true
		if text, ok := attr(s, "db.query.text"); ok && strings.Contains(text, "+ 1") {
			query = s
		}
	}
	assert.True(t, names["sql.conn.begin_tx"] && names["sql.tx.commit"], "the transaction: %v", names)
	require.NotNil(t, query, "the statement: %v", names)
	assert.Equal(t, trace.SpanKindClient, query.SpanKind())
	text, _ := attr(query, "db.query.text")
	assert.Equal(t, "SELECT ? + 1", text, "the SQL, never the values")
	system, _ := attr(query, "db.system.name")
	assert.Equal(t, "mysql", system)
	assert.False(t, names["sql.conn.prepare"] || names["sql.rows"], "no span for preparing or reading rows")
}

// Background work, outside any trace, starts none.
func TestMySQLOutsideATrace(t *testing.T) {
	rec := tracingtest.Recorder()
	m := mysqlComponent(t)
	before := len(rec.Ended())
	require.NoError(t, m.Client().WithContext(context.Background()).Exec("SELECT 1").Error)
	assert.Len(t, rec.Ended(), before)
}

func TestRedisCommandsJoinTheTrace(t *testing.T) {
	tracingtest.Recorder()
	addr := redisEnv.Client(t).(*redis.Client).Options().Addr
	cfg := &db.RedisConfig{Active: true, Endpoints: []string{addr}}
	cfg.ApplyDefaults()
	r := db.NewRedisDB(cfg, zap.NewNop())
	require.NoError(t, r.Init())
	t.Cleanup(func() { _ = r.Close(context.Background()) })

	ctx, req := otel.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	require.NoError(t, r.Client().Set(ctx, "trace-test", "secret-value", 0).Err())
	req.End()

	var set sdktrace.ReadOnlySpan
	for _, s := range spansOf(req.SpanContext().TraceID()) {
		if s.Name() == "set" {
			set = s
		}
	}
	require.NotNil(t, set)
	assert.Equal(t, trace.SpanKindClient, set.SpanKind())
	for _, a := range set.Attributes() {
		assert.NotContains(t, a.Value.Emit(), "secret-value", "never the values: %s", a.Key)
	}
}

// With tracing off, as in a process whose tracing is inactive, the database
// is opened with the plain driver: no span, even inside a trace.
func TestMySQLAndRedisUntracedWhenTracingIsOff(t *testing.T) {
	tracingtest.Recorder()
	tracingtest.Disabled(t)
	m := mysqlComponent(t)
	addr := redisEnv.Client(t).(*redis.Client).Options().Addr
	cfg := &db.RedisConfig{Active: true, Endpoints: []string{addr}}
	cfg.ApplyDefaults()
	r := db.NewRedisDB(cfg, zap.NewNop())
	require.NoError(t, r.Init())
	t.Cleanup(func() { _ = r.Close(context.Background()) })

	ctx, req := otel.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	require.NoError(t, m.Client().WithContext(ctx).Exec("SELECT 1").Error)
	require.NoError(t, r.Client().Set(ctx, "trace-test-off", "v", 0).Err())
	req.End()
	for _, s := range spansOf(req.SpanContext().TraceID()) {
		assert.Equal(t, "request", s.Name(), "only the test's own span")
	}
}
