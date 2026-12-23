package outbox

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
)

var testTracer = otel.Tracer("outbox-test")

// request starts a server span, as a request handler runs in.
func request(t *testing.T) (context.Context, trace.Span) {
	t.Helper()
	tracingtest.Recorder()
	ctx, span := testTracer.Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	t.Cleanup(func() { span.End() })
	return ctx, span
}

func addIn(t *testing.T, ctx context.Context, db *gorm.DB, s *Store, topic string) {
	t.Helper()
	require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.Add(tx, topic, []byte(topic))
	}))
}

func stored(t *testing.T, db *gorm.DB, s *Store) []*Message {
	t.Helper()
	var list []*Message
	require.NoError(t, db.Table(s.Table()).Order("id").Find(&list).Error)
	return list
}

func TestAddHeadersAndDropHeaders(t *testing.T) {
	db, s := newTable(t)
	require.NoError(t, AddHeaders(db, s.Table()))
	var typ, nullable string
	require.NoError(t, db.Raw(`SELECT column_type, is_nullable FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'headers'`, s.Table()).
		Row().Scan(&typ, &nullable))
	assert.Equal(t, "blob", typ)
	assert.Equal(t, "YES", nullable)
	require.NoError(t, DropHeaders(db, s.Table()))
	var n int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'headers'`, s.Table()).Scan(&n).Error)
	assert.Zero(t, n)
}

func TestAddKeepsTheTraceOfItsTransaction(t *testing.T) {
	db, s := newTable(t)
	require.NoError(t, AddHeaders(db, s.Table()))
	ctx, span := request(t)
	addIn(t, ctx, db, s, "traced")
	addIn(t, context.Background(), db, s, "untraced")

	list := stored(t, db, s)
	require.Len(t, list, 2)
	assert.Contains(t, string(list[0].Headers), "traceparent")
	got := trace.SpanContextFromContext(list[0].TraceContext(context.Background()))
	assert.Equal(t, span.SpanContext().TraceID(), got.TraceID())
	assert.Nil(t, list[1].Headers, "no trace, no headers")
	assert.Equal(t, context.Background(), list[1].TraceContext(context.Background()))
}

// A table not yet upgraded keeps working: the messages carry no trace.
func TestAddWithoutTheHeadersColumn(t *testing.T) {
	db, s := newTable(t)
	ctx, _ := request(t)
	addIn(t, ctx, db, s, "a")
	addIn(t, ctx, db, s.Scope("b"), "b")
	list := stored(t, db, s)
	require.Len(t, list, 2)
	assert.Nil(t, list[0].Headers)

	n, err := newWorker(t, db, s, Config{}, HandlerFunc(func(_ context.Context, m []*Message) (int, error) {
		return len(m), nil
	})).ProcessBatch(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, n, "a version 1 table is read as before")
}

// The trace of the change goes on with the publish and reaches the consumer.
func TestJetStreamHandlerCarriesTheTrace(t *testing.T) {
	db, s := newTable(t)
	require.NoError(t, AddHeaders(db, s.Table()))
	ctx, span := request(t)
	topic := fmt.Sprintf("trace.t%d", tables.Load())
	addIn(t, ctx, db, s, topic)
	m := connect(t, "trace")

	n, err := JetStreamHandler(m, "svc", 0).Handle(context.Background(), stored(t, db, s))
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	sends := tracingtest.Ended("send " + topic)
	require.Len(t, sends, 1)
	assert.Equal(t, span.SpanContext().TraceID(), sends[0].SpanContext().TraceID())
	assert.Equal(t, span.SpanContext().SpanID(), sends[0].Parent().SpanID())

	cons, err := m.JetStream().OrderedConsumer(context.Background(), "trace", jetstream.OrderedConsumerConfig{FilterSubjects: []string{topic}})
	require.NoError(t, err)
	msg, err := cons.Next(jetstream.FetchMaxWait(5 * time.Second))
	require.NoError(t, err)
	cctx, cspan := mq.StartConsume(context.Background(), msg)
	cspan.End()
	assert.Equal(t, span.SpanContext().TraceID(), trace.SpanContextFromContext(cctx).TraceID())
	procs := tracingtest.Ended("process " + topic)
	require.Len(t, procs, 1)
	assert.Equal(t, sends[0].SpanContext().SpanID(), procs[0].Parent().SpanID(), "the consumer's span is a child of the publish")
	assert.Equal(t, trace.SpanKindConsumer, procs[0].SpanKind())
}

// With tracing off, a message is stored without headers, even in a trace.
func TestAddUntracedWhenTracingIsOff(t *testing.T) {
	db, s := newTable(t)
	require.NoError(t, AddHeaders(db, s.Table()))
	ctx, _ := request(t)
	tracingtest.Disabled(t)
	addIn(t, ctx, db, s, "a")

	list := stored(t, db, s)
	require.Len(t, list, 1)
	assert.Nil(t, list[0].Headers)
}
