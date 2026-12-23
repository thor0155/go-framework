package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel/trace"
)

// echo answers every call, and keeps the traceparent header it got.
func echo(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var parent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parent = r.Header.Get("traceparent")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &parent
}

func TestClientCarriesTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	srv, parent := echo(t)

	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	require.NoError(t, NewClient(srv.URL, time.Second, WithTracing(rec)).Do(ctx, http.MethodPost, "/internal/v1/debit", nil, nil))
	req.End()

	spans := rec.Named("POST /internal/v1/debit")
	require.Len(t, spans, 1)
	s := spans[0]
	assert.Equal(t, trace.SpanKindClient, s.SpanKind())
	assert.Equal(t, req.SpanContext().SpanID(), s.Parent().SpanID())
	assert.Equal(t, "00-"+s.SpanContext().TraceID().String()+"-"+s.SpanContext().SpanID().String()+"-01", *parent,
		"the server gets the client span as its parent")
}

// A call outside any trace starts none: background work would bury the
// traces worth looking at.
func TestClientOutsideATrace(t *testing.T) {
	rec := tracingtest.New(t)
	srv, _ := echo(t)
	require.NoError(t, NewClient(srv.URL, time.Second, WithTracing(rec)).Do(context.Background(), http.MethodGet, "/x", nil, nil))
	assert.Empty(t, rec.Ended())
}

// Without WithTracing, or with tracing inactive, a call gets no span and
// sends no traceparent.
func TestClientUntracedWithoutTracing(t *testing.T) {
	rec := tracingtest.New(t) // only for the caller's own span
	srv, parent := echo(t)
	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	defer req.End()
	for name, c := range map[string]*Client{
		"no option": NewClient(srv.URL, time.Second),
		"inactive":  NewClient(srv.URL, time.Second, WithTracing(tracing.Disabled())),
	} {
		require.NoError(t, c.Do(ctx, http.MethodPost, "/internal/v1/debit", nil, nil), name)
		assert.Empty(t, *parent, name)
	}
	assert.Empty(t, rec.Ended())
}
