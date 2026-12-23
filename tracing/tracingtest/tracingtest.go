// Package tracingtest records the spans a test makes, for tests of code that
// is traced (package tracing).
package tracingtest

import (
	"context"
	"testing"

	"github.com/thor0155/go-framework/tracing"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Recorder is an active Tracing that records, in memory, every span the
// production sampler (tracing.Sampler(1)) keeps. Give it to the component
// under test in place of the process's Tracing.
type Recorder struct {
	*tracing.Tracing
	spans *tracetest.SpanRecorder
}

// New is a Recorder of its own for t, shut down when t ends.
func New(t testing.TB) *Recorder {
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans), sdktrace.WithSampler(tracing.Sampler(1)))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return &Recorder{Tracing: tracing.FromProvider(tp), spans: spans}
}

// Ended returns the ended spans, oldest first.
func (r *Recorder) Ended() []sdktrace.ReadOnlySpan { return r.spans.Ended() }

// Named returns the ended spans named name, oldest first.
func (r *Recorder) Named(name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range r.spans.Ended() {
		if s.Name() == name {
			out = append(out, s)
		}
	}
	return out
}
