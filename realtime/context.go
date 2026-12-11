package realtime

import (
	"context"
	"math"
)

const abortIndex = math.MaxInt / 2

// Context is passed to message handlers.
type Context interface {
	context.Context
	Session() Session
	Hub() Hub
	// IsDatagram reports whether the message arrived as a datagram.
	IsDatagram() bool
	// StreamID is the logical stream the message arrived on (PrimaryStream
	// for a datagram, which belongs to no stream).
	StreamID() StreamID
	Type() MessageType
	Payload() []byte
	// Reply sends asynchronously the way the message arrived: on the same
	// stream, or as a datagram.
	Reply(t MessageType, payload []byte) error
	// ReplySync is Reply bypassing the send queue.
	ReplySync(t MessageType, payload []byte) error
	Errors() []error
	// Next runs the pending handlers of the chain; use it only inside middleware.
	Next()
	// Abort prevents pending handlers from being called. It does not stop the current handler.
	Abort()
}

type handlerContext struct {
	context.Context
	hub      Hub
	session  *session
	stream   *stream // nil for a datagram
	msgType  MessageType
	payload  []byte
	index    int
	handlers []Handler
	errors   []error
}

func newHandlerContext(ctx context.Context, hub Hub, s *session, st *stream, t MessageType, payload []byte, handlers []Handler) *handlerContext {
	return &handlerContext{
		Context:  ctx,
		hub:      hub,
		session:  s,
		stream:   st,
		msgType:  t,
		payload:  payload,
		handlers: handlers,
		index:    -1,
	}
}

func (c *handlerContext) Session() Session  { return c.session }
func (c *handlerContext) Hub() Hub          { return c.hub }
func (c *handlerContext) IsDatagram() bool  { return c.stream == nil }
func (c *handlerContext) Type() MessageType { return c.msgType }
func (c *handlerContext) Payload() []byte   { return c.payload }
func (c *handlerContext) Errors() []error   { return c.errors }
func (c *handlerContext) Abort()            { c.index = abortIndex }

func (c *handlerContext) StreamID() StreamID {
	if c.stream == nil {
		return PrimaryStream
	}
	return c.stream.id
}

func (c *handlerContext) Reply(t MessageType, payload []byte) error {
	if c.stream == nil {
		return c.session.SendDatagram(t, payload)
	}
	return c.stream.Send(t, payload)
}

func (c *handlerContext) ReplySync(t MessageType, payload []byte) error {
	if c.stream == nil {
		return c.session.sendDatagramSync(t, payload)
	}
	return c.stream.SendSync(t, payload)
}

func (c *handlerContext) Next() {
	c.index++
	for c.index < len(c.handlers) {
		if err := c.handlers[c.index](c); err != nil {
			c.errors = append(c.errors, err)
		}
		c.index++
	}
}
