package db

import "github.com/thor0155/go-framework/config"

type RedisMode = string

const (
	RedisModeSingle   RedisMode = "single"
	RedisModeSentinel RedisMode = "sentinel"
	RedisModeCluster  RedisMode = "cluster"
)

type RedisConfig struct {
	Active          bool      `mapstructure:"active"`
	Mode            RedisMode `mapstructure:"mode"`
	Username        string    `mapstructure:"username"`
	Password        string    `mapstructure:"password"`
	Endpoints       []string  `mapstructure:"endpoints"`
	DB              int       `mapstructure:"db"`
	MasterName      string    `mapstructure:"masterName"`
	MaxRetries      int       `mapstructure:"maxRetries"`
	MinRetryBackoff string    `mapstructure:"minRetryBackoff"`
	MaxRetryBackoff string    `mapstructure:"maxRetryBackoff"`
	PoolSize        int       `mapstructure:"poolSize"`
	MinIdleConns    int       `mapstructure:"minIdleConns"`
	ConnMaxLifetime string    `mapstructure:"connMaxLifetime"`
	PoolTimeout     string    `mapstructure:"poolTimeout"`
	ConnMaxIdleTime string    `mapstructure:"connMaxIdleTime"`
}

// ApplyDefaults fills zero fields. Other fields keep their zero value, which
// go-redis treats as its own default.
func (c *RedisConfig) ApplyDefaults() {
	if c.Mode == "" {
		c.Mode = RedisModeSingle
	}
}

func NewRedisConfig(configHelper config.ConfigHelper) (*RedisConfig, error) {
	var cfg RedisConfig
	if err := configHelper.UnmarshalKey("components.db.redis", &cfg); err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	return &cfg, nil
}
