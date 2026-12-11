package realtime

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/realtime/transport"
	"go.uber.org/zap"
)

// Session is one client connection. Business data is attached with Set/Get;
// the framework itself only knows the identity used for presence and
// SendToUser.
type Session interface {
	ID() string
	ConnectedAt() time.Time
	// Transport is the transport name, e.g. "webtransport".
	Transport() string
	Supports(c Capability) bool
	// Context is cancelled when the session closes.
	Context() context.Context

	Identity() string
	// BindIdentity associates the session with an identity (e.g. user id),
	// registering it in presence. Bind before joining groups.
	BindIdentity(ctx context.Context, identity string) error
	Set(key string, v any)
	Get(key string) (any, bool)

	// Groups lists the groups joined through the hub.
	Groups() []string
	InGroup(group string) bool

	// Send queues a message on the primary stream.
	Send(t MessageType, payload []byte) error
	// SendSync writes a message on the primary stream immediately.
	SendSync(t MessageType, payload []byte) error
	// SendOn queues a message on a logical stream. It returns
	// ErrStreamUnsupported when id != PrimaryStream and the transport has a
	// single stream, or ErrStreamNotFound when the stream is not open.
	SendOn(id StreamID, t MessageType, payload []byte) error
	// Stream returns an open stream.
	Stream(id StreamID) (Stream, error)
	// OpenStream opens a stream towards the client.
	OpenStream(ctx context.Context, id StreamID) (Stream, error)

	// SendDatagram queues an unreliable, unordered datagram on the same
	// connection as the streams. It returns ErrDatagramUnsupported when the
	// session lacks CapDatagram, ErrDatagramTooLarge above the payload limit
	// and ErrSendQueueFull when the datagram queue is full (the datagram is
	// dropped). A nil error never means delivered.
	SendDatagram(t MessageType, payload []byte) error
	// MaxDatagramPayload is the payload limit of SendDatagram (0 without CapDatagram).
	MaxDatagramPayload() int

	Close(reason string)
	CloseWithCode(code CloseCode, reason string)
	Done() <-chan struct{}
}

// dispatcher routes incoming messages; implemented by Server.
type dispatcher interface {
	// dispatchStream and dispatchDatagram return an error only when the
	// session must be terminated.
	dispatchStream(s *session, st *stream, m transport.Message) error
	dispatchDatagram(s *session, m transport.Message) error
}

type session struct {
	id          string
	transport   string
	caps        Capability
	connectedAt time.Time
	conn        transport.Conn
	mconn       transport.MultiStreamConn // nil when unsupported
	dconn       transport.DatagramConn    // nil when unsupported
	hub         *ClusterHub
	cfg         *SessionConfig
	logger      *zap.Logger
	dispatch    dispatcher

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.RWMutex
	closed   bool
	reason   DisconnectReason // first cause; set under mu
	identity string
	values   map[string]any
	groups   map[string]time.Time
	streams  map[StreamID]*stream
	dgQueue  chan transport.Message // nil without CapDatagram; closed on close

	closeOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup // stream goroutines

	peerGone     chan struct{} // closed once a primary read fails (peer closed or connection lost)
	peerGoneOnce sync.Once
}

var _ Session = (*session)(nil)

func newSession(id, transportName string, conn transport.Conn, hub *ClusterHub, cfg *SessionConfig, logger *zap.Logger, dispatch dispatcher) *session {
	s := &session{
		id:          id,
		transport:   transportName,
		connectedAt: time.Now(),
		conn:        conn,
		hub:         hub,
		cfg:         cfg,
		logger:      logger,
		dispatch:    dispatch,
		values:      make(map[string]any),
		groups:      make(map[string]time.Time),
		streams:     make(map[StreamID]*stream),
		done:        make(chan struct{}),
		peerGone:    make(chan struct{}),
	}
	if mc, ok := conn.(transport.MultiStreamConn); ok {
		s.mconn = mc
		s.caps |= CapMultiStream
	}
	if dc, ok := conn.(transport.DatagramConn); ok {
		s.dconn = dc
		s.caps |= CapDatagram
		s.dgQueue = make(chan transport.Message, cfg.DatagramQueueSize)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.datagramWriteLoop()
		}()
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())

	primary := newStream(PrimaryStream, conn.Primary(), s, cfg.SendQueueSize)
	s.streams[PrimaryStream] = primary
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		primary.writeLoop()
	}()
	return s
}

