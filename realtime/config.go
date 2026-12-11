package realtime

import (
	"time"

	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/realtime/transport/websocket"
	"github.com/thor0155/go-framework/realtime/transport/webtransport"
)

const ConfigKey = "servers.realtime"

const (
	DriverLocal = "local"
	DriverRedis = "redis"
	DriverNats  = "nats" // broker only: NATS core has no storage for presence
)

type Config struct {
	// Transport selects one transport: "webtransport" (default) or "websocket".
	Transport string `mapstructure:"transport"`
	// NodeID identifies this process in the cluster. Empty means hostname.
	// A random suffix is always appended so a restarted process never reuses
	// the presence entries of its previous incarnation.
	NodeID string `mapstructure:"node-id"`

	WebTransport webtransport.Config `mapstructure:"webtransport"`
	WebSocket    websocket.Config    `mapstructure:"websocket"`
	Session      SessionConfig       `mapstructure:"session"`
	Broker       BrokerConfig        `mapstructure:"broker"`
	Presence     PresenceConfig      `mapstructure:"presence"`
}

type SessionConfig struct {
	// SendQueueSize is the async send buffer per stream.
	SendQueueSize int `mapstructure:"send-queue-size"`
	// MaxStreams is the maximum number of logical streams per session, including the primary.
	MaxStreams int `mapstructure:"max-streams"`
	// HandshakeTimeout bounds the wait for the first message on the primary stream.
	HandshakeTimeout time.Duration `mapstructure:"handshake-timeout"`
	// CloseTimeout bounds draining queued messages when a session closes.
	CloseTimeout time.Duration `mapstructure:"close-timeout"`
	// DatagramQueueSize is the async datagram send buffer per session.
	DatagramQueueSize int `mapstructure:"datagram-queue-size"`
}

type BrokerConfig struct {
	// Driver: "local" (default, single node), "redis" or "nats".
	Driver string `mapstructure:"driver"`
	// Prefix of every subject.
	Prefix string `mapstructure:"prefix"`
	// Nats overrides components.mq.nats for the broker when Active: the whole
	// block then describes a dedicated connection (fields are not merged with
	// the shared config). Inactive means the shared connection is used.
	Nats mq.NatsConfig `mapstructure:"nats"`
	// Redis overrides components.db.redis for the broker, like Nats.
	Redis db.RedisConfig `mapstructure:"redis"`
}

type PresenceConfig struct {
	// Driver: "local" (default, single node) or "redis".
	Driver    string        `mapstructure:"driver"`
	Prefix    string        `mapstructure:"prefix"`
	TTL       time.Duration `mapstructure:"ttl"`
	Heartbeat time.Duration `mapstructure:"heartbeat"`
	// Redis overrides components.db.redis for presence when Active: the whole
	// block then describes a dedicated connection.
	Redis db.RedisConfig `mapstructure:"redis"`
}

// Defaults: every config struct fills its own zero fields in ApplyDefaults,
// and a parent calls ApplyDefaults on each nested config. The methods are
// idempotent and exported, because nested configs live in other packages
// (transports, db, mq).

// ApplyDefaults fills zero fields of the whole realtime config.
func (c *Config) ApplyDefaults() {
	if c.Transport == "" {
		c.Transport = webtransport.Name
	}
	c.WebTransport.ApplyDefaults()
	c.WebSocket.ApplyDefaults()
	c.Session.ApplyDefaults()
	c.Broker.ApplyDefaults()
	c.Presence.ApplyDefaults()
}

func (c *SessionConfig) ApplyDefaults() {
	if c.SendQueueSize <= 0 {
		c.SendQueueSize = 128
	}
	if c.MaxStreams <= 0 {
		c.MaxStreams = 8
	}
	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = 10 * time.Second
	}
	if c.CloseTimeout <= 0 {
		c.CloseTimeout = 3 * time.Second
	}
	if c.DatagramQueueSize <= 0 {
		c.DatagramQueueSize = 64
	}
}

// ApplyDefaults also fills the override blocks, so an active one only needs
// the fields that differ from the driver defaults.
func (c *BrokerConfig) ApplyDefaults() {
	if c.Driver == "" {
		c.Driver = DriverLocal
	}
	if c.Prefix == "" {
		c.Prefix = "rt"
	}
	c.Nats.ApplyDefaults()
	c.Redis.ApplyDefaults()
}

func (c *PresenceConfig) ApplyDefaults() {
	if c.Driver == "" {
		c.Driver = DriverLocal
	}
	if c.Prefix == "" {
		c.Prefix = "rt"
	}
	if c.TTL <= 0 {
		c.TTL = 30 * time.Second
	}
	if c.Heartbeat <= 0 {
		c.Heartbeat = 10 * time.Second
	}
	c.Redis.ApplyDefaults()
}

func ProvideConfig(helper config.ConfigHelper) (*Config, error) {
	var cfg Config
	if err := helper.UnmarshalKey(ConfigKey, &cfg); err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	return &cfg, nil
}
