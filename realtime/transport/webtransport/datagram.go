package webtransport

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/quic-go/quic-go"
	"github.com/thor0155/go-framework/realtime/transport"
)

// Datagrams are always available on WebTransport: they share the session (and
// the QUIC connection) with the streams, so there is nothing to switch on.
// The payload limit is the protocol constant transport.MaxDatagramPayload.
var _ transport.DatagramConn = (*conn)(nil)

func (c *conn) MaxDatagramPayload() int { return transport.MaxDatagramPayload }

func (c *conn) SendDatagram(m transport.Message) error {
	if len(m.Payload) > transport.MaxDatagramPayload {
		return transport.ErrDatagramTooLarge
	}
	err := c.sess.SendDatagram(transport.EncodeDatagram(m))
	var tooLarge *quic.DatagramTooLargeError
	if errors.As(err, &tooLarge) {
		// the current path cannot carry it even though it is within transport.MaxDatagramPayload
		return errors.Mark(errors.Wrapf(err, "webtransport: path limit %d", tooLarge.MaxDatagramPayloadSize), transport.ErrDatagramTooLarge)
	}
	return wrapErr(err)
}

func (c *conn) ReceiveDatagram(ctx context.Context) (transport.Message, error) {
	for {
		b, err := c.sess.ReceiveDatagram(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return transport.Message{}, errors.Mark(err, transport.ErrClosed)
			}
			return transport.Message{}, wrapErr(err)
		}
		m, err := transport.DecodeDatagram(b, transport.MaxDatagramPayload)
		if err != nil {
			continue // unreliable by nature: drop malformed or oversized datagrams
		}
		return m, nil
	}
}
