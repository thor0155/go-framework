package tracing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/config"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

func sample(s sdktrace.Sampler, parent context.Context, kind trace.SpanKind) sdktrace.SamplingDecision {
	return s.ShouldSample(sdktrace.SamplingParameters{
		ParentContext: parent, TraceID: trace.TraceID{1}, Name: "x", Kind: kind,
	}).Decision
}

func parent(sampled bool) context.Context {
	cfg := trace.SpanContextConfig{TraceID: trace.TraceID{2}, SpanID: trace.SpanID{3}, Remote: true}
	if sampled {
		cfg.TraceFlags = trace.FlagsSampled
	}
	return trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(cfg))
}

func TestSamplerStartsTracesAtServersAndConsumers(t *testing.T) {
	s := Sampler(1)
	for _, k := range []trace.SpanKind{trace.SpanKindServer, trace.SpanKindConsumer, trace.SpanKindInternal} {
		assert.Equal(t, sdktrace.RecordAndSample, sample(s, context.Background(), k), k.String())
	}
}

// A worker polling its table or a cache refresh makes client spans with no
// parent: they would bury the traces of requests.
func TestSamplerDropsBackgroundRoots(t *testing.T) {
	s := Sampler(1)
	for _, k := range []trace.SpanKind{trace.SpanKindClient, trace.SpanKindProducer} {
		assert.Equal(t, sdktrace.Drop, sample(s, context.Background(), k), k.String())
	}
}

func TestSamplerFollowsTheParent(t *testing.T) {
	s := Sampler(1)
	assert.Equal(t, sdktrace.RecordAndSample, sample(s, parent(true), trace.SpanKindClient))
	assert.Equal(t, sdktrace.Drop, sample(s, parent(false), trace.SpanKindServer))
}

// The ratio decides on the trace id: an id above the ratio's bound is not
// recorded.
func TestSamplerRatio(t *testing.T) {
	p := sdktrace.SamplingParameters{ParentContext: context.Background(), Kind: trace.SpanKindServer,
		TraceID: trace.TraceID{0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x0f}}
	assert.Equal(t, sdktrace.Drop, Sampler(0.5).ShouldSample(p).Decision)
	assert.Equal(t, sdktrace.RecordAndSample, Sampler(1).ShouldSample(p).Decision)
}

func TestLogFields(t *testing.T) {
	assert.Empty(t, LogFields(context.Background()))
	assert.Empty(t, LogFields(parent(false)), "a trace that is not recorded has no trace to link to")
	assert.Equal(t, "", TraceID(parent(false)))

	f := LogFields(parent(true))
	require.Len(t, f, 2)
	assert.Equal(t, TraceIDKey, f[0].Key)
	assert.Equal(t, "02000000000000000000000000000000", f[0].String)
	assert.Equal(t, SpanIDKey, f[1].Key)
	assert.Equal(t, "0300000000000000", f[1].String)
	assert.Equal(t, f[0].String, TraceID(parent(true)))
}

func TestConfigDefaults(t *testing.T) {
	c := Config{}
	c.ApplyDefaults()
	assert.Equal(t, 1.0, c.SampleRatio)
	assert.Equal(t, ProtocolGRPC, c.Protocol)
	assert.NotZero(t, c.ExportTimeout)
	assert.Equal(t, config.GetBuildVersion(), c.ServiceVersion)
	assert.Equal(t, string(config.GetEnvName()), c.Environment)

	c = Config{SampleRatio: 0.25, ServiceVersion: "v1.2.3", Environment: "prod"}
	c.ApplyDefaults()
	assert.Equal(t, 0.25, c.SampleRatio)
	assert.Equal(t, "v1.2.3", c.ServiceVersion)
	assert.Equal(t, "prod", c.Environment)
}

func TestNewNeedsServiceAndEndpoint(t *testing.T) {
	_, err := New(&Config{Active: true, Endpoint: "tempo:4317"}, zap.NewNop())
	assert.ErrorContains(t, err, "serviceName")
	_, err = New(&Config{Active: true, ServiceName: "svc"}, zap.NewNop())
	assert.ErrorContains(t, err, "endpoint")
}

// The exporter connects when it first sends, so New succeeds with no
// receiver, and Close gives up on the spans it cannot send within ctx.
func TestNewAndClose(t *testing.T) {
	cfg := &Config{Active: true, ServiceName: "svc", Endpoint: "127.0.0.1:1", Insecure: true}
	cfg.ApplyDefaults()
	tr, err := New(cfg, zap.NewNop())
	require.NoError(t, err)
	assert.True(t, tr.Active())
	assert.Equal(t, Phase, tr.Phase())
	require.NoError(t, tr.Init())
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	_ = tr.Close(ctx)
}

