package realtime

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

// tracer records the spans of the message types Router.Trace names.
var tracer = otel.Tracer("github.com/thor0155/go-framework/realtime")

const ServerName = "realtime"

// Server hosts client connections over the configured transport and feeds
// their messages to the router.
type Server struct {
	cfg       *Config
	transport transport.Transport
	hub       *ClusterHub
	router    *Router
	logger    *zap.Logger

	running atomic.Bool
	closing atomic.Bool
	conns   sync.WaitGroup
}

var _ obj.Server = (*Server)(nil)

func NewServer(cfg *Config, t transport.Transport, hub *ClusterHub, registrars HandlerRegistrars, logger *zap.Logger) *Server {
	router := NewRouter()
	for _, r := range registrars {
		r.Register(router)
	}
	return &Server{
		cfg:       cfg,
		transport: t,
		hub:       hub,
		router:    router,
		logger:    logger.Named(ServerName),
	}
}

func (s *Server) Name() string          { return ServerName }
func (s *Server) IsRunning() bool       { return s.running.Load() }
func (s *Server) TransportName() string { return s.transport.Name() }

// CertHash returns the transport certificate hash when the transport has one
// (WebTransport with pinned certificates).
func (s *Server) CertHash() (string, bool) {
	if p, ok := s.transport.(transport.CertHashProvider); ok {
		return p.CertHash(), true
	}
	return "", false
}

func (s *Server) Start() {
	s.running.Store(true)
	defer s.running.Store(false)
	s.logger.Info("server started", zap.String("transport", s.transport.Name()), zap.String("node", s.hub.NodeID()))
	if err := s.transport.Serve(s.handleConn); err != nil {
		s.logger.Error("server stopped", zap.Error(err))
	}
}

// Close closes every local session (so disconnect handlers run while the hub
// is still up), waits for them up to ctx, then stops the transport.
func (s *Server) Close(ctx context.Context) error {
	s.closing.Store(true)
	s.logger.Info("server shutting down")

	for _, ls := range s.hub.localSessions() {
		go ls.closeWith(DisconnectShutdown, CloseMaintenance, "server shutting down")
	}

	done := make(chan struct{})
	go func() {
		s.conns.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Warn("timeout waiting sessions to close")
	}

	return s.transport.Close(ctx)
}

func (s *Server) handleConn(_ context.Context, conn transport.Conn) {
	if s.closing.Load() {
		_ = conn.Close(CloseMaintenance, "server shutting down")
		return
	}
	s.conns.Add(1)
	defer s.conns.Done()

	sess := newSession(uuid.NewString(), s.transport.Name(), conn, s.hub, &s.cfg.Session, s.logger, s)

	attachCtx, cancel := context.WithTimeout(context.Background(), hubOpTimeout)
	err := s.hub.attach(attachCtx, sess)
	cancel()
	if err != nil {
		s.logger.Error("attach session", zap.Error(err))
		sess.CloseWithCode(CloseMaintenance, "unavailable")
		sess.wait()
		return
	}
	s.logger.Debug("session connected", zap.String("session", sess.id), zap.Any("remote", conn.RemoteAddr()))

	defer s.cleanup(sess)

	if !s.handshake(sess) {
		return
	}

	if sess.mconn != nil {
		sess.wg.Add(1)
		go func() {
			defer sess.wg.Done()
			sess.acceptLoop()
		}()
	}
	if sess.dconn != nil {
		sess.wg.Add(1)
		go func() {
			defer sess.wg.Done()
			sess.datagramReadLoop()
		}()
	}

	sess.readLoop(sess.primary())
}

// handshake routes the first primary message to the OnConnected chain.
func (s *Server) handshake(sess *session) bool {
	chain := s.router.connectedChain()
	if len(chain) == 0 {
		return true
	}

	timer := time.AfterFunc(s.cfg.Session.HandshakeTimeout, func() {
		sess.closeWith(DisconnectRejected, CloseIllegal, "handshake timeout")
	})
	primary := sess.primary()
	m, err := primary.ms.ReadMessage()
	if !timer.Stop() {
		return false
	}
	if err != nil {
		if !transport.IsClosed(err) {
			s.logger.Debug("handshake read failed", zap.String("session", sess.id), zap.Error(err))
		}
		sess.markRemote(err)
		return false
	}
	if err := s.run(sess, primary, m, chain); err != nil {
		s.logger.Info("handshake rejected", zap.String("session", sess.id), zap.Error(err))
		sess.discardPrimary() // lets the close notice see the client leave
		sess.closeWith(DisconnectRejected, CloseIllegal, "handshake rejected")
		return false
	}
	return true
}

func (s *Server) cleanup(sess *session) {
	ctx, cancel := context.WithTimeout(context.Background(), hubOpTimeout)
	defer cancel()

	reason := sess.disconnectReason()
	for _, h := range s.router.disconnectedHandlers() {
		if err := h(ctx, s.hub, sess, reason); err != nil {
			s.logger.Error("disconnect handler", zap.String("session", sess.id), zap.Stringer("cause", reason.Cause), zap.Error(err))
		}
	}
	s.hub.detach(ctx, sess)
	sess.closeWith(reason.Cause, CloseNormal, "disconnected")
	sess.wait()
	s.logger.Debug("session cleaned up", zap.String("session", sess.id))
}

// dispatchStream routes a stream message to its handler chain. It returns an
// error only when the session must be terminated.
func (s *Server) dispatchStream(sess *session, st *stream, m transport.Message) error {
	chain, ok := s.router.streamChain(st.id, m.Type)
	if !ok {
		s.logger.Warn("no handler for message type",
			zap.String("session", sess.id), zap.Uint16("stream", st.id), zap.Uint8("type", m.Type))
		return nil
	}
	return s.run(sess, st, m, chain)
}

// dispatchDatagram routes a datagram. Unknown types are dropped quietly: a
// datagram flood must not flood the logs.
func (s *Server) dispatchDatagram(sess *session, m transport.Message) error {
	chain, ok := s.router.datagramChain(m.Type)
	if !ok {
		s.logger.Debug("no datagram handler for message type",
			zap.String("session", sess.id), zap.Uint8("type", m.Type))
		return nil
	}
	return s.run(sess, nil, m, chain)
}

// run executes a chain; st is nil for a datagram. A type Router.Trace names
// runs in a span of its own when the process traces (package tracing).
func (s *Server) run(sess *session, st *stream, m transport.Message, chain []Handler) error {
	base := sess.ctx
	var span trace.Span
	if name, ok := s.router.spanName(m.Type); ok && tracing.Enabled() {
		base, span = tracer.Start(base, name, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(
			attribute.String("realtime.transport", sess.transport),
			attribute.String("realtime.session", sess.id),
			attribute.Int("realtime.message.type", int(m.Type)),
			attribute.Bool("realtime.datagram", st == nil),
		))
		defer span.End()
	}
	ctx := newHandlerContext(base, s.hub, sess, st, m.Type, m.Payload, chain)
	ctx.Next()
	for _, err := range ctx.errors {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, err.Error())
		}
		if IsTerminate(err) {
			return err
		}
		s.logger.Error("handler error", append(tracing.LogFields(base),
			zap.String("session", sess.id), zap.Bool("datagram", st == nil), zap.Uint16("stream", ctx.StreamID()),
			zap.Uint8("type", m.Type), zap.Error(err))...)
	}
	return nil
}
