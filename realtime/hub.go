package realtime

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/realtime/broker"
	"github.com/thor0155/go-framework/realtime/presence"
	"go.uber.org/zap"
)

// Hub is the Client of a realtime node: on top of cluster-wide delivery and
// presence queries, it manages the sessions this node hosts. It only exists
// in processes running a realtime Server (ServerSet). Other processes use a
// Client (ClientSet).
type Hub interface {
	Client

	NodeID() string

	// ── group membership (session must be hosted by this node) ──
	JoinGroup(ctx context.Context, group string, s Session) error
	LeaveGroup(ctx context.Context, group string, s Session) error

	// ── this node only ──
	LocalSession(id string) (Session, bool)
	LocalSessions(filter func(Session) bool) []Session
}

const hubOpTimeout = 10 * time.Second

// ClusterHub is the Hub implementation. It is a lifecycle component: Init
// starts the broker and presence, Close releases them.
type ClusterHub struct {
	messenger // cluster-wide delivery; also provides broker and subjects
	directory // presence queries; also provides presence

	name   string
	nodeID string
	logger *zap.Logger

	topicMu sync.Mutex // serialises index changes that (un)subscribe topics

	mu       sync.RWMutex
	sessions map[string]*session
	groups   map[string]map[string]*session
	users    map[string]map[string]*session
	subs     map[string]broker.Subscription
	allSub   broker.Subscription

	closeOnce sync.Once
	closeErr  error
}

var (
	_ Hub           = (*ClusterHub)(nil)
	_ obj.Component = (*ClusterHub)(nil)
	_ obj.Closeable = (*ClusterHub)(nil)
)

func NewClusterHub(cfg *Config, b broker.Broker, p presence.Presence, logger *zap.Logger) *ClusterHub {
	name := "realtime-hub"
	nodeID := cfg.NodeID
	if nodeID == "" {
		nodeID, _ = os.Hostname()
	}
	nodeID += "-" + uuid.NewString()[:8]

	return &ClusterHub{
		messenger: messenger{broker: b, subjects: subjects{prefix: cfg.Broker.Prefix}},
		directory: directory{presence: p},
		name:      name,
		nodeID:    nodeID,
		logger:    logger.Named(name),
		sessions:  make(map[string]*session),
		groups:    make(map[string]map[string]*session),
		users:     make(map[string]map[string]*session),
		subs:      make(map[string]broker.Subscription),
	}
}

func (h *ClusterHub) Name() string   { return h.name }
func (h *ClusterHub) Active() bool   { return true }
func (h *ClusterHub) NodeID() string { return h.nodeID }

func (h *ClusterHub) Init() error {
	ctx, cancel := context.WithTimeout(context.Background(), hubOpTimeout)
	defer cancel()

	if err := h.broker.Start(ctx); err != nil {
		return errors.Wrap(err, "start broker")
	}
	if err := h.presence.Start(ctx, h.nodeID); err != nil {
		return errors.Wrap(err, "start presence")
	}
	sub, err := h.broker.Subscribe(ctx, h.subjects.all(), func(_ string, data []byte) {
		h.deliver(data, func() []*session { return mapValues(h.sessions) })
	})
	if err != nil {
		return errors.Wrap(err, "subscribe broadcast subject")
	}
	h.allSub = sub
	h.logger.Info("hub started",
		zap.String("node", h.nodeID), zap.String("broker", h.broker.Name()), zap.String("presence", h.presence.Name()))
	return nil
}

// Close is idempotent.
func (h *ClusterHub) Close(ctx context.Context) error {
	h.closeOnce.Do(func() { h.closeErr = h.close(ctx) })
	return h.closeErr
}

func (h *ClusterHub) close(ctx context.Context) error {
	h.topicMu.Lock()
	h.mu.Lock()
	subs := h.subs
	h.subs = make(map[string]broker.Subscription)
	h.mu.Unlock()
	h.topicMu.Unlock()

	if h.allSub != nil {
		_ = h.allSub.Unsubscribe(ctx)
	}
	for _, s := range subs {
		_ = s.Unsubscribe(ctx)
	}
	errP := h.presence.Close(ctx)
	errB := h.broker.Close(ctx)
	return errors.CombineErrors(errP, errB)
}