func TestUnknownProtocol(t *testing.T) {
	cfg := &Config{Active: true, ServiceName: "svc", Endpoint: "tempo:4317", Protocol: "udp"}
	cfg.ApplyDefaults()
	_, err := New(cfg, zap.NewNop())
	assert.ErrorContains(t, err, `unknown protocol "udp"`)
}

// Inactive (and nil), every method steps aside: no-op tracers and spans,
// nothing bound, injected or extracted.
func TestInactiveStepsAside(t *testing.T) {
	inactive, err := New(&Config{}, zap.NewNop())
	require.NoError(t, err)
	var nilTracing *Tracing
	for name, tr := range map[string]*Tracing{"inactive": inactive, "disabled": Disabled(), "nil": nilTracing} {
		t.Run(name, func(t *testing.T) {
			assert.False(t, tr.Active())
			_, span := tr.Tracer("x").Start(context.Background(), "x")
			assert.False(t, span.IsRecording())

			ctx := parent(true) // in a sampled trace
			c := propagation.MapCarrier{}
			tr.Inject(ctx, c)
			assert.Empty(t, c)
			c = propagation.MapCarrier{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}
			assert.Equal(t, context.Background(), tr.Extract(context.Background(), c))

			pctx, span := tr.StartPublish(context.Background(), Message{System: "nats", Destination: "a", Carrier: c})
			assert.False(t, span.IsRecording())
			assert.Equal(t, context.Background(), pctx)

			assert.Empty(t, tr.GinMiddleware(nil))
			assert.Equal(t, http.DefaultTransport, tr.HTTPTransport(http.DefaultTransport))
			assert.Equal(t, grpc.EmptyDialOption{}, tr.GRPCDialOption())
			assert.Equal(t, grpc.EmptyServerOption{}, tr.GRPCServerOption(nil))
			assert.NoError(t, tr.Close(context.Background()))
		})
	}
}

// StartPublish writes the producer span into the carrier, and StartConsume
// continues it: the consumer span is the child of the producer's.
func TestMessagingCarriesTheTrace(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tr := FromProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans), sdktrace.WithSampler(Sampler(1))))
	ctx, req := tr.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))

	header := propagation.MapCarrier{}
	_, send := tr.StartPublish(ctx, Message{System: "kafka", Destination: "orders", Carrier: header})
	End(send, nil)
	req.End()
	assert.Contains(t, header, "traceparent")

	_, process := tr.StartConsume(context.Background(), Message{System: "kafka", Destination: "orders",
		Carrier: header, ConsumerGroup: "billing"})
	End(process, errors.New("boom"))

	ended := spans.Ended()
	require.Len(t, ended, 3)
	sendSpan, processSpan := ended[0], ended[2]
	assert.Equal(t, "send orders", sendSpan.Name())
	assert.Equal(t, trace.SpanKindProducer, sendSpan.SpanKind())
	assert.Equal(t, "process orders", processSpan.Name())
	assert.Equal(t, trace.SpanKindConsumer, processSpan.SpanKind())
	assert.Equal(t, sendSpan.SpanContext().TraceID(), processSpan.SpanContext().TraceID())
	assert.Equal(t, sendSpan.SpanContext().SpanID(), processSpan.Parent().SpanID())
	assert.Equal(t, otelcodes.Error, processSpan.Status().Code, "End marks the failure")
	attrs := map[string]string{}
	for _, a := range processSpan.Attributes() {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	assert.Equal(t, "kafka", attrs["messaging.system.name"])
	assert.Equal(t, "orders", attrs["messaging.destination.name"])
	assert.Equal(t, "billing", attrs["messaging.consumer.group.name"])
}

// Over OTLP/HTTP the spans go to /v1/traces of the endpoint, as protobuf.
func TestHTTPProtocolSendsTheSpans(t *testing.T) {
	got := make(chan *http.Request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case got <- r:
		default:
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer srv.Close()

	cfg := &Config{Active: true, ServiceName: "svc", Endpoint: strings.TrimPrefix(srv.URL, "http://"),
		Insecure: true, Protocol: ProtocolHTTP}
	cfg.ApplyDefaults()
	tr, err := New(cfg, zap.NewNop())
	require.NoError(t, err)
	_, span := tr.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	span.End()
	require.NoError(t, tr.Close(context.Background()), "sends the batch")

	select {
	case r := <-got:
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1/traces", r.URL.Path)
		assert.Equal(t, "application/x-protobuf", r.Header.Get("Content-Type"))
	default:
		t.Fatal("no export reached the receiver")
	}
}
