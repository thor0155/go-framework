package realtime

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/mq"
	localbroker "github.com/thor0155/go-framework/realtime/broker/local"
	localpresence "github.com/thor0155/go-framework/realtime/presence/local"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/tracing"
	"go.uber.org/zap"
)

// ───────────────────────── in-memory transport ─────────────────────────

type pipeStream struct {
	in     chan transport.Message
	out    chan transport.Message
	closed chan struct{}
	once   *sync.Once
}

func newPipe() (server, client *pipeStream) {
	a, b := make(chan transport.Message, 64), make(chan transport.Message, 64)
	closed := make(chan struct{})
	once := &sync.Once{}
	return &pipeStream{in: a, out: b, closed: closed, once: once},
		&pipeStream{in: b, out: a, closed: closed, once: once}
}

func (p *pipeStream) ReadMessage() (transport.Message, error) {
	select {
	case m := <-p.in:
		return m, nil
	case <-p.closed:
		return transport.Message{}, errors.Mark(errors.New("pipe closed"), transport.ErrClosed)
	}
}

func (p *pipeStream) WriteMessage(m transport.Message) error {
	select {
	case <-p.closed:
		return errors.Mark(errors.New("pipe closed"), transport.ErrClosed)
	default:
	}
	select {
	case p.out <- m:
		return nil
	case <-p.closed:
		return errors.Mark(errors.New("pipe closed"), transport.ErrClosed)
	}
}

func (p *pipeStream) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

// recv waits for the next message written by the server.
func (p *pipeStream) recv(t *testing.T) transport.Message {
	t.Helper()
	select {
	case m := <-p.in:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting message")
		return transport.Message{}
	}
}

func (p *pipeStream) send(typ MessageType, payload string) {
	p.out <- transport.Message{Type: typ, Payload: []byte(payload)}
}

type incoming struct {
	id StreamID
	ms transport.MessageStream
}

type fakeConn struct {
	primary  *pipeStream
	accept   chan incoming
	opened   chan incoming // server-opened streams, client side
	closed   chan struct{}
	once     sync.Once
	code     CloseCode
	multi    bool
	closedMu sync.Mutex
}

func (c *fakeConn) Primary() transport.MessageStream { return c.primary }
func (c *fakeConn) RemoteAddr() net.Addr             { return &net.IPAddr{} }
func (c *fakeConn) Close(code transport.CloseCode, _ string) error {
	c.once.Do(func() {
		c.closedMu.Lock()
		c.code = code
		c.closedMu.Unlock()
		_ = c.primary.Close()
		close(c.closed)
	})
	return nil
}

func (c *fakeConn) closeCode() CloseCode {
	c.closedMu.Lock()
	defer c.closedMu.Unlock()
	return c.code
}

func (c *fakeConn) AcceptStream(ctx context.Context) (StreamID, transport.MessageStream, error) {
	select {
	case in := <-c.accept:
		return in.id, in.ms, nil
	case <-c.closed:
		return 0, nil, errors.Mark(errors.New("conn closed"), transport.ErrClosed)
	case <-ctx.Done():
		return 0, nil, errors.Mark(ctx.Err(), transport.ErrClosed)
	}
}

func (c *fakeConn) OpenStream(_ context.Context, id StreamID) (transport.MessageStream, error) {
	srv, cli := newPipe()
	c.opened <- incoming{id: id, ms: cli}
	return srv, nil
}

// singleConn hides the multi-stream methods (like a WebSocket connection).
type singleConn struct{ c *fakeConn }

func (c singleConn) Primary() transport.MessageStream { return c.c.primary }
func (c singleConn) Close(code transport.CloseCode, r string) error {
	return c.c.Close(code, r)
}
func (c singleConn) RemoteAddr() net.Addr { return c.c.RemoteAddr() }

// dgConn adds datagrams to a multi-stream fake connection (like WebTransport).
type dgConn struct {
	*fakeConn
	toServer chan transport.Message
	toClient chan transport.Message
}

const testMaxDatagram = 16

func (c *dgConn) MaxDatagramPayload() int { return testMaxDatagram }

func (c *dgConn) SendDatagram(m transport.Message) error {
	select {
	case c.toClient <- m:
	default: // unreliable: drop when the client is not reading
	}
	return nil
}

