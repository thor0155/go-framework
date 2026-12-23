package mongodb

import "github.com/thor0155/go-framework/config"

// Config is components.db.mongodb.
type Config struct {
	Active                 bool     `mapstructure:"active"`
	Hosts                  []string `mapstructure:"hosts"`
	ReplicaSet             string   `mapstructure:"replicaSet"`
	DirectConnection       bool     `mapstructure:"directConnection"`
	MaxPoolSize            uint64   `mapstructure:"maxPoolSize"`
	MinPoolSize            uint64   `mapstructure:"minPoolSize"`
	ConnectTimeoutMS       int      `mapstructure:"connectTimeoutMS"`
	ServerSelectionTimeout int      `mapstructure:"serverSelectionTimeoutMS"`
	HeartbeatIntervalMS    int      `mapstructure:"heartbeatIntervalMS"`
	//option: primary, primaryPreferred, secondary, secondaryPreferred, nearest
	ReadPreference string `mapstructure:"readPreference"`
	RetryWrites    bool   `mapstructure:"retryWrites"`
	RetryReads     bool   `mapstructure:"retryReads"`
	// e.g. majority, w:1, w:2, w:3, w: "majority", w: "tagSet", wtimeout: 1000
	WriteConcern string    `mapstructure:"writeConcern"`
	Username     string    `mapstructure:"username"`
	Password     string    `mapstructure:"password"`
	DbName       string    `mapstructure:"dbname"`
	Log          LogConfig `mapstructure:"log"`
}

type LogConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Debug   bool `mapstructure:"debug"`
}

func NewConfig(configHelper config.ConfigHelper) (*Config, error) {
	var cfg Config
	if err := configHelper.UnmarshalKey("components.db.mongodb", &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