// ───────────────────────── delivery ─────────────────────────

// Sending (SendToSession, SendToUser, PublishGroup, BroadcastAll, Kick) is
// provided by the embedded messenger.

// deliver decodes a broker message and hands it to the targeted local sessions.
func (h *ClusterHub) deliver(data []byte, targets func() []*session) {
	env, err := decodeEnvelope(data)
	if err != nil {
		h.logger.Warn("drop malformed envelope", zap.Error(err))
		return
	}
	h.mu.RLock()
	sessions := targets()
	h.mu.RUnlock()

	for _, s := range sessions {
		if env.excluded(s.id) {
			continue
		}
		switch env.Op {
		case opKick:
			go s.closeWith(DisconnectKicked, CloseNormal, env.Reason)
		default:
			if err := s.deliver(env); err != nil && !errors.Is(err, ErrSessionClosed) {
				h.logger.Debug("drop message", zap.String("session", s.id), zap.Uint8("type", env.Type), zap.Error(err))
			}
		}
	}
}

// ───────────────────────── local index ─────────────────────────

// attach registers a new local session (called by the Server).
func (h *ClusterHub) attach(ctx context.Context, s *session) error {
	h.topicMu.Lock()
	defer h.topicMu.Unlock()

	h.mu.Lock()
	h.sessions[s.id] = s
	h.mu.Unlock()

	subject := h.subjects.session(s.id)
	if err := h.subscribeLocked(ctx, subject, func() []*session {
		if ls, ok := h.sessions[s.id]; ok {
			return []*session{ls}
		}
		return nil
	}); err != nil {
		h.mu.Lock()
		delete(h.sessions, s.id)
		h.mu.Unlock()
		return err
	}
	return nil
}

// detach removes a local session from groups, presence and the index.
func (h *ClusterHub) detach(ctx context.Context, s *session) {
	for _, group := range s.Groups() {
		if err := h.LeaveGroup(ctx, group, s); err != nil {
			h.logger.Warn("leave on detach", zap.String("session", s.id), zap.String("group", group), zap.Error(err))
		}
	}
	if id := s.Identity(); id != "" {
		h.unbindIdentity(ctx, s, id)
	}

	h.topicMu.Lock()
	defer h.topicMu.Unlock()
	h.mu.Lock()
	delete(h.sessions, s.id)
	h.mu.Unlock()
	h.unsubscribeLocked(ctx, h.subjects.session(s.id))
}

func (h *ClusterHub) bindIdentity(ctx context.Context, s *session, identity string) error {
	if identity == "" {
		return errors.New("realtime: empty identity")
	}
	if old := s.Identity(); old == identity {
		return nil
	} else if old != "" {
		h.unbindIdentity(ctx, s, old)
	}
	s.setIdentity(identity)

	h.topicMu.Lock()
	h.mu.Lock()
	first := addIndex(h.users, identity, s)
	h.mu.Unlock()
	if first {
		if err := h.subscribeLocked(ctx, h.subjects.user(identity), func() []*session {
			return mapValues(h.users[identity])
		}); err != nil {
			h.mu.Lock()
			removeIndex(h.users, identity, s.id)
			h.mu.Unlock()
			h.topicMu.Unlock()
			s.setIdentity("")
			return err
		}
	}
	h.topicMu.Unlock()

	return h.presence.Bind(ctx, presence.Member{
		SessionID:   s.id,
		Identity:    identity,
		Node:        h.nodeID,
		ConnectedAt: s.connectedAt,
	})
}

func (h *ClusterHub) unbindIdentity(ctx context.Context, s *session, identity string) {
	h.topicMu.Lock()
	h.mu.Lock()
	last := removeIndex(h.users, identity, s.id)
	h.mu.Unlock()
	if last {
		h.unsubscribeLocked(ctx, h.subjects.user(identity))
	}
	h.topicMu.Unlock()

	if err := h.presence.Unbind(ctx, identity, s.id); err != nil {
		h.logger.Warn("presence unbind", zap.String("session", s.id), zap.Error(err))
	}
}

