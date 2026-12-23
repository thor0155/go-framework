package tracing

import (
	"context"

	"github.com/cockroachdb/errors"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// newExporter makes the OTLP exporter of cfg.Protocol. Neither connects
// until it first sends. Both also read the standard OTEL_EXPORTER_OTLP_*
// variables the configuration leaves unset, such as
// OTEL_EXPORTER_OTLP_HEADERS for a receiver that wants an API key.
func newExporter(cfg *Config) (sdktrace.SpanExporter, error) {
	switch cfg.Protocol {
	case ProtocolGRPC:
		opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(cfg.Endpoint), otlptracegrpc.WithTimeout(cfg.ExportTimeout)}
		if cfg.Insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		}
		exp, err := otlptracegrpc.New(context.Background(), opts...)
		if err != nil {
			return nil, errors.Wrap(err, "tracing: grpc exporter")
		}
		return exp, nil
	case ProtocolHTTP:
		opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(cfg.Endpoint), otlptracehttp.WithTimeout(cfg.ExportTimeout)}
		if cfg.Insecure {
			opts = append(opts, otlptracehttp.WithInsecure())
		}
		exp, err := otlptracehttp.New(context.Background(), opts...)
		if err != nil {
			return nil, errors.Wrap(err, "tracing: http exporter")
		}
		return exp, nil
	default:
		return nil, errors.Errorf("tracing: unknown protocol %q, want %q or %q", cfg.Protocol, ProtocolGRPC, ProtocolHTTP)
	}
}
