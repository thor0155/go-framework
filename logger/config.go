package logger

import "github.com/thor0155/go-framework/config"

type LogConfig struct {
	Level string `mapstructure:"level"`
}

func ProvideLogConfig(helper config.ConfigHelper) (*LogConfig, error) {
	var r LogConfig
	err := helper.UnmarshalKey("log", &r)
	if r.Level == "" {
		r.Level = "info"
	}
	return &r, err
}