func (c *dgConn) ReceiveDatagram(ctx context.Context) (transport.Message, error) {
	select {
	case m := <-c.toServer:
		return m, nil
	case <-c.closed:
		return transport.Message{}, errors.Mark(errors.New("conn closed"), transport.ErrClosed)
	case <-ctx.Done():
		return transport.Message{}, errors.Mark(ctx.Err(), transport.ErrClosed)
	}
}

type clientSide struct {
	conn    *fakeConn
	primary *pipeStream
	dg      *dgConn // nil without datagrams
}

func (c *clientSide) sendDatagram(typ MessageType, payload string) {
	c.dg.toServer <- transport.Message{Type: typ, Payload: []byte(payload)}
}

func (c *clientSide) recvDatagram(t *testing.T) transport.Message {
	t.Helper()
	select {
	case m := <-c.dg.toClient:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting datagram")
		return transport.Message{}
	}
}

// openStream opens a client stream with a logical id.
func (c *clientSide) openStream(id StreamID) *pipeStream {
	srv, cli := newPipe()
	c.conn.accept <- incoming{id: id, ms: srv}
	return cli
}

type fakeTransport struct {
	handler transport.ConnHandler
	ready   chan struct{}
	stop    chan struct{}
	once    sync.Once
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{ready: make(chan struct{}), stop: make(chan struct{})}
}

func (f *fakeTransport) Name() string { return "fake" }
func (f *fakeTransport) Serve(h transport.ConnHandler) error {
	f.handler = h
	close(f.ready)
	<-f.stop
	return nil
}
func (f *fakeTransport) Close(context.Context) error {
	f.once.Do(func() { close(f.stop) })
	return nil
}

func (f *fakeTransport) dial(multi bool) *clientSide {
	return f.dialWith(multi, false)
}

func (f *fakeTransport) dialWith(multi, datagram bool) *clientSide {
	<-f.ready
	srv, cli := newPipe()
	c := &fakeConn{
		primary: srv,
		accept:  make(chan incoming, 4),
		opened:  make(chan incoming, 4),
		closed:  make(chan struct{}),
		multi:   multi,
	}
	cs := &clientSide{conn: c, primary: cli}
	var conn transport.Conn = c
	switch {
	case datagram:
		cs.dg = &dgConn{fakeConn: c, toServer: make(chan transport.Message, 16), toClient: make(chan transport.Message, 16)}
		conn = cs.dg
	case !multi:
		conn = singleConn{c}
	}
	go f.handler(context.Background(), conn)
	return cs
}

// ───────────────────────── fixtures ─────────────────────────

const (
	reqHello MessageType = iota + 1
	reqEcho
	reqJoin
	respWelcome
	respEcho
	respGroup
	respNotify
	reqInput
	respState
	reqTerminate
)

// stream ids with dedicated routes in echoHandlers
const (
	streamOverride StreamID = 3 // reqEcho answered with respNotify
	streamGuarded  StreamID = 4 // middleware rejects everything
)

type echoHandlers struct{}

func (echoHandlers) Register(r *Router) {
	r.OnConnected(func(ctx Context) error {
		if ctx.Type() != reqHello {
			return Terminate(errors.New("hello required"))
		}
		if err := ctx.Session().BindIdentity(ctx, string(ctx.Payload())); err != nil {
			return Terminate(err)
		}
		return ctx.Reply(respWelcome, []byte(ctx.Session().ID()))
	})
	r.OnStream(reqEcho, func(ctx Context) error {
		return ctx.Reply(respEcho, ctx.Payload())
	})
	r.OnStream(reqJoin, func(ctx Context) error {
		return ctx.Hub().JoinGroup(ctx, string(ctx.Payload()), ctx.Session())
	})

	r.Stream(streamOverride).OnStream(reqEcho, func(ctx Context) error {
		return ctx.Reply(respNotify, ctx.Payload())
	})
	guarded := r.Stream(streamGuarded)
	guarded.Use(func(ctx Context) error {
		ctx.Abort()
		return ctx.Reply(respNotify, []byte("denied"))
	})

	r.OnDatagram(reqInput, func(ctx Context) error {
		if !ctx.IsDatagram() {
			return errors.New("expected datagram")
		}
		return ctx.Reply(respState, ctx.Payload())
	})
	r.OnDatagram(reqTerminate, func(ctx Context) error {
		return Terminate(errors.New("bye"))
	})
}

type node struct {
	hub    *ClusterHub
	server *Server
	tr     *fakeTransport
}