func (s *session) ID() string                 { return s.id }
func (s *session) ConnectedAt() time.Time     { return s.connectedAt }
func (s *session) Transport() string          { return s.transport }
func (s *session) Supports(c Capability) bool { return s.caps&c == c }
func (s *session) Context() context.Context   { return s.ctx }
func (s *session) Done() <-chan struct{}      { return s.done }

func (s *session) Identity() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.identity
}

func (s *session) BindIdentity(ctx context.Context, identity string) error {
	return s.hub.bindIdentity(ctx, s, identity)
}

func (s *session) Set(key string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = v
}

func (s *session) Get(key string) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.values[key]
	return v, ok
}

func (s *session) Groups() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Collect(maps.Keys(s.groups))
}

func (s *session) InGroup(group string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.groups[group]
	return ok
}

func (s *session) groupJoinedAt(group string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.groups[group]
}

// addGroup reports whether the group was newly added.
func (s *session) addGroup(group string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[group]; ok {
		return false
	}
	s.groups[group] = time.Now()
	return true
}

// removeGroup reports whether the group was joined.
func (s *session) removeGroup(group string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[group]; !ok {
		return false
	}
	delete(s.groups, group)
	return true
}

func (s *session) setIdentity(id string) (old string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, s.identity = s.identity, id
	return old
}

func (s *session) primary() *stream {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.streams[PrimaryStream]
}

func (s *session) Send(t MessageType, payload []byte) error {
	return s.SendOn(PrimaryStream, t, payload)
}

func (s *session) SendSync(t MessageType, payload []byte) error {
	st := s.primary()
	if st == nil {
		return ErrSessionClosed
	}
	return st.SendSync(t, payload)
}

func (s *session) SendOn(id StreamID, t MessageType, payload []byte) error {
	st, err := s.lookupStream(id)
	if err != nil {
		return err
	}
	return st.Send(t, payload)
}

func (s *session) Stream(id StreamID) (Stream, error) {
	st, err := s.lookupStream(id)
	if err != nil {
		return nil, err
	}
	return st, nil
}

func (s *session) lookupStream(id StreamID) (*stream, error) {
	if id != PrimaryStream && s.mconn == nil {
		return nil, ErrStreamUnsupported
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ErrSessionClosed
	}
	st, ok := s.streams[id]
	if !ok {
		return nil, ErrStreamNotFound
	}
	return st, nil
}

func (s *session) OpenStream(ctx context.Context, id StreamID) (Stream, error) {
	if s.mconn == nil {
		return nil, ErrStreamUnsupported
	}
	if err := s.checkNewStream(id); err != nil {
		return nil, err
	}
	ms, err := s.mconn.OpenStream(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := s.addStream(id, ms)
	if err != nil {
		_ = ms.Close()
		return nil, err
	}
	return st, nil
}

func (s *session) checkNewStream(id StreamID) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case s.closed:
		return ErrSessionClosed
	case id == PrimaryStream:
		return ErrStreamExists
	case s.streams[id] != nil:
		return ErrStreamExists
	case len(s.streams) >= s.cfg.MaxStreams:
		return ErrTooManyStreams
	}
	return nil
}

// addStream registers a new stream and starts its write and read loops.
func (s *session) addStream(id StreamID, ms transport.MessageStream) (*stream, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrSessionClosed
	}
	if s.streams[id] != nil || id == PrimaryStream {
		s.mu.Unlock()
		return nil, ErrStreamExists
	}
	if len(s.streams) >= s.cfg.MaxStreams {
		s.mu.Unlock()
		return nil, ErrTooManyStreams
	}
	st := newStream(id, ms, s, s.cfg.SendQueueSize)
	s.streams[id] = st
	s.wg.Add(2)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		st.writeLoop()
	}()
	go func() {
		defer s.wg.Done()
		s.readLoop(st)
		// the stream ended on its own: release it
		s.removeStream(id)
		st.close(s.cfg.CloseTimeout, true)
	}()
	return st, nil
}

