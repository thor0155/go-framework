package mq

import (
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/otel/propagation"
)

// system is the messaging.system.name of NATS messages' spans.
const system = "nats"

// HeaderCarrier lets a tracing.Propagator read and write a NATS header. Its
// keys are kept as given ("traceparent"), as other languages' clients expect:
// NATS header keys are case sensitive.
type HeaderCarrier nats.Header

var _ propagation.TextMapCarrier = HeaderCarrier(nil)

func (c HeaderCarrier) Get(key string) string { return nats.Header(c).Get(key) }
func (c HeaderCarrier) Set(key, value string) { nats.Header(c)[key] = []string{value} }
func (c HeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}

// PublishMessage describes a message published to subject with header h, for
// tracing.Messaging's StartPublish, which writes the trace into h:
//
//	nm := nats.NewMsg(subject)
//	ctx, span := tr.StartPublish(ctx, mq.PublishMessage(subject, nm.Header))
//	_, err := js.PublishMsg(ctx, nm)
//	tracing.End(span, err)
func PublishMessage(subject string, h nats.Header) tracing.Message {
	return tracing.Message{System: system, Destination: subject, Carrier: HeaderCarrier(h)}
}

// ConsumeMessage describes a JetStream message being handled, for
// tracing.Messaging's StartConsume, which continues the trace its header
// carries:
//
//	ctx, span := tr.StartConsume(ctx, mq.ConsumeMessage(msg))
//	defer span.End()
func ConsumeMessage(msg jetstream.Msg) tracing.Message {
	m := tracing.Message{System: system, Destination: msg.Subject()}
	if h := msg.Headers(); len(h) > 0 {
		m.Carrier = HeaderCarrier(h)
	}
	if md, err := msg.Metadata(); err == nil {
		m.ConsumerGroup = md.Consumer
	}
	return m
}
