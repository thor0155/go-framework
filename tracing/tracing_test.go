package tracing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/config"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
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
	assert.NotZero(t, c.ExportTimeout)
	assert.Equal(t, config.GetBuildVersion(), c.ServiceVersion)
	assert.Equal(t, string(config.GetEnvName()), c.Environment)

	c = Config{SampleRatio: 0.25, ServiceVersion: "v1.2.3", Environment: "prod"}
	c.ApplyDefaults()
	assert.Equal(t, 0.25, c.SampleRatio)
	assert.Equal(t, "v1.2.3", c.ServiceVersion)
	assert.Equal(t, "prod", c.Environment)
}

func TestInitNeedsServiceAndEndpoint(t *testing.T) {
	err := New(&Config{Active: true, Endpoint: "tempo:4317"}, zap.NewNop()).Init()
	assert.ErrorContains(t, err, "serviceName")
	err = New(&Config{Active: true, ServiceName: "svc"}, zap.NewNop()).Init()
	assert.ErrorContains(t, err, "endpoint")
}

// The exporter connects when it first sends, so Init succeeds with no
// receiver, and Close gives up on the spans it cannot send within ctx.
func TestInitAndClose(t *testing.T) {
	cfg := &Config{Active: true, ServiceName: "svc", Endpoint: "127.0.0.1:1", Insecure: true}
	cfg.ApplyDefaults()
	tr := New(cfg, zap.NewNop())
	assert.True(t, tr.Active())
	assert.Equal(t, Phase, tr.Phase())
	require.NoError(t, tr.Init())
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	_ = tr.Close(ctx)
	assert.NoError(t, New(cfg, zap.NewNop()).Close(context.Background()), "closing one never initialised")
}
