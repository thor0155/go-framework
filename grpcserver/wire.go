package grpcserver

import "github.com/google/wire"

// ProvideSet builds the server from ServiceRegistries and Interceptors,
// which the application provides, and the *metrics.Registry of
// metrics.ProvideSet.
var ProvideSet = wire.NewSet(
	ProvideGrpcServerConfig,
	New,
)
