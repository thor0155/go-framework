// Package tracing sends a process's spans to an OpenTelemetry (OTLP)
// receiver, such as Grafana Tempo, and is the one place that sets up the
// OpenTelemetry globals the framework's servers and clients record into. See
// README.md.
package tracing

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

// Phase is the lifecycle phase of tracing: set up before every other
// component (databases and message queues are phase 1), and closed after
// them, so the spans of the last requests are still sent.
const Phase int = 2

// Name is the lifecycle name.
const Name = "tracing"

// ProvideSet provides the Tracing and its lifecycle Objects.
var ProvideSet = wire.NewSet(ProvideConfig, New, ProvideObjects)

// Objects are the lifecycle objects of tracing.
type Objects obj.Objects

// ProvideObjects returns the Tracing, for the lifecycle.
func ProvideObjects(t *Tracing) Objects { return Objects{t} }

// Tracing is a lifecycle component: Init sets the global tracer provider,
// Close sends the spans still buffered and stops.
type Tracing struct {
	cfg    *Config
	logger *zap.Logger
	tp     *sdktrace.TracerProvider
}

var (
	_ obj.Component = (*Tracing)(nil)
	_ obj.Closeable = (*Tracing)(nil)
	_ obj.Phaseable = (*Tracing)(nil)
)

// New sets the global propagator to W3C Trace Context and Baggage, active or
// not, so the framework's servers and clients pass the trace context of a
// request or message on even where this process records no span.
func New(cfg *Config, logger *zap.Logger) *Tracing {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return &Tracing{cfg: cfg, logger: logger.Named(Name)}
}

func (t *Tracing) Name() string { return Name }
func (t *Tracing) Phase() int   { return Phase }
func (t *Tracing) Active() bool { return t.cfg.Active }

// Init makes the exporter, which connects when it first sends, and sets the
// global tracer provider: spans are batched and sent in the background.
func (t *Tracing) Init() error {
	cfg := t.cfg
	if cfg.ServiceName == "" {
		return errors.New("tracing: serviceName is empty")
	}
	if cfg.Endpoint == "" {
		return errors.New("tracing: endpoint is empty")
	}
	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(cfg.Endpoint), otlptracegrpc.WithTimeout(cfg.ExportTimeout)}
	if cfg.Insecure {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	exp, err := otlptracegrpc.New(context.Background(), opts...)
	if err != nil {
		return errors.Wrap(err, "tracing: exporter")
	}
	res, err := newResource(cfg)
	if err != nil {
		return err
	}
	t.tp = sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(Sampler(cfg.SampleRatio)),
	)
	otel.SetTracerProvider(t.tp)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		t.logger.Warn("opentelemetry", zap.Error(err))
	}))
	t.logger.Info("tracing started", zap.String("endpoint", cfg.Endpoint), zap.String("service", cfg.ServiceName),
		zap.Float64("sampleRatio", cfg.SampleRatio))
	return nil
}

// Close sends the buffered spans, within ctx, and stops the provider.
func (t *Tracing) Close(ctx context.Context) error {
	if t.tp == nil {
		return nil
	}
	return errors.WithStack(t.tp.Shutdown(ctx))
}

// newResource describes the process: the configured service, the
// OTEL_RESOURCE_ATTRIBUTES and OTEL_SERVICE_NAME variables (e.g. the pod's
// name, set by its manifest) and the SDK.
func newResource(cfg *Config) (*resource.Resource, error) {
	attrs := []resource.Option{resource.WithAttributes(semconv.ServiceName(cfg.ServiceName))}
	if cfg.ServiceVersion != "" {
		attrs = append(attrs, resource.WithAttributes(semconv.ServiceVersion(cfg.ServiceVersion)))
	}
	if cfg.Environment != "" {
		attrs = append(attrs, resource.WithAttributes(semconv.DeploymentEnvironmentNameKey.String(cfg.Environment)))
	}
	attrs = append(attrs,
		resource.WithSchemaURL(semconv.SchemaURL),
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
	)
	res, err := resource.New(context.Background(), attrs...)
	return res, errors.Wrap(err, "tracing: resource")
}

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
