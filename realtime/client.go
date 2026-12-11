package realtime

import (
	"context"
	"sync"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/realtime/broker"
	"github.com/thor0155/go-framework/realtime/presence"
	"go.uber.org/zap"
)

// Messenger delivers messages to sessions on any node, through the broker.
// Delivery is at-most-once: sending to an offline target is not an error.
type Messenger interface {
	SendToSession(ctx context.Context, sessionID string, t MessageType, payload []byte, opts ...SendOption) error
	SendToUser(ctx context.Context, identity string, t MessageType, payload []byte, opts ...SendOption) error
	PublishGroup(ctx context.Context, group string, t MessageType, payload []byte, opts ...SendOption) error
	BroadcastAll(ctx context.Context, t MessageType, payload []byte, opts ...SendOption) error
	Kick(ctx context.Context, sessionID string, reason string) error
}

// Directory answers cluster-wide presence queries (read-only).
type Directory interface {
	GroupMembers(ctx context.Context, group string) ([]presence.Member, error)
	GroupCount(ctx context.Context, group string) (int, error)
	IsOnline(ctx context.Context, identity string) (bool, error)
	UserSessions(ctx context.Context, identity string) ([]presence.Member, error)
}

// Client is everything a process without a realtime Server can do: deliver
// messages and query presence. An admin server or a worker gets a Client from
// ClientSet; on a realtime node, the Hub is also a Client.
type Client interface {
	Messenger
	Directory
}

// ErrClusterDriverRequired is returned by ProvideClient for a local broker or
// presence driver: a separate process cannot reach the server's memory.
var ErrClusterDriverRequired = errors.New("realtime: a client needs a cluster broker and presence (nats or redis), not local")

// ───────────────────────── shared implementation ─────────────────────────

// messenger implements Messenger; ClusterHub and ClusterClient embed it.
type messenger struct {
	broker   broker.Broker
	subjects subjects
}

func (m messenger) SendToSession(ctx context.Context, sessionID string, t MessageType, payload []byte, opts ...SendOption) error {
	return m.publish(ctx, m.subjects.session(sessionID), newEnvelope(t, payload, opts))
}

func (m messenger) SendToUser(ctx context.Context, identity string, t MessageType, payload []byte, opts ...SendOption) error {
	return m.publish(ctx, m.subjects.user(identity), newEnvelope(t, payload, opts))
}

func (m messenger) PublishGroup(ctx context.Context, group string, t MessageType, payload []byte, opts ...SendOption) error {
	return m.publish(ctx, m.subjects.group(group), newEnvelope(t, payload, opts))
}

func (m messenger) BroadcastAll(ctx context.Context, t MessageType, payload []byte, opts ...SendOption) error {
	return m.publish(ctx, m.subjects.all(), newEnvelope(t, payload, opts))
}

func (m messenger) Kick(ctx context.Context, sessionID string, reason string) error {
	return m.publish(ctx, m.subjects.session(sessionID), &envelope{Op: opKick, Reason: reason})
}

func (m messenger) publish(ctx context.Context, subject string, env *envelope) error {
	b, err := encodeEnvelope(env)
	if err != nil {
		return err
	}
	return m.broker.Publish(ctx, subject, b)
}

// directory implements Directory; ClusterHub and ClusterClient embed it.
type directory struct {
	presence presence.Presence
}

func (d directory) GroupMembers(ctx context.Context, group string) ([]presence.Member, error) {
	return d.presence.GroupMembers(ctx, group)
}

func (d directory) GroupCount(ctx context.Context, group string) (int, error) {
	m, err := d.presence.GroupMembers(ctx, group)
	return len(m), err
}

func (d directory) IsOnline(ctx context.Context, identity string) (bool, error) {
	m, err := d.presence.Sessions(ctx, identity)
	return len(m) > 0, err
}

func (d directory) UserSessions(ctx context.Context, identity string) ([]presence.Member, error) {
	return d.presence.Sessions(ctx, identity)
}

// ───────────────────────── ClusterClient ─────────────────────────

// ClusterClient is the Client for processes that host no connections. Unlike
// ClusterHub it subscribes to nothing and opens presence read-only, so the
// process never appears as a realtime node. It is a lifecycle component:
// Init starts the broker and opens presence, Close releases them.
type ClusterClient struct {
	messenger
	directory
	name   string
	logger *zap.Logger

	closeOnce sync.Once
	closeErr  error
}

var (
	_ Client        = (*ClusterClient)(nil)
	_ obj.Component = (*ClusterClient)(nil)
	_ obj.Closeable = (*ClusterClient)(nil)
)

// NewClusterClient creates a client. Use ProvideClient in wire, which also
// rejects local drivers.
func NewClusterClient(cfg *Config, b broker.Broker, p presence.Presence, logger *zap.Logger) *ClusterClient {
	name := "realtime-client"
	return &ClusterClient{
		messenger: messenger{broker: b, subjects: subjects{prefix: cfg.Broker.Prefix}},
		directory: directory{presence: p},
		name:      name,
		logger:    logger.Named(name),
	}
}

// ProvideClient creates the client for ClientSet. Local drivers are rejected:
// they would silently deliver nothing.
func ProvideClient(cfg *Config, b broker.Broker, p presence.Presence, logger *zap.Logger) (*ClusterClient, error) {
	if cfg.Broker.Driver == DriverLocal || cfg.Presence.Driver == DriverLocal {
		return nil, errors.Wrapf(ErrClusterDriverRequired, "broker %q, presence %q", cfg.Broker.Driver, cfg.Presence.Driver)
	}
	return NewClusterClient(cfg, b, p, logger), nil
}

func (c *ClusterClient) Name() string { return c.name }
func (c *ClusterClient) Active() bool { return true }

func (c *ClusterClient) Init() error {
	ctx, cancel := context.WithTimeout(context.Background(), hubOpTimeout)
	defer cancel()

	if err := c.broker.Start(ctx); err != nil {
		return errors.Wrap(err, "start broker")
	}
	if err := c.presence.Open(ctx); err != nil {
		return errors.Wrap(err, "open presence")
	}
	c.logger.Info("client started", zap.String("broker", c.broker.Name()), zap.String("presence", c.presence.Name()))
	return nil
}

// Close is idempotent.
func (c *ClusterClient) Close(ctx context.Context) error {
	c.closeOnce.Do(func() {
		c.closeErr = errors.CombineErrors(c.presence.Close(ctx), c.broker.Close(ctx))
	})
	return c.closeErr
}
