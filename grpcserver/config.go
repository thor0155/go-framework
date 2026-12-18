package grpcserver

import (
	"time"

	"github.com/thor0155/go-framework/config"
)

type GrpcServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
	// Reflection serves the reflection service, for grpcurl and other
	// tools. Off unless set: it describes every service.
	Reflection bool `mapstructure:"reflection"`
	// MaxRecvMsgSize caps a received message, in bytes; 0 keeps gRPC's
	// default (4 MiB).
	MaxRecvMsgSize int `mapstructure:"maxRecvMsgSize"`
	// MaxConnectionAge closes a client connection after this long (calls in
	// flight get MaxConnectionAgeGrace to finish), so clients connect again
	// and spread over the pods behind a Kubernetes Service; 0 means 30m.
	MaxConnectionAge      time.Duration `mapstructure:"maxConnectionAge"`
	MaxConnectionAgeGrace time.Duration `mapstructure:"maxConnectionAgeGrace"`
}

func ProvideGrpcServerConfig(helper config.ConfigHelper) (*GrpcServerConfig, error) {
	var r GrpcServerConfig
	err := helper.UnmarshalKey("servers.grpc-server", &r)
	return &r, err
}
