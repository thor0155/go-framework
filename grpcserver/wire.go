package grpcserver

import "github.com/google/wire"

// ProvideSet builds the server from ServiceRegistries and Interceptors,
// which the application provides.
var ProvideSet = wire.NewSet(
	ProvideGrpcServerConfig,
	New,
)