func (s *session) removeStream(id StreamID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.streams, id)
}

// acceptLoop accepts client-opened streams until the connection ends.
func (s *session) acceptLoop() {
	for {
		id, ms, err := s.mconn.AcceptStream(s.ctx)
		if err != nil {
			if errors.Is(err, transport.ErrStreamRejected) {
				s.logger.Debug("incoming stream rejected", zap.String("session", s.id), zap.Error(err))
				continue // a single malformed stream must not end the session
			}
			if !transport.IsClosed(err) && s.ctx.Err() == nil {
				s.logger.Debug("accept stream ended", zap.String("session", s.id), zap.Error(err))
			}
			return
		}
		if _, err := s.addStream(id, ms); err != nil {
			s.logger.Warn("reject stream", zap.String("session", s.id), zap.Uint16("stream", id), zap.Error(err))
			_ = ms.Close()
		}
	}
}

// readLoop reads and dispatches messages until the stream ends. A Terminate
// error from a handler closes the whole session.
func (s *session) readLoop(st *stream) {
	for {
		m, err := st.ms.ReadMessage()
		if err != nil {
			if !transport.IsClosed(err) && s.ctx.Err() == nil {
				s.logger.Warn("read failed", zap.String("session", s.id), zap.Uint16("stream", st.id), zap.Error(err))
			}
			if st.id == PrimaryStream {
				s.markRemote(err)
			}
			return
		}
		if transport.IsControl(m) {
			continue // control frames are server-to-client only
		}
		if err := s.dispatch.dispatchStream(s, st, m); err != nil {
			s.logger.Info("handler terminated session", zap.String("session", s.id), zap.Error(err))
			s.closeWith(DisconnectTerminated, CloseIllegal, "terminated")
			return
		}
	}
}

func (s *session) MaxDatagramPayload() int {
	if s.dconn == nil {
		return 0
	}
	return s.dconn.MaxDatagramPayload()
}

func (s *session) SendDatagram(t MessageType, payload []byte) error {
	if err := s.checkDatagram(payload); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ErrSessionClosed
	}
	select {
	case s.dgQueue <- transport.Message{Type: t, Payload: payload}:
		return nil
	default:
		return ErrSendQueueFull
	}
}

// sendDatagramSync bypasses the queue (Context.ReplySync on a datagram).
func (s *session) sendDatagramSync(t MessageType, payload []byte) error {
	if err := s.checkDatagram(payload); err != nil {
		return err
	}
	if s.isClosed() {
		return ErrSessionClosed
	}
	return s.dconn.SendDatagram(transport.Message{Type: t, Payload: payload})
}

func (s *session) checkDatagram(payload []byte) error {
	if s.dconn == nil {
		return ErrDatagramUnsupported
	}
	if len(payload) > s.dconn.MaxDatagramPayload() {
		return ErrDatagramTooLarge
	}
	return nil
}

func (s *session) isClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// datagramWriteLoop sends queued datagrams until the queue is closed.
func (s *session) datagramWriteLoop() {
	for m := range s.dgQueue {
		if err := s.dconn.SendDatagram(m); err != nil {
			if transport.IsClosed(err) || s.ctx.Err() != nil {
				for range s.dgQueue {
				}
				return
			}
			// unreliable by contract: log and keep going
			s.logger.Debug("datagram dropped", zap.String("session", s.id), zap.Uint8("type", m.Type), zap.Error(err))
		}
	}
}

// datagramReadLoop reads and dispatches datagrams until the session ends.
// Datagrams are dispatched sequentially, independently of every stream.
func (s *session) datagramReadLoop() {
	for {
		m, err := s.dconn.ReceiveDatagram(s.ctx)
		if err != nil {
			if !transport.IsClosed(err) && s.ctx.Err() == nil {
				s.logger.Debug("receive datagram ended", zap.String("session", s.id), zap.Error(err))
			}
			return
		}
		if err := s.dispatch.dispatchDatagram(s, m); err != nil {
			s.logger.Info("handler terminated session", zap.String("session", s.id), zap.Error(err))
			s.closeWith(DisconnectTerminated, CloseIllegal, "terminated")
			return
		}
	}
}

