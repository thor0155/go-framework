package postgres

import (
	"time"

	"github.com/thor0155/go-framework/config"
)

const (
	defaultHost           = "localhost"
	defaultPort           = 5432
	defaultUser           = "postgres"
	defaultDBName         = "postgres"
	defaultSSLMode        = "prefer"
	defaultTimeZone       = "UTC"
	defaultConnectTimeout = 5 * time.Second
)

// Config is components.db.postgres.
type Config struct {
	Active   bool   `mapstructure:"active"`
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
	DBName   string `mapstructure:"dbname"`
	// disable, allow, prefer, require, verify-ca or verify-full
	SSLMode string `mapstructure:"sslMode"`
	// TimeZone is the sessions' time zone, and the location of the
	// timestamptz values scanned into time.Time.
	TimeZone        string        `mapstructure:"timeZone"`
	MaxOpenConns    int           `mapstructure:"maxOpenConns"`
	MaxIdleConns    int           `mapstructure:"maxIdleConns"`
	ConnMaxLifetime time.Duration `mapstructure:"connMaxLifetime"`
	ConnMaxIdleTime time.Duration `mapstructure:"connMaxIdleTime"`
	ConnectTimeout  time.Duration `mapstructure:"connectTimeout"`
	// StatementTimeout is how long the server lets a statement run; 0 is the
	// server's own setting.
	StatementTimeout time.Duration `mapstructure:"statementTimeout"`
	Debug            bool          `mapstructure:"debug"`
}

// ApplyDefaults fills zero fields. Other fields keep their zero value: no
// password, no pool limits, no connection lifetime limits and the server's
// statement timeout.
func (c *Config) ApplyDefaults() {
	if c.Host == "" {
		c.Host = defaultHost
	}
	if c.Port == 0 {
		c.Port = defaultPort
	}
	if c.User == "" {
		c.User = defaultUser
	}
	if c.DBName == "" {
		c.DBName = defaultDBName
	}
	if c.SSLMode == "" {
		c.SSLMode = defaultSSLMode
	}
	if c.TimeZone == "" {
		c.TimeZone = defaultTimeZone
	}
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = defaultConnectTimeout
	}
}

func NewConfig(configHelper config.ConfigHelper) (*Config, error) {
	var cfg Config
	if err := configHelper.UnmarshalKey("components.db.postgres", &cfg); err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	return &cfg, nil
}
