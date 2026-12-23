// Package tracingtest records the spans a test makes, for tests of code that
// is traced (package tracing).
package tracingtest

import (
	"sync"
	"testing"

	"github.com/thor0155/go-framework/tracing"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var (
	once     sync.Once
	recorder *tracetest.SpanRecorder
)

// Recorder installs, once per test binary, a global tracer provider that
// records every span the production sampler (tracing.Sampler(1)) keeps, as
// tracing's Init does with its exporter, and turns tracing.Enabled on; it
// returns the recorder. Once only: the tracers packages took before keep the
// first provider set.
func Recorder() *tracetest.SpanRecorder {
	once.Do(func() {
		recorder = tracetest.NewSpanRecorder()
		tracing.Install(sdktrace.NewTracerProvider(
			sdktrace.WithSpanProcessor(recorder),
			sdktrace.WithSampler(tracing.Sampler(1)),
		))
	})
	tracing.SetEnabled(true)
	return recorder
}

// Disabled turns tracing.Enabled off for t, as in a process whose tracing is
// inactive, and back on when t ends. Not for parallel tests.
func Disabled(t testing.TB) {
	tracing.SetEnabled(false)
	t.Cleanup(func() { tracing.SetEnabled(true) })
}

// Ended returns the ended spans named name, oldest first.
func Ended(name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range Recorder().Ended() {
		if s.Name() == name {
			out = append(out, s)
		}
	}
	return out
}
