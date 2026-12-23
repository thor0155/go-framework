package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const (
	callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpan  = "00f067aa0ba902b7"
)

func TestRequestContinuesTheCallersTrace(t *testing.T) {
	tracingtest.Recorder()
	core, logs := observer.New(zap.InfoLevel)
	r := NewGinRouter(zap.New(core), &HttpServerConfig{}, RouterRegistries{members{release: make(chan struct{})}}, nil)

	req := httptest.NewRequest(http.MethodGet, "/members/7", nil)
	req.Header.Set("traceparent", "00-"+callerTrace+"-"+callerSpan+"-01")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	spans := tracingtest.Ended("GET /members/:id")
	require.NotEmpty(t, spans, "named after the route")
	s := spans[len(spans)-1]
	assert.Equal(t, trace.SpanKindServer, s.SpanKind())
	assert.Equal(t, callerTrace, s.SpanContext().TraceID().String())
	assert.Equal(t, callerSpan, s.Parent().SpanID().String())

	entries := logs.FilterField(zap.String(tracing.TraceIDKey, callerTrace)).All()
	require.Len(t, entries, 1, "the request log line carries the trace id")
	assert.Equal(t, "/members/7", entries[0].ContextMap()["path"])
}

func TestProbesAndScrapesGetNoSpan(t *testing.T) {
	rec := tracingtest.Recorder()
	before := len(rec.Ended())
	r := NewGinRouter(zap.NewNop(), &HttpServerConfig{}, nil, nil)
	for _, p := range healthPaths {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		require.Equal(t, http.StatusOK, w.Code, p)
	}
	assert.Len(t, rec.Ended(), before)
}

// With tracing off, a request gets no span and its log line no trace id.
func TestRequestUntracedWhenTracingIsOff(t *testing.T) {
	rec := tracingtest.Recorder()
	tracingtest.Disabled(t)
	before := len(rec.Ended())
	core, logs := observer.New(zap.InfoLevel)
	r := NewGinRouter(zap.New(core), &HttpServerConfig{}, RouterRegistries{members{release: make(chan struct{})}}, nil)

	req := httptest.NewRequest(http.MethodGet, "/members/7", nil)
	req.Header.Set("traceparent", "00-"+callerTrace+"-"+callerSpan+"-01")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	assert.Len(t, rec.Ended(), before)
	assert.Empty(t, logs.FilterField(zap.String(tracing.TraceIDKey, callerTrace)).All())
}
