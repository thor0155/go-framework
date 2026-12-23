package realtime

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"net"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/quic-go/quic-go/http3"
	wt "github.com/quic-go/webtransport-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	localbroker "github.com/thor0155/go-framework/realtime/broker/local"
	localpresence "github.com/thor0155/go-framework/realtime/presence/local"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/realtime/transport/websocket"
	"github.com/thor0155/go-framework/realtime/transport/webtransport"
	"go.uber.org/zap"
)

func freeUDPPort(t *testing.T) int {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func freeTCPPort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startServer(t *testing.T, tr transport.Transport) *ClusterHub {
	t.Helper()
	cfg := testConfig()
	hub := NewClusterHub(cfg, localbroker.New(), localpresence.New(), zap.NewNop())
	require.NoError(t, hub.Init())
	srv := NewServer(cfg, tr, hub, HandlerRegistrars{echoHandlers{}}, nil, zap.NewNop())
	go srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(ctx)
		_ = hub.Close(ctx)
	})
	return hub
}

func TestWebTransportEndToEnd(t *testing.T) {
	port := freeUDPPort(t)
	tr, err := webtransport.New(webtransport.Config{Host: "127.0.0.1", Port: port, UseSelfCert: true}, zap.NewNop())
	require.NoError(t, err)
	hub := startServer(t, tr)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	d := wt.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{http3.NextProtoH3}}}
	var sess *wt.Session
	require.Eventually(t, func() bool { // the listener starts asynchronously
		_, sess, err = d.Dial(ctx, fmt.Sprintf("https://127.0.0.1:%d/webtransport", port), nil)
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	defer sess.CloseWithError(0, "")

	// primary stream: no prefix (compatible with existing clients)
	primary, err := sess.OpenStreamSync(ctx)
	require.NoError(t, err)
	require.NoError(t, transport.WriteFrame(primary, transport.Message{Type: reqHello, Payload: []byte("u1")}))
	m, err := transport.ReadFrame(primary, 0)
	require.NoError(t, err)
	require.Equal(t, respWelcome, m.Type)
	sid := string(m.Payload)

	// extra stream: 2-byte logical id prefix
	s2, err := sess.OpenStreamSync(ctx)
	require.NoError(t, err)
	prefix := make([]byte, 2)
	binary.BigEndian.PutUint16(prefix, 2)
	_, err = s2.Write(prefix)
	require.NoError(t, err)
	require.NoError(t, transport.WriteFrame(s2, transport.Message{Type: reqEcho, Payload: []byte("stream-2")}))
	m, err = transport.ReadFrame(s2, 0)
	require.NoError(t, err)
	assert.Equal(t, respEcho, m.Type)
	assert.Equal(t, "stream-2", string(m.Payload))

	// server-opened stream
	s, ok := hub.LocalSession(sid)
	require.True(t, ok)
	go func() {
		st, err := s.OpenStream(ctx, 7)
		if err == nil {
			_ = st.Send(respNotify, []byte("from-server"))
		}
	}()
	in, err := sess.AcceptStream(ctx)
	require.NoError(t, err)
	_, err = in.Read(prefix)
	require.NoError(t, err)
	assert.Equal(t, uint16(7), binary.BigEndian.Uint16(prefix))
	m, err = transport.ReadFrame(in, 0)
	require.NoError(t, err)
	assert.Equal(t, "from-server", string(m.Payload))

	// datagrams are always available on WebTransport
	assert.True(t, s.Supports(CapDatagram))
}

func TestWebSocketEndToEnd(t *testing.T) {
	port := freeTCPPort(t)
	tr, err := websocket.New(websocket.Config{Host: "127.0.0.1", Port: port, AllowedOrigins: []string{"*"}}, zap.NewNop())
	require.NoError(t, err)
	hub := startServer(t, tr)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var c *ws.Conn
	require.Eventually(t, func() bool {
		c, _, err = ws.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d/ws", port), nil)
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	defer c.CloseNow()

	send := func(typ MessageType, p string) {
		require.NoError(t, c.Write(ctx, ws.MessageBinary, transport.EncodeFrame(transport.Message{Type: typ, Payload: []byte(p)})))
	}
	recv := func() transport.Message {
		_, data, err := c.Read(ctx)
		require.NoError(t, err)
		m, err := transport.DecodeFrame(data, 0)
		require.NoError(t, err)
		return m
	}

	send(reqHello, "u1")
	m := recv()
	require.Equal(t, respWelcome, m.Type)
	sid := string(m.Payload)

	send(reqEcho, "hello-ws")
	m = recv()
	assert.Equal(t, "hello-ws", string(m.Payload))

	s, ok := hub.LocalSession(sid)
	require.True(t, ok)
	assert.False(t, s.Supports(CapMultiStream))
	assert.ErrorIs(t, s.SendOn(2, respNotify, nil), ErrStreamUnsupported)

	// kick reaches the client as a close notice, then a close frame with the
	// mapped code (the server lingers for the client to close first)
	require.NoError(t, hub.Kick(ctx, sid, "bye"))
	code, reason, err := transport.DecodeCloseNotice(recv())
	require.NoError(t, err)
	assert.Equal(t, CloseNormal, code)
	assert.Equal(t, "bye", reason)
	_, _, err = c.Read(ctx)
	assert.Equal(t, ws.StatusNormalClosure, ws.CloseStatus(err))
}

func TestWebTransportDatagram(t *testing.T) {
	port := freeUDPPort(t)
	tr, err := webtransport.New(webtransport.Config{
		Host: "127.0.0.1", Port: port, UseSelfCert: true,
	}, zap.NewNop())
	require.NoError(t, err)
	hub := startServer(t, tr)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	d := wt.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{http3.NextProtoH3}}}
	var sess *wt.Session
	require.Eventually(t, func() bool {
		_, sess, err = d.Dial(ctx, fmt.Sprintf("https://127.0.0.1:%d/webtransport", port), nil)
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	defer sess.CloseWithError(0, "")

	primary, err := sess.OpenStreamSync(ctx)
	require.NoError(t, err)
	require.NoError(t, transport.WriteFrame(primary, transport.Message{Type: reqHello, Payload: []byte("u1")}))
	m, err := transport.ReadFrame(primary, 0)
	require.NoError(t, err)
	sid := string(m.Payload)

	s, ok := hub.LocalSession(sid)
	require.True(t, ok)
	assert.True(t, s.Supports(CapDatagram|CapMultiStream))
	assert.Equal(t, transport.MaxDatagramPayload, s.MaxDatagramPayload())

	recvDatagram := func() (transport.Message, bool) {
		rctx, rcancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer rcancel()
		b, err := sess.ReceiveDatagram(rctx)
		if err != nil {
			return transport.Message{}, false
		}
		m, err := transport.DecodeDatagram(b, 0)
		return m, err == nil
	}

	// client datagram -> OnDatagram handler -> datagram reply (retry: datagrams may be lost)
	require.Eventually(t, func() bool {
		require.NoError(t, sess.SendDatagram(transport.EncodeDatagram(transport.Message{Type: reqInput, Payload: []byte("move")})))
		m, ok := recvDatagram()
		return ok && m.Type == respState && string(m.Payload) == "move"
	}, 5*time.Second, 10*time.Millisecond)

	// server push while the primary stream keeps working on the same connection
	require.Eventually(t, func() bool {
		require.NoError(t, s.SendDatagram(respState, []byte("tick")))
		m, ok := recvDatagram()
		return ok && string(m.Payload) == "tick"
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, transport.WriteFrame(primary, transport.Message{Type: reqEcho, Payload: []byte("reliable")}))
	m, err = transport.ReadFrame(primary, 0)
	require.NoError(t, err)
	assert.Equal(t, "reliable", string(m.Payload))

	assert.ErrorIs(t, s.SendDatagram(respState, make([]byte, transport.MaxDatagramPayload+1)), ErrDatagramTooLarge)
}

// TestWebTransportRejectedCloseCode: a rejected handshake reaches the client
// as a close notice and a session close, both carrying CloseIllegal, which
// tells it not to reconnect.
func TestWebTransportRejectedCloseCode(t *testing.T) {
	port := freeUDPPort(t)
	tr, err := webtransport.New(webtransport.Config{Host: "127.0.0.1", Port: port, UseSelfCert: true}, zap.NewNop())
	require.NoError(t, err)
	startServer(t, tr)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := wt.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{http3.NextProtoH3}}}
	var sess *wt.Session
	require.Eventually(t, func() bool {
		_, sess, err = d.Dial(ctx, fmt.Sprintf("https://127.0.0.1:%d/webtransport", port), nil)
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)

	primary, err := sess.OpenStreamSync(ctx)
	require.NoError(t, err)
	require.NoError(t, transport.WriteFrame(primary, transport.Message{Type: reqEcho, Payload: []byte("not hello")}))

	// the close notice arrives in-band first (browsers may lose the code below)
	m, err := transport.ReadFrame(primary, 0)
	require.NoError(t, err)
	code, reason, err := transport.DecodeCloseNotice(m)
	require.NoError(t, err)
	assert.Equal(t, CloseIllegal, code)
	assert.Equal(t, "handshake rejected", reason)

	// the session error is reported by the session's operations once closed
	_, cause := sess.AcceptStream(ctx)
	t.Logf("close cause: %T %v", cause, cause)
	var se *wt.SessionError
	require.ErrorAs(t, cause, &se)
	assert.Equal(t, wt.SessionErrorCode(CloseIllegal), se.ErrorCode)
	assert.True(t, se.Remote)
}