func (h *ClusterHub) JoinGroup(ctx context.Context, group string, s Session) error {
	ls, ok := s.(*session)
	if !ok {
		return ErrNotLocalSession
	}
	if !ls.addGroup(group) {
		return nil
	}

	h.topicMu.Lock()
	h.mu.Lock()
	first := addIndex(h.groups, group, ls)
	h.mu.Unlock()
	if first {
		if err := h.subscribeLocked(ctx, h.subjects.group(group), func() []*session {
			return mapValues(h.groups[group])
		}); err != nil {
			h.mu.Lock()
			removeIndex(h.groups, group, ls.id)
			h.mu.Unlock()
			h.topicMu.Unlock()
			ls.removeGroup(group)
			return err
		}
	}
	h.topicMu.Unlock()

	return h.presence.JoinGroup(ctx, group, presence.Member{
		SessionID:   ls.id,
		Identity:    ls.Identity(),
		Node:        h.nodeID,
		ConnectedAt: ls.connectedAt,
		JoinedAt:    ls.groupJoinedAt(group),
	})
}

func (h *ClusterHub) LeaveGroup(ctx context.Context, group string, s Session) error {
	ls, ok := s.(*session)
	if !ok {
		return ErrNotLocalSession
	}
	if !ls.removeGroup(group) {
		return nil
	}

	h.topicMu.Lock()
	h.mu.Lock()
	last := removeIndex(h.groups, group, ls.id)
	h.mu.Unlock()
	if last {
		h.unsubscribeLocked(ctx, h.subjects.group(group))
	}
	h.topicMu.Unlock()

	return h.presence.LeaveGroup(ctx, group, ls.id)
}

// subscribeLocked subscribes subject; targets is evaluated under h.mu.RLock.
// Caller holds topicMu.
func (h *ClusterHub) subscribeLocked(ctx context.Context, subject string, targets func() []*session) error {
	sub, err := h.broker.Subscribe(ctx, subject, func(_ string, data []byte) {
		h.deliver(data, targets)
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.subs[subject] = sub
	h.mu.Unlock()
	return nil
}

// unsubscribeLocked releases subject. Caller holds topicMu.
func (h *ClusterHub) unsubscribeLocked(ctx context.Context, subject string) {
	h.mu.Lock()
	sub, ok := h.subs[subject]
	delete(h.subs, subject)
	h.mu.Unlock()
	if ok {
		if err := sub.Unsubscribe(ctx); err != nil {
			h.logger.Warn("unsubscribe", zap.String("subject", subject), zap.Error(err))
		}
	}
}

// ───────────────────────── queries ─────────────────────────

// Cluster-wide queries (GroupMembers, GroupCount, IsOnline, UserSessions)
// are provided by the embedded directory.

func (h *ClusterHub) LocalSession(id string) (Session, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.sessions[id]
	if !ok {
		return nil, false
	}
	return s, true
}

func (h *ClusterHub) LocalSessions(filter func(Session) bool) []Session {
	h.mu.RLock()
	all := mapValues(h.sessions)
	h.mu.RUnlock()

	out := make([]Session, 0, len(all))
	for _, s := range all {
		if filter == nil || filter(s) {
			out = append(out, s)
		}
	}
	return out
}

func (h *ClusterHub) localSessions() []*session {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return mapValues(h.sessions)
}

// ───────────────────────── helpers ─────────────────────────

func addIndex(idx map[string]map[string]*session, key string, s *session) (first bool) {
	m, ok := idx[key]
	if !ok {
		m = make(map[string]*session)
		idx[key] = m
	}
	m[s.id] = s
	return len(m) == 1
}

func removeIndex(idx map[string]map[string]*session, key, sessionID string) (last bool) {
	m, ok := idx[key]
	if !ok {
		return false
	}
	if _, exists := m[sessionID]; !exists {
		return false
	}
	delete(m, sessionID)
	if len(m) == 0 {
		delete(idx, key)
		return true
	}
	return false
}

func mapValues(m map[string]*session) []*session {
	out := make([]*session, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	return out
}
