package tracing

import (
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Sampler records ratio of the new traces, and follows the parent's decision
// for a span in a trace that arrived. A new trace that would start with a
// client or producer span is never recorded: those come from background
// work (a worker polling its table, a cache refresh), not from a request or
// a message, and would bury the traces worth looking at.
func Sampler(ratio float64) sdktrace.Sampler {
	return sdktrace.ParentBased(rootSampler{next: sdktrace.TraceIDRatioBased(ratio)})
}

type rootSampler struct{ next sdktrace.Sampler }

func (s rootSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	if p.Kind == trace.SpanKindClient || p.Kind == trace.SpanKindProducer {
		return sdktrace.SamplingResult{Decision: sdktrace.Drop,
			Tracestate: trace.SpanContextFromContext(p.ParentContext).TraceState()}
	}
	return s.next.ShouldSample(p)
}

func (s rootSampler) Description() string {
	return "NoBackgroundRoots{" + s.next.Description() + "}"
}
