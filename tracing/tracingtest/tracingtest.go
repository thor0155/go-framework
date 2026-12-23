// Package tracingtest records the spans a test makes, for tests of code that
// is traced (package tracing).
package tracingtest

import (
	"sync"

	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var (
	once     sync.Once
	recorder *tracetest.SpanRecorder
)

// Recorder sets, once per test binary, the global tracer provider to one
// that records every span the production sampler (tracing.Sampler(1)) keeps,
// and the W3C propagator, as tracing.New and Init do; it returns the
// recorder. Once only: the tracers packages took before keep the first
// provider set.
func Recorder() *tracetest.SpanRecorder {
	once.Do(func() {
		recorder = tracetest.NewSpanRecorder()
		otel.SetTracerProvider(sdktrace.NewTracerProvider(
			sdktrace.WithSpanProcessor(recorder),
			sdktrace.WithSampler(tracing.Sampler(1)),
		))
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	})
	return recorder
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
