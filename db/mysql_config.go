package db

import (
	"github.com/thor0155/go-framework/config"
)

const (
	defaultMysqlUserName     = "root"
	defaultMysqlHost         = "localhost"
	defaultMysqlPort         = 3306
	defaultMysqlDatabase     = "test"
	defaultMysqlCharset      = "utf8mb4"
	defaultMysqlTimeout      = "5s"
	defaultMysqlReadTimeout  = "10s"
	defaultMysqlWriteTimeout = "10s"
)

type MySQLConfig struct {
	Active          bool   `mapstructure:"active"`
	Host            string `mapstructure:"host"`
	Port            int    `mapstructure:"port"`
	User            string `mapstructure:"user"`
	Password        string `mapstructure:"password"`
	DBName          string `mapstructure:"dbname"`
	Charset         string `mapstructure:"charset"`
	ParseTime       bool   `mapstructure:"parseTime"`
	Loc             string `mapstructure:"loc"`
	MaxOpenConns    int    `mapstructure:"maxOpenConns"`
	MaxIdleConns    int    `mapstructure:"maxIdleConns"`
	ConnMaxLifetime string `mapstructure:"connMaxLifetime"`
	ConnMaxIdleTime string `mapstructure:"connMaxIdleTime"`
	Timeout         string `mapstructure:"timeout"`
	ReadTimeout     string `mapstructure:"readTimeout"`
	WriteTimeout    string `mapstructure:"writeTimeout"`
	Debug           bool   `mapstructure:"debug"`
}

// ApplyDefaults fills zero fields. Other fields keep their zero value: no
// password, no pool limits, no connection lifetime limits, parseTime off and
// the driver's default location (UTC).
func (c *MySQLConfig) ApplyDefaults() {
	if c.User == "" {
		c.User = defaultMysqlUserName
	}
	if c.Host == "" {
		c.Host = defaultMysqlHost
	}
	if c.Port == 0 {
		c.Port = defaultMysqlPort
	}
	if c.DBName == "" {
		c.DBName = defaultMysqlDatabase
	}
	if c.Charset == "" {
		c.Charset = defaultMysqlCharset
	}
	if c.Timeout == "" {
		c.Timeout = defaultMysqlTimeout
	}
	if c.ReadTimeout == "" {
		c.ReadTimeout = defaultMysqlReadTimeout
	}
	if c.WriteTimeout == "" {
		c.WriteTimeout = defaultMysqlWriteTimeout
	}
}

func NewMysqlConfig(configHelper config.ConfigHelper) (*MySQLConfig, error) {
	var cfg MySQLConfig
	if err := configHelper.UnmarshalKey("components.db.mysql", &cfg); err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	return &cfg, nil
}
