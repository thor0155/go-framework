package tracing

import (
	"time"

	"github.com/thor0155/go-framework/config"
)

// ConfigKey is where the tracing configuration lives.
const ConfigKey = "components.tracing"

// The protocols spans are sent with (Config.Protocol).
const (
	ProtocolGRPC = "grpc"
	ProtocolHTTP = "http"
)

// Config is the tracing configuration. Inactive (the default), the process
// has no tracing at all: no instrumentation, no span, no trace context
// passed on (see Enabled).
type Config struct {
	Active bool `mapstructure:"active"`
	// ServiceName is the service.name of every span, e.g. "game". Required
	// when active.
	ServiceName string `mapstructure:"serviceName"`
	// ServiceVersion is the service.version, e.g. the release tag; empty
	// means the build version (config.GetBuildVersion, set with -ldflags).
	ServiceVersion string `mapstructure:"serviceVersion"`
	// Environment is the deployment.environment.name, e.g. "local"; empty
	// means the build's environment name (config.GetEnvName).
	Environment string `mapstructure:"environment"`
	// Protocol is how spans are sent: "grpc" (OTLP/gRPC, the receiver's port
	// 4317) or "http" (OTLP/HTTP with protobuf, port 4318, path /v1/traces).
	// Empty means "grpc". A collector and Tempo take both alike.
	Protocol string `mapstructure:"protocol"`
	// Endpoint is the OTLP receiver, host:port: Tempo itself (e.g.
	// "tempo.monitoring.svc:4317") or an OpenTelemetry Collector that sends
	// on. Required when active.
	Endpoint string `mapstructure:"endpoint"`
	// Insecure sends without TLS, inside the cluster network.
	Insecure bool `mapstructure:"insecure"`
	// SampleRatio is the share of new traces recorded, 0 to 1; 0 means 1
	// (every trace). A request or message that arrives in a trace follows
	// its sender's decision instead.
	SampleRatio float64 `mapstructure:"sampleRatio"`
	// ExportTimeout bounds one export; 0 means 10s.
	ExportTimeout time.Duration `mapstructure:"exportTimeout"`
}

// ApplyDefaults fills the zero values that have a default.
func (c *Config) ApplyDefaults() {
	if c.SampleRatio <= 0 || c.SampleRatio > 1 {
		c.SampleRatio = 1
	}
	if c.Protocol == "" {
		c.Protocol = ProtocolGRPC
	}
	if c.ExportTimeout <= 0 {
		c.ExportTimeout = 10 * time.Second
	}
	if c.ServiceVersion == "" {
		c.ServiceVersion = config.GetBuildVersion()
	}
	if c.Environment == "" {
		c.Environment = string(config.GetEnvName())
	}
}

// ProvideConfig reads ConfigKey.
func ProvideConfig(helper config.ConfigHelper) (*Config, error) {
	var c Config
	if err := helper.UnmarshalKey(ConfigKey, &c); err != nil {
		return nil, err
	}
	c.ApplyDefaults()
	return &c, nil
}
