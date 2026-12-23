package tracing

import (
	"database/sql"
	"net/http"

	"github.com/XSAM/otelsql"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql" // the "mysql" driver OpenMySQL opens
	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/stats"
)

// The instrumentations record metrics too; the framework's metrics are
// Prometheus's (package metrics), so theirs go nowhere, explicitly rather
// than to the global meter provider.
var noMetrics = metricnoop.NewMeterProvider()

// OpenMySQL implements MySQLBinder. Active, each statement, transaction
// begin, commit and rollback is a client span in the trace of the context it
// runs in (gorm's WithContext), the SQL kept with ? for the values, never
// the values; opening connections, preparing statements and reading rows get
// none.
func (t *Tracing) OpenMySQL(dsn string) (*sql.DB, error) {
	if !t.Active() {
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return db, nil
	}
	db, err := otelsql.Open("mysql", dsn,
		otelsql.WithTracerProvider(t.tp),
		otelsql.WithMeterProvider(noMetrics),
		otelsql.WithAttributes(semconv.DBSystemNameMySQL),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			OmitConnResetSession: true, OmitConnPrepare: true, OmitRows: true, OmitConnectorConnect: true,
		}))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return db, nil
}

// BindRedis implements RedisBinder. Active, each command and pipeline is a
// client span in the trace of its context: the command's name only, never
// its keys or values.
func (t *Tracing) BindRedis(c redis.UniversalClient) error {
	if !t.Active() {
		return nil
	}
	if err := redisotel.InstrumentTracing(c, redisotel.WithTracerProvider(t.tp),
		redisotel.WithDBStatement(false), redisotel.WithDialFilter(true)); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// GinMiddleware implements HTTPServerBinder. Active, each request is a
// server span named after its route ("GET /api/game/v1/games/:code") that
// continues the trace of a caller that sent a traceparent header.
func (t *Tracing) GinMiddleware(skip func(*gin.Context) bool) []gin.HandlerFunc {
	if !t.Active() {
		return nil
	}
	return []gin.HandlerFunc{otelgin.Middleware("",
		otelgin.WithTracerProvider(t.tp),
		otelgin.WithPropagators(t.prop),
		otelgin.WithMeterProvider(noMetrics),
		otelgin.WithGinFilter(func(c *gin.Context) bool { return skip == nil || !skip(c) }),
	)}
}

// HTTPTransport implements HTTPClientBinder. Active, each call is a client
// span named "<METHOD> <URL path>", whose context goes in the traceparent
// header.
func (t *Tracing) HTTPTransport(base http.RoundTripper) http.RoundTripper {
	if !t.Active() {
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return otelhttp.NewTransport(base,
		otelhttp.WithTracerProvider(t.tp),
		otelhttp.WithPropagators(t.prop),
		otelhttp.WithMeterProvider(noMetrics),
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Path }),
	)
}

// GRPCServerOption implements GRPCServerBinder. Active, each call is a server
// span that continues the caller's trace.
func (t *Tracing) GRPCServerOption(skip func(*stats.RPCTagInfo) bool) grpc.ServerOption {
	if !t.Active() {
		return grpc.EmptyServerOption{}
	}
	return grpc.StatsHandler(otelgrpc.NewServerHandler(
		otelgrpc.WithTracerProvider(t.tp),
		otelgrpc.WithPropagators(t.prop),
		otelgrpc.WithMeterProvider(noMetrics),
		otelgrpc.WithFilter(func(info *stats.RPCTagInfo) bool { return skip == nil || !skip(info) }),
	))
}

// GRPCDialOption implements GRPCClientBinder. Active, each call is a client
// span whose context goes to the server in the metadata.
func (t *Tracing) GRPCDialOption() grpc.DialOption {
	if !t.Active() {
		return grpc.EmptyDialOption{}
	}
	return grpc.WithStatsHandler(otelgrpc.NewClientHandler(
		otelgrpc.WithTracerProvider(t.tp),
		otelgrpc.WithPropagators(t.prop),
		otelgrpc.WithMeterProvider(noMetrics),
	))
}
