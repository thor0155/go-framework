package tracing

import (
	"context"

	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

// The log fields that tie a log line to its trace: Loki's derived field and
// Tempo's "logs for this span" look for trace_id.
const (
	TraceIDKey = "trace_id"
	SpanIDKey  = "span_id"
)

// LogFields are the trace_id and span_id of ctx's span, for a log line
// written while handling it; none when ctx is in no recorded trace.
func LogFields(ctx context.Context) []zap.Field {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.IsSampled() {
		return nil
	}
	return []zap.Field{zap.String(TraceIDKey, sc.TraceID().String()), zap.String(SpanIDKey, sc.SpanID().String())}
}

// TraceID is ctx's trace id, "" when ctx is in no recorded trace.
func TraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.IsSampled() {
		return ""
	}
	return sc.TraceID().String()
}
