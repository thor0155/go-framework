package httpserver

import "github.com/thor0155/go-framework/config"

type HttpServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
	Cors CORS   `mapstructure:"cors"`
	// TrustedProxies are the proxy IPs/CIDRs allowed to set X-Forwarded-For.
	// Empty trusts none, so ClientIP() is the TCP peer and cannot be spoofed.
	TrustedProxies []string `mapstructure:"trustedProxies"`
}

type CORS struct {
	Enabled          bool
	AllowCredentials bool
	AllowOrigins     []string
	ExposeHeaders    []string
}

func ProvideHttpServerConfig(helper config.ConfigHelper) (*HttpServerConfig, error) {
	var r HttpServerConfig
	err := helper.UnmarshalKey("servers.http-server", &r)
	return &r, err
}
