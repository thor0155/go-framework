package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

func TestClientCarriesTheTrace(t *testing.T) {
	tracingtest.Recorder()
	var parent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parent = r.Header.Get("traceparent")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()

	ctx, req := otel.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	require.NoError(t, NewClient(srv.URL, time.Second).Do(ctx, http.MethodPost, "/internal/v1/debit", nil, nil))
	req.End()

	spans := tracingtest.Ended("POST /internal/v1/debit")
	require.Len(t, spans, 1)
	s := spans[0]
	assert.Equal(t, trace.SpanKindClient, s.SpanKind())
	assert.Equal(t, req.SpanContext().SpanID(), s.Parent().SpanID())
	assert.Equal(t, "00-"+s.SpanContext().TraceID().String()+"-"+s.SpanContext().SpanID().String()+"-01", parent,
		"the server gets the client span as its parent")
}

// A call outside any trace starts none: background work would bury the
// traces worth looking at.
func TestClientOutsideATrace(t *testing.T) {
	rec := tracingtest.Recorder()
	before := len(rec.Ended())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()
	require.NoError(t, NewClient(srv.URL, time.Second).Do(context.Background(), http.MethodGet, "/x", nil, nil))
	assert.Len(t, rec.Ended(), before)
}

// With tracing off, a call gets no span and sends no traceparent.
func TestClientUntracedWhenTracingIsOff(t *testing.T) {
	rec := tracingtest.Recorder()
	tracingtest.Disabled(t)
	var parent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parent = r.Header.Get("traceparent")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()

	ctx, req := otel.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	before := len(rec.Ended())
	require.NoError(t, NewClient(srv.URL, time.Second).Do(ctx, http.MethodPost, "/internal/v1/debit", nil, nil))
	assert.Len(t, rec.Ended(), before)
	req.End()
	assert.Empty(t, parent)
}
