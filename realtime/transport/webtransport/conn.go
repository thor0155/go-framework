package webtransport

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/quic-go/webtransport-go"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/utils/nettool"
)

const streamIDPrefixSize = 2

type conn struct {
	sess    *webtransport.Session
	cfg     *Config
	primary *stream
}

var _ transport.MultiStreamConn = (*conn)(nil)

func (c *conn) Primary() transport.MessageStream { return c.primary }

func (c *conn) RemoteAddr() net.Addr { return c.sess.RemoteAddr() }

func (c *conn) Close(code transport.CloseCode, reason string) error {
	return c.sess.CloseWithError(webtransport.SessionErrorCode(code), reason)
}

func (c *conn) AcceptStream(ctx context.Context) (transport.StreamID, transport.MessageStream, error) {
	str, err := c.sess.AcceptStream(ctx)
	if err != nil {
		return 0, nil, wrapErr(err)
	}

	// the logical id prefix must arrive promptly
	_ = str.SetReadDeadline(time.Now().Add(c.cfg.AcceptTimeout))
	var prefix [streamIDPrefixSize]byte
	if _, err := io.ReadFull(str, prefix[:]); err != nil {
		str.CancelRead(0)
		str.CancelWrite(0)
		return 0, nil, errors.Mark(errors.Wrap(err, "webtransport: read stream id prefix"), transport.ErrStreamRejected)
	}
	_ = str.SetReadDeadline(time.Time{})

	return binary.BigEndian.Uint16(prefix[:]), &stream{str: str, maxPayload: c.cfg.MaxMessageSize}, nil
}

func (c *conn) OpenStream(ctx context.Context, id transport.StreamID) (transport.MessageStream, error) {
	str, err := c.sess.OpenStreamSync(ctx)
	if err != nil {
		return nil, wrapErr(err)
	}
	var prefix [streamIDPrefixSize]byte
	binary.BigEndian.PutUint16(prefix[:], id)
	if _, err := str.Write(prefix[:]); err != nil {
		str.CancelRead(0)
		str.CancelWrite(0)
		return nil, wrapErr(err)
	}
	return &stream{str: str, maxPayload: c.cfg.MaxMessageSize}, nil
}

type stream struct {
	str        *webtransport.Stream
	maxPayload int
}

func (s *stream) ReadMessage() (transport.Message, error) {
	m, err := transport.ReadFrame(s.str, s.maxPayload)
	if err != nil {
		return transport.Message{}, wrapErr(err)
	}
	return m, nil
}

func (s *stream) WriteMessage(m transport.Message) error {
	return wrapErr(transport.WriteFrame(s.str, m))
}

func (s *stream) Close() error {
	// Close only finishes the send side; cancel the receive side as well so the
	// peer does not wait for more data.
	err := s.str.Close()
	// An expired read deadline is the only thing that reliably unblocks a Read
	// parked in webtransport-go's session-gone handling: CancelRead detaches
	// the stream from its session, so the session close would never wake it.
	_ = s.str.SetReadDeadline(time.Now())
	s.str.CancelRead(0)
	return err
}

func wrapErr(err error) error {
	if err == nil {
		return nil
	}
	if nettool.IsExpectedDisconnect(err) {
		return errors.Mark(err, transport.ErrClosed)
	}
	var streamErr *webtransport.StreamError
	if errors.As(err, &streamErr) && streamErr.ErrorCode == 0 {
		return errors.Mark(err, transport.ErrClosed)
	}
	return errors.WithStack(err)
}