func testConfig() *Config {
	cfg := &Config{}
	cfg.ApplyDefaults()
	cfg.Session.CloseTimeout = 200 * time.Millisecond
	cfg.Session.HandshakeTimeout = 300 * time.Millisecond
	return cfg
}

// newCluster creates nodes sharing one broker and presence, simulating a cluster.
func newCluster(t *testing.T, n int, extra ...HandlerRegistrar) []*node {
	t.Helper()
	return newTracedCluster(t, n, nil, extra...)
}

// newTracedCluster is newCluster with its servers tracing through tracer.
func newTracedCluster(t *testing.T, n int, tracer tracing.Tracers, extra ...HandlerRegistrar) []*node {
	t.Helper()
	b := localbroker.New()
	p := localpresence.New()
	nodes := make([]*node, n)
	for i := range nodes {
		cfg := testConfig()
		cfg.NodeID = "node"
		hub := NewClusterHub(cfg, b, p, zap.NewNop())
		require.NoError(t, hub.Init())
		tr := newFakeTransport()
		srv := NewServer(cfg, tr, hub, append(HandlerRegistrars{echoHandlers{}}, extra...), tracer, zap.NewNop())
		go srv.Start()
		nodes[i] = &node{hub: hub, server: srv, tr: tr}
	}
	t.Cleanup(func() {
		for _, nd := range nodes {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = nd.server.Close(ctx)
			cancel()
		}
	})
	return nodes
}

func login(t *testing.T, nd *node, identity string, multi bool) (*clientSide, string) {
	t.Helper()
	return loginConn(t, nd.tr.dial(multi), identity)
}

func loginConn(t *testing.T, c *clientSide, identity string) (*clientSide, string) {
	t.Helper()
	c.primary.send(reqHello, identity)
	m := c.primary.recv(t)
	require.Equal(t, respWelcome, m.Type)
	return c, string(m.Payload)
}

// ───────────────────────── tests ─────────────────────────

func TestHandshakeAndRequest(t *testing.T) {
	nodes := newCluster(t, 1)
	c, sid := login(t, nodes[0], "u1", true)

	c.primary.send(reqEcho, "hi")
	m := c.primary.recv(t)
	assert.Equal(t, respEcho, m.Type)
	assert.Equal(t, "hi", string(m.Payload))

	s, ok := nodes[0].hub.LocalSession(sid)
	require.True(t, ok)
	assert.Equal(t, "u1", s.Identity())
	assert.True(t, s.Supports(CapMultiStream))

	online, err := nodes[0].hub.IsOnline(context.Background(), "u1")
	require.NoError(t, err)
	assert.True(t, online)
}

func TestHandshakeRejected(t *testing.T) {
	nodes := newCluster(t, 1)
	c := nodes[0].tr.dial(true)
	c.primary.send(reqEcho, "not hello")

	select {
	case <-c.conn.closed:
		assert.Equal(t, CloseIllegal, c.conn.closeCode())
	case <-time.After(2 * time.Second):
		t.Fatal("session not closed")
	}
}

func TestHandshakeTimeout(t *testing.T) {
	nodes := newCluster(t, 1)
	c := nodes[0].tr.dial(true)
	select {
	case <-c.conn.closed:
		assert.Equal(t, CloseIllegal, c.conn.closeCode())
	case <-time.After(2 * time.Second):
		t.Fatal("session not closed")
	}
}

func TestPublishAcrossNodes(t *testing.T) {
	nodes := newCluster(t, 2)
	ca, sidA := login(t, nodes[0], "alice", true)
	cb, _ := login(t, nodes[1], "bob", false)

	ca.primary.send(reqJoin, "lobby")
	cb.primary.send(reqJoin, "lobby")
	require.Eventually(t, func() bool {
		n, _ := nodes[0].hub.GroupCount(context.Background(), "lobby")
		return n == 2
	}, 2*time.Second, 10*time.Millisecond)

	// published on node 1, received by members on both nodes, sender excluded
	require.NoError(t, nodes[1].hub.PublishGroup(context.Background(), "lobby", respGroup, []byte("hello"), WithExclude(sidA)))
	m := cb.primary.recv(t)
	assert.Equal(t, respGroup, m.Type)
	assert.Equal(t, "hello", string(m.Payload))
	select {
	case m := <-ca.primary.in:
		t.Fatalf("excluded session received %v", m)
	case <-time.After(100 * time.Millisecond):
	}

	// from a node that hosts nobody of the target user
	require.NoError(t, nodes[1].hub.SendToUser(context.Background(), "alice", respNotify, []byte("ping")))
	m = ca.primary.recv(t)
	assert.Equal(t, respNotify, m.Type)
}

