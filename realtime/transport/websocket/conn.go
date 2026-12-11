package websocket

import (
	"context"
	"errors"
	"io"
	"net"

	cerrors "github.com/cockroachdb/errors"
	"github.com/coder/websocket"
	"github.com/thor0155/go-framework/realtime/transport"
)

// Application close codes are mapped into the private range 4000-4999.
const appCloseBase = 4000

type conn struct {
	ws         *websocket.Conn
	ctx        context.Context
	remoteAddr net.Addr
	maxPayload int
}

var _ transport.Conn = (*conn)(nil)

func (c *conn) Primary() transport.MessageStream { return primaryStream{c} }

func (c *conn) RemoteAddr() net.Addr { return c.remoteAddr }

func (c *conn) Close(code transport.CloseCode, reason string) error {
	status := websocket.StatusNormalClosure
	if code != transport.CloseNormal {
		status = websocket.StatusCode(appCloseBase + int(code))
	}
	if len(reason) > 120 { // control frame payload limit is 125 bytes
		reason = reason[:120]
	}
	return wrapErr(c.ws.Close(status, reason))
}

// primaryStream is the only stream of a WebSocket connection.
type primaryStream struct{ c *conn }

// Close of the primary stream is a normal connection close.
func (s primaryStream) Close() error { return s.c.Close(transport.CloseNormal, "") }

func (s primaryStream) ReadMessage() (transport.Message, error) {
	c := s.c
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return transport.Message{}, wrapErr(err)
		}
		if typ != websocket.MessageBinary {
			// text frames are not part of the protocol
			continue
		}
		m, err := transport.DecodeFrame(data, c.maxPayload)
		if err != nil {
			return transport.Message{}, err
		}
		return m, nil
	}
}

func (s primaryStream) WriteMessage(m transport.Message) error {
	return wrapErr(s.c.ws.Write(s.c.ctx, websocket.MessageBinary, transport.EncodeFrame(m)))
}

func wrapErr(err error) error {
	if err == nil {
		return nil
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd:
		return cerrors.Mark(err, transport.ErrClosed)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return cerrors.Mark(err, transport.ErrClosed)
	}
	return cerrors.WithStack(err)
}
