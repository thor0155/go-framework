// Package tracing sends a process's spans to an OpenTelemetry (OTLP)
// receiver, such as Grafana Tempo. Its Tracing object is what the
// framework's components trace through: they take the small interfaces it
// implements (interfaces.go), and it never sets the OpenTelemetry globals'
// tracer provider or propagator. Inactive, every method steps aside. See
// README.md.
package tracing

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/obj"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"
)

// Phase is the lifecycle phase of tracing: initialized before every other
// component (databases and message queues are phase 1), and closed after
// them, so the spans of the last requests are still sent.
const Phase int = 2

// Name is the lifecycle name.
const Name = "tracing"

// instrumentation names the tracer of the spans this package starts itself
// (messaging).
const instrumentation = "github.com/thor0155/go-framework/tracing"

// Tracing holds the process's tracer provider and propagator, and implements
// every interface of interfaces.go. Active, spans are batched and sent in the
// background; inactive (or nil), every method steps aside: no-op tracers, no
// instrumentation bound, nothing injected or extracted.
type Tracing struct {
	cfg    *Config
	logger *zap.Logger
	tp     *sdktrace.TracerProvider // nil: inactive
	prop   propagation.TextMapPropagator
}

var (
	_ obj.Component = (*Tracing)(nil)
	_ obj.Closeable = (*Tracing)(nil)
	_ obj.Phaseable = (*Tracing)(nil)
	_ Provider      = (*Tracing)(nil)
)

// New makes the tracing of cfg. Active, it builds the OTLP exporter, which
// connects only when it first sends, and the tracer provider, so components
// built before the lifecycle starts (servers, clients) trace from the start.
func New(cfg *Config, logger *zap.Logger) (*Tracing, error) {
	t := &Tracing{cfg: cfg, logger: logger.Named(Name)}
	if !cfg.Active {
		return t, nil
	}
	if cfg.ServiceName == "" {
		return nil, errors.New("tracing: serviceName is empty")
	}
	if cfg.Endpoint == "" {
		return nil, errors.New("tracing: endpoint is empty")
	}
	exp, err := newExporter(cfg)
	if err != nil {
		return nil, err
	}
	res, err := newResource(cfg)
	if err != nil {
		return nil, err
	}
	t.tp = sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(Sampler(cfg.SampleRatio)),
	)
	t.prop = newPropagator()
	return t, nil
}

// FromProvider is an active Tracing on tp, outside the lifecycle: for tests
// (package tracingtest), or a process that sets up its own SDK.
func FromProvider(tp *sdktrace.TracerProvider) *Tracing {
	return &Tracing{cfg: &Config{Active: true}, logger: zap.NewNop(), tp: tp, prop: newPropagator()}
}

// Disabled is an inactive Tracing: what to give a component that should not
// trace, in tests above all. Components given nil use it too.
func Disabled() *Tracing { return &Tracing{cfg: &Config{}, logger: zap.NewNop()} }

// newPropagator is the W3C Trace Context and Baggage, the propagator of
// every carrier: HTTP and NATS headers, gRPC metadata, outbox rows.
func newPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
}

func (t *Tracing) Name() string { return Name }
func (t *Tracing) Phase() int   { return Phase }

// Active reports whether this Tracing records and sends spans.
func (t *Tracing) Active() bool { return t != nil && t.tp != nil }

// Init logs the exporter's errors, which OpenTelemetry reports through its
// error handler, as warnings. The lifecycle runs it only when active.
func (t *Tracing) Init() error {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		t.logger.Warn("opentelemetry", zap.Error(err))
	}))
	t.logger.Info("tracing started", zap.String("endpoint", t.cfg.Endpoint), zap.String("protocol", t.cfg.Protocol),
		zap.String("service", t.cfg.ServiceName), zap.Float64("sampleRatio", t.cfg.SampleRatio))
	return nil
}

// Close sends the buffered spans, within ctx, and stops the provider.
func (t *Tracing) Close(ctx context.Context) error {
	if !t.Active() {
		return nil
	}
	if err := t.tp.Shutdown(ctx); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// Tracer implements Tracers.
func (t *Tracing) Tracer(name string) trace.Tracer {
	if !t.Active() {
		return noop.NewTracerProvider().Tracer(name)
	}
	return t.tp.Tracer(name)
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
	if err != nil {
		return nil, errors.Wrap(err, "tracing: resource")
	}
	return res, nil
}
