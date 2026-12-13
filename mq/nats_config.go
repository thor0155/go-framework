package mq

import (
	"time"

	"github.com/thor0155/go-framework/config"
)

type NatsConfig struct {
	Active bool `mapstructure:"active"`
	// URLs of the cluster, e.g. nats://nats:4222. Comma separated in env.
	URLs     []string `mapstructure:"urls"`
	Name     string   `mapstructure:"name"`
	Username string   `mapstructure:"username"`
	Password string   `mapstructure:"password"`
	Token    string   `mapstructure:"token"`
	// MaxReconnects < 0 means reconnect forever.
	MaxReconnects  int           `mapstructure:"maxReconnects"`
	ReconnectWait  time.Duration `mapstructure:"reconnectWait"`
	ConnectTimeout time.Duration `mapstructure:"connectTimeout"`
	DrainTimeout   time.Duration `mapstructure:"drainTimeout"`
	// Streams are created (or updated to this configuration) at Init. Listing
	// any needs a server with JetStream enabled.
	Streams []StreamConfig `mapstructure:"streams"`
}

// StreamConfig is a JetStream stream, stored on file.
type StreamConfig struct {
	Name string `mapstructure:"name"`
	// Subjects the stream stores; wildcards allowed, e.g. "wallet.>".
	Subjects []string `mapstructure:"subjects"`
	// MaxAge drops older messages; 0 keeps them until other limits apply.
	MaxAge time.Duration `mapstructure:"maxAge"`
	// Duplicates is the window in which a message ID seen before is dropped;
	// 0 means the server's default, 2 minutes.
	Duplicates time.Duration `mapstructure:"duplicates"`
}

// ApplyDefaults fills zero durations. MaxReconnects is left alone: 0 is a
// meaningful value (never reconnect), so it cannot double as "unset".
func (c *NatsConfig) ApplyDefaults() {
	if c.ReconnectWait <= 0 {
		c.ReconnectWait = 2 * time.Second
	}
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = 2 * time.Second
	}
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = 5 * time.Second
	}
}

func NewNatsConfig(helper config.ConfigHelper) (*NatsConfig, error) {
	var cfg NatsConfig
	if err := helper.UnmarshalKey("components.mq.nats", &cfg); err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	return &cfg, nil
}