// deliver hands a hub message to this session, applying the stream fallback.
func (s *session) deliver(env *envelope) error {
	err := s.SendOn(env.Stream, env.Type, env.Payload)
	if err == nil || env.Stream == PrimaryStream {
		return err
	}
	if (errors.Is(err, ErrStreamUnsupported) || errors.Is(err, ErrStreamNotFound)) && env.Fallback == FallbackPrimary {
		return s.Send(env.Type, env.Payload)
	}
	return err
}

func (s *session) Close(reason string) {
	s.CloseWithCode(CloseNormal, reason)
}

// CloseWithCode drains every stream (bounded by close-timeout), then closes the connection.
func (s *session) CloseWithCode(code CloseCode, reason string) {
	s.closeWith(DisconnectClosed, code, reason)
}

// markRemote records that the client ended the connection, unless the server
// already closed the session. err is the read error that ended it.
func (s *session) markRemote(err error) {
	s.peerGoneOnce.Do(func() { close(s.peerGone) })
	if transport.IsClosed(err) {
		err = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reason.Cause == 0 {
		s.reason = DisconnectReason{Cause: DisconnectRemote, Err: err}
	}
}

// disconnectReason returns why the session ended (DisconnectRemote if nothing
// was recorded).
func (s *session) disconnectReason() DisconnectReason {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.reason.Cause == 0 {
		return DisconnectReason{Cause: DisconnectRemote}
	}
	return s.reason
}

// closeWith closes the session, recording cause unless one was recorded first.
func (s *session) closeWith(cause DisconnectCause, code CloseCode, reason string) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.reason.Cause == 0 {
			s.reason = DisconnectReason{Cause: cause, Code: code, Message: reason}
		}
		notify := s.reason.Cause != DisconnectRemote // the peer is still there to be told
		streams := slices.Collect(maps.Values(s.streams))
		if s.dgQueue != nil {
			close(s.dgQueue) // pending datagrams are flushed best-effort until the connection closes
		}
		s.mu.Unlock()

		var wg sync.WaitGroup
		for _, st := range streams {
			wg.Add(1)
			go func(st *stream) {
				defer wg.Done()
				st.close(s.cfg.CloseTimeout, st.id != PrimaryStream)
			}(st)
		}
		wg.Wait()

		if notify {
			s.sendCloseNotice(code, reason)
		}
		if err := s.conn.Close(code, reason); err != nil && !transport.IsClosed(err) {
			s.logger.Debug("close connection", zap.String("session", s.id), zap.Error(err))
		}
		s.cancel()
		close(s.done)
		s.logger.Debug("session closed", zap.String("session", s.id), zap.String("reason", reason))
	})
}

// sendCloseNotice writes the ControlClose frame on the primary stream, then
// lingers until the peer closes the connection, all bounded by close-timeout.
// The notice tells the client in-band why the session ends, even when the
// transport's close code does not reach it; a client that understands it
// closes the connection itself, which ends the linger at once.
func (s *session) sendCloseNotice(code CloseCode, reason string) {
	select {
	case <-s.peerGone:
		return // nobody left to tell
	default:
	}
	st := s.primary()
	deadline := time.NewTimer(s.cfg.CloseTimeout)
	defer deadline.Stop()

	written := make(chan error, 1)
	go func() { // a write to a stalled peer may block until the connection closes
		st.writeMu.Lock()
		defer st.writeMu.Unlock()
		written <- st.ms.WriteMessage(transport.CloseNotice(code, reason))
	}()
	select {
	case err := <-written:
		if err != nil {
			return
		}
	case <-s.peerGone:
		return
	case <-deadline.C:
		return
	}
	select {
	case <-s.peerGone:
	case <-deadline.C:
	}
}

// discardPrimary reads and drops primary messages until the connection ends,
// so a close notice sent while no read loop runs (a rejected handshake) still
// notices the peer closing.
func (s *session) discardPrimary() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			if _, err := s.primary().ms.ReadMessage(); err != nil {
				s.markRemote(err)
				return
			}
		}
	}()
}

// wait blocks until every stream goroutine finished (after close).
func (s *session) wait() {
	s.wg.Wait()
}
