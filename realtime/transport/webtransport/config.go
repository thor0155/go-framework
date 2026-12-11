package webtransport

import "time"

type Config struct {
	Host        string `mapstructure:"host"`
	Port        int    `mapstructure:"port"`
	Path        string `mapstructure:"path"`
	CertFile    string `mapstructure:"cert-file"`
	KeyFile     string `mapstructure:"key-file"`
	UseSelfCert bool   `mapstructure:"use-self-cert"`
	// MaxIncomingStreams limits the bidirectional streams a peer may open (QUIC level).
	MaxIncomingStreams int64 `mapstructure:"max-incoming-streams"`
	// AcceptTimeout bounds the wait for the primary stream / stream id prefix.
	AcceptTimeout time.Duration `mapstructure:"accept-timeout"`
	// MaxMessageSize is the maximum payload size of one frame (bytes).
	MaxMessageSize int `mapstructure:"max-message-size"`
}

const (
	defaultPath               = "/webtransport"
	defaultPort               = 8443
	defaultMaxIncomingStreams = 16
	defaultAcceptTimeout      = 10 * time.Second
	defaultMaxMessageSize     = 1 << 20
)

// ApplyDefaults fills zero fields. New calls it too, so a Config built by
// hand works without it.
func (c *Config) ApplyDefaults() {
	if c.Path == "" {
		c.Path = defaultPath
	}
	if c.Port == 0 {
		c.Port = defaultPort
	}
	if c.MaxIncomingStreams <= 0 {
		c.MaxIncomingStreams = defaultMaxIncomingStreams
	}
	if c.AcceptTimeout <= 0 {
		c.AcceptTimeout = defaultAcceptTimeout
	}
	if c.MaxMessageSize <= 0 {
		c.MaxMessageSize = defaultMaxMessageSize
	}
}
