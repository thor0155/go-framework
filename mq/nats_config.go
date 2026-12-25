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
	// InboxPrefix replaces _INBOX for the replies this connection waits for:
	// requests, JetStream API calls and pull consumer fetches. With one prefix
	// per user, a server can let each user subscribe only to its own replies.
	// Empty keeps _INBOX.
	InboxPrefix string `mapstructure:"inboxPrefix"`
	// MaxReconnects < 0 means reconnect forever.
	MaxReconnects  int           `mapstructure:"maxReconnects"`
	ReconnectWait  time.Duration `mapstructure:"reconnectWait"`
	ConnectTimeout time.Duration `mapstructure:"connectTimeout"`
	DrainTimeout   time.Duration `mapstructure:"drainTimeout"`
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