func TestLeaveOnDisconnect(t *testing.T) {
	nodes := newCluster(t, 2)
	ca, _ := login(t, nodes[0], "alice", true)
	ca.primary.send(reqJoin, "lobby")
	require.Eventually(t, func() bool {
		n, _ := nodes[1].hub.GroupCount(context.Background(), "lobby")
		return n == 1
	}, 2*time.Second, 10*time.Millisecond)

	_ = ca.conn.Close(CloseNormal, "bye")
	require.Eventually(t, func() bool {
		n, _ := nodes[1].hub.GroupCount(context.Background(), "lobby")
		online, _ := nodes[1].hub.IsOnline(context.Background(), "alice")
		return n == 0 && !online
	}, 2*time.Second, 10*time.Millisecond)
}

func TestKickAcrossNodes(t *testing.T) {
	nodes := newCluster(t, 2)
	ca, sid := login(t, nodes[0], "alice", true)

	require.NoError(t, nodes[1].hub.Kick(context.Background(), sid, "admin"))
	select {
	case <-ca.conn.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("not kicked")
	}
}

// disconnectRecorder records the reason of every ended session, through two
// handlers registered in one call.
type disconnectRecorder struct {
	reasons chan DisconnectReason
	calls   chan int
}

func newDisconnectRecorder() *disconnectRecorder {
	return &disconnectRecorder{reasons: make(chan DisconnectReason, 8), calls: make(chan int, 16)}
}

func (d *disconnectRecorder) Register(r *Router) {
	r.OnDisconnected(
		func(context.Context, Hub, Session, DisconnectReason) error {
			d.calls <- 1
			return errors.New("first handler fails") // the next one still runs
		},
		func(_ context.Context, _ Hub, _ Session, reason DisconnectReason) error {
			d.calls <- 2
			d.reasons <- reason
			return nil
		},
	)
}

func (d *disconnectRecorder) next(t *testing.T) DisconnectReason {
	t.Helper()
	select {
	case r := <-d.reasons:
		assert.Equal(t, 1, <-d.calls, "handlers run in registration order")
		assert.Equal(t, 2, <-d.calls)
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect handlers not called")
		return DisconnectReason{}
	}
}

func TestDisconnectReason(t *testing.T) {
	t.Run("remote", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 1, rec)
		c, _ := login(t, nodes[0], "u1", true)
		_ = c.conn.Close(CloseNormal, "client leaves")
		r := rec.next(t)
		assert.Equal(t, DisconnectRemote, r.Cause)
		assert.NoError(t, r.Err, "an orderly close carries no error")
	})
	t.Run("kicked", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 2, rec)
		_, sid := login(t, nodes[0], "u1", true)
		require.NoError(t, nodes[1].hub.Kick(context.Background(), sid, "admin"))
		r := rec.next(t)
		assert.Equal(t, DisconnectKicked, r.Cause)
		assert.Equal(t, "admin", r.Message)
		assert.Equal(t, CloseNormal, r.Code)
	})
	t.Run("closed", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 1, rec)
		_, sid := login(t, nodes[0], "u1", true)
		s, ok := nodes[0].hub.LocalSession(sid)
		require.True(t, ok)
		s.CloseWithCode(CloseMaintenance, "bye")
		r := rec.next(t)
		assert.Equal(t, DisconnectClosed, r.Cause)
		assert.Equal(t, CloseMaintenance, r.Code)
		assert.Equal(t, "bye", r.Message)
	})
	t.Run("terminated", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 1, rec)
		c, _ := loginConn(t, nodes[0].tr.dialWith(true, true), "u1")
		c.sendDatagram(reqTerminate, "")
		r := rec.next(t)
		assert.Equal(t, DisconnectTerminated, r.Cause)
		assert.Equal(t, CloseIllegal, r.Code)
	})
	t.Run("rejected", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 1, rec)
		c := nodes[0].tr.dial(true)
		c.primary.send(reqEcho, "not hello")
		r := rec.next(t)
		assert.Equal(t, DisconnectRejected, r.Cause)
		assert.Equal(t, "handshake rejected", r.Message)

		nodes[0].tr.dial(true) // never says hello
		r = rec.next(t)
		assert.Equal(t, DisconnectRejected, r.Cause)
		assert.Equal(t, "handshake timeout", r.Message)
	})
	t.Run("shutdown", func(t *testing.T) {
		rec := newDisconnectRecorder()
		nodes := newCluster(t, 1, rec)
		login(t, nodes[0], "u1", true)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, nodes[0].server.Close(ctx))
		r := rec.next(t)
		assert.Equal(t, DisconnectShutdown, r.Cause)
		assert.Equal(t, CloseMaintenance, r.Code)
	})
	assert.Equal(t, "kicked", DisconnectKicked.String())
}

func TestMultiStream(t *testing.T) {
	nodes := newCluster(t, 1)
	c, sid := login(t, nodes[0], "u1", true)

	// client-opened stream: request and reply stay on stream 2
	s2 := c.openStream(2)
	s2.send(reqEcho, "on-2")
	m := s2.recv(t)
	assert.Equal(t, respEcho, m.Type)
	assert.Equal(t, "on-2", string(m.Payload))

	s, _ := nodes[0].hub.LocalSession(sid)
	require.Eventually(t, func() bool { _, err := s.Stream(2); return err == nil }, time.Second, 10*time.Millisecond)

	// hub delivery to stream 2
	require.NoError(t, nodes[0].hub.SendToSession(context.Background(), sid, respNotify, []byte("x"), WithStream(2, FallbackDrop)))
	assert.Equal(t, respNotify, s2.recv(t).Type)

	// server-opened stream
	st, err := s.OpenStream(context.Background(), 5)
	require.NoError(t, err)
	opened := <-c.conn.opened
	assert.Equal(t, StreamID(5), opened.id)
	require.NoError(t, st.Send(respNotify, []byte("srv")))
	assert.Equal(t, "srv", string(opened.ms.(*pipeStream).recv(t).Payload))

	_, err = s.OpenStream(context.Background(), 5)
	assert.ErrorIs(t, err, ErrStreamExists)
}

func TestSingleStreamFallback(t *testing.T) {
	nodes := newCluster(t, 1)
	c, sid := login(t, nodes[0], "u1", false)
	s, _ := nodes[0].hub.LocalSession(sid)

	assert.False(t, s.Supports(CapMultiStream))
	assert.ErrorIs(t, s.SendOn(2, respNotify, nil), ErrStreamUnsupported)
	_, err := s.OpenStream(context.Background(), 2)
	assert.ErrorIs(t, err, ErrStreamUnsupported)

	// FallbackPrimary: delivered on stream 0
	require.NoError(t, nodes[0].hub.SendToSession(context.Background(), sid, respNotify, []byte("fb"), WithStream(2, FallbackPrimary)))
	m := c.primary.recv(t)
	assert.Equal(t, "fb", string(m.Payload))

	// FallbackDrop: nothing delivered
	require.NoError(t, nodes[0].hub.SendToSession(context.Background(), sid, respNotify, []byte("drop"), WithStream(2, FallbackDrop)))
	select {
	case m := <-c.primary.in:
		t.Fatalf("dropped message delivered: %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestServerCloseClosesSessions(t *testing.T) {
	nodes := newCluster(t, 1)
	c, _ := login(t, nodes[0], "u1", true)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, nodes[0].server.Close(ctx))
	select {
	case <-c.conn.closed:
		assert.Equal(t, CloseMaintenance, c.conn.closeCode())
	default:
		t.Fatal("session still open after server close")
	}
	assert.Empty(t, nodes[0].hub.LocalSessions(nil))
}

func TestStreamRoutes(t *testing.T) {
	nodes := newCluster(t, 1)
	c, _ := login(t, nodes[0], "u1", true)

	// no stream route: the global route answers
	s2 := c.openStream(2)
	s2.send(reqEcho, "global")
	assert.Equal(t, respEcho, s2.recv(t).Type)

	// a stream route overrides the global route of the same type
	s3 := c.openStream(streamOverride)
	s3.send(reqEcho, "override")
	m := s3.recv(t)
	assert.Equal(t, respNotify, m.Type)
	assert.Equal(t, "override", string(m.Payload))

	// stream middleware also guards global routes
	s4 := c.openStream(streamGuarded)
	s4.send(reqEcho, "x")
	m = s4.recv(t)
	assert.Equal(t, respNotify, m.Type)
	assert.Equal(t, "denied", string(m.Payload))
	select {
	case m := <-s4.in:
		t.Fatalf("aborted chain still replied: %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRouterResolution(t *testing.T) {
	r := NewRouter()
	global := func(Context) error { return nil }
	scoped := func(Context) error { return nil }
	mw := func(Context) error { return nil }
	r.OnStream(1, global)
	r.Stream(7).OnStream(1, scoped)
	r.Stream(8).Use(mw)

	h, ok := r.streamChain(0, 1)
	require.True(t, ok)
	assert.Len(t, h, 1)
	h, ok = r.streamChain(7, 1)
	require.True(t, ok)
	assert.Len(t, h, 1)
	h, ok = r.streamChain(8, 1)
	require.True(t, ok)
	assert.Len(t, h, 2, "middleware + global")
	_, ok = r.streamChain(8, 2)
	assert.False(t, ok, "middleware alone is not a route")
	assert.Same(t, r.Stream(7), r.Stream(7))

	_, ok = r.datagramChain(1)
	assert.False(t, ok, "stream routes do not route datagrams")
}

func TestDatagram(t *testing.T) {
	nodes := newCluster(t, 1)
	c, sid := loginConn(t, nodes[0].tr.dialWith(true, true), "u1")
	s, ok := nodes[0].hub.LocalSession(sid)
	require.True(t, ok)
	assert.True(t, s.Supports(CapDatagram))
	assert.True(t, s.Supports(CapMultiStream|CapDatagram))
	assert.Equal(t, testMaxDatagram, s.MaxDatagramPayload())

	// datagram request, datagram reply
	c.sendDatagram(reqInput, "move")
	m := c.recvDatagram(t)
	assert.Equal(t, respState, m.Type)
	assert.Equal(t, "move", string(m.Payload))

	// streams keep working on the same connection
	c.primary.send(reqEcho, "reliable")
	assert.Equal(t, respEcho, c.primary.recv(t).Type)

	// server push and limits
	require.NoError(t, s.SendDatagram(respState, []byte("tick")))
	assert.Equal(t, "tick", string(c.recvDatagram(t).Payload))
	assert.ErrorIs(t, s.SendDatagram(respState, make([]byte, testMaxDatagram+1)), ErrDatagramTooLarge)

	// a stream message type is not routed as a datagram
	c.sendDatagram(reqEcho, "nope")
	select {
	case m := <-c.dg.toClient:
		t.Fatalf("unexpected datagram %v", m)
	case <-time.After(100 * time.Millisecond):
	}

	// Terminate from a datagram handler closes the session
	c.sendDatagram(reqTerminate, "")
	select {
	case <-c.conn.closed:
		assert.Equal(t, CloseIllegal, c.conn.closeCode())
	case <-time.After(2 * time.Second):
		t.Fatal("not terminated")
	}
	require.Eventually(t, func() bool {
		return errors.Is(s.SendDatagram(respState, nil), ErrSessionClosed)
	}, time.Second, 10*time.Millisecond)
}

func TestDatagramUnsupported(t *testing.T) {
	nodes := newCluster(t, 1)
	_, sidMulti := login(t, nodes[0], "u1", true)
	_, sidSingle := login(t, nodes[0], "u2", false)
	for _, sid := range []string{sidMulti, sidSingle} {
		s, _ := nodes[0].hub.LocalSession(sid)
		assert.False(t, s.Supports(CapDatagram))
		assert.Equal(t, 0, s.MaxDatagramPayload())
		assert.ErrorIs(t, s.SendDatagram(respState, nil), ErrDatagramUnsupported)
	}
}

func TestConfigDecode(t *testing.T) {
	helper, err := config.NewConfigHelper("testdata", "server")
	require.NoError(t, err)
	cfg, err := ProvideConfig(helper)
	require.NoError(t, err)

	assert.Equal(t, "webtransport", cfg.Transport)
	assert.Equal(t, 8443, cfg.WebTransport.Port)
	assert.Equal(t, 1<<20, cfg.WebTransport.MaxMessageSize)
	assert.Equal(t, 10*time.Second, cfg.WebTransport.AcceptTimeout)
	assert.Equal(t, 8081, cfg.WebSocket.Port)
	assert.Equal(t, []string{"*"}, cfg.WebSocket.AllowedOrigins)
	assert.Equal(t, 8, cfg.Session.MaxStreams)
	assert.Equal(t, 64, cfg.Session.DatagramQueueSize)
	assert.Equal(t, DriverNats, cfg.Broker.Driver)
	assert.Equal(t, DriverRedis, cfg.Presence.Driver)
	assert.Equal(t, 30*time.Second, cfg.Presence.TTL)

	natsCfg, err := mq.NewNatsConfig(helper)
	require.NoError(t, err)
	assert.True(t, natsCfg.Active)
	assert.Equal(t, []string{"nats://nats:4222"}, natsCfg.URLs)
	assert.Equal(t, -1, natsCfg.MaxReconnects)
	assert.Equal(t, 2*time.Second, natsCfg.ReconnectWait)
}

func TestConfigDefaults(t *testing.T) {
	cfg := &Config{}
	cfg.ApplyDefaults()
	assert.Equal(t, "webtransport", cfg.Transport)
	assert.Equal(t, DriverLocal, cfg.Broker.Driver)
	assert.Equal(t, DriverLocal, cfg.Presence.Driver)

	// nested configs fill their own defaults, override blocks included
	assert.Equal(t, 8443, cfg.WebTransport.Port)
	assert.Equal(t, 8081, cfg.WebSocket.Port)
	assert.Equal(t, 128, cfg.Session.SendQueueSize)
	assert.Equal(t, db.RedisModeSingle, cfg.Broker.Redis.Mode)
	assert.Equal(t, db.RedisModeSingle, cfg.Presence.Redis.Mode)
	assert.Equal(t, 5*time.Second, cfg.Broker.Nats.DrainTimeout)
	assert.Equal(t, 0, cfg.Broker.Nats.MaxReconnects, "0 is a real value, not defaulted")

	// idempotent, and explicit values win
	cfg.Presence.Redis.Mode = db.RedisModeCluster
	cfg.ApplyDefaults()
	assert.Equal(t, db.RedisModeCluster, cfg.Presence.Redis.Mode)
}

// TestCloseNotice: before closing the connection the server tells the client
// in-band why (code + reason); a client closing on the notice ends the linger.
func TestCloseNotice(t *testing.T) {
	recvNotice := func(t *testing.T, c *clientSide) (CloseCode, string) {
		t.Helper()
		m := c.primary.recv(t)
		code, reason, err := transport.DecodeCloseNotice(m)
		require.NoError(t, err)
		return code, reason
	}

	t.Run("kick", func(t *testing.T) {
		nodes := newCluster(t, 1)
		c, sid := login(t, nodes[0], "u1", true)
		require.NoError(t, nodes[0].hub.Kick(context.Background(), sid, "bye"))

		code, reason := recvNotice(t, c)
		assert.Equal(t, CloseNormal, code)
		assert.Equal(t, "bye", reason)

		// the client closes on the notice: the server stops lingering at once
		start := time.Now()
		_ = c.primary.Close()
		select {
		case <-c.conn.closed:
			assert.Less(t, time.Since(start), testConfig().Session.CloseTimeout)
			assert.Equal(t, CloseNormal, c.conn.closeCode())
		case <-time.After(2 * time.Second):
			t.Fatal("session not closed")
		}
	})

	t.Run("rejected", func(t *testing.T) {
		nodes := newCluster(t, 1)
		c := nodes[0].tr.dial(true)
		c.primary.send(reqEcho, "not hello")

		code, reason := recvNotice(t, c)
		assert.Equal(t, CloseIllegal, code)
		assert.Equal(t, "handshake rejected", reason)
		_ = c.primary.Close()
		select {
		case <-c.conn.closed:
		case <-time.After(2 * time.Second):
			t.Fatal("session not closed")
		}
	})

	t.Run("shutdown", func(t *testing.T) {
		nodes := newCluster(t, 1)
		c, _ := login(t, nodes[0], "u1", true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = nodes[0].server.Close(ctx)
		}()
		code, _ := recvNotice(t, c)
		assert.Equal(t, CloseMaintenance, code)
	})

	t.Run("client control frames are ignored", func(t *testing.T) {
		nodes := newCluster(t, 1)
		c, _ := login(t, nodes[0], "u1", true)
		c.primary.out <- transport.CloseNotice(CloseNormal, "spoofed")
		c.primary.send(reqEcho, "still here")
		m := c.primary.recv(t)
		assert.Equal(t, respEcho, m.Type)
	})
}
