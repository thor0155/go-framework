// Package grpcserver runs a gRPC server as a lifecycle server: configuration
// (address, message size, connection age, reflection), service registration
// through ServiceRegistry, the standard health service, default interceptors
// (metrics, logging, panic recovery, errors to statuses, protovalidate) followed by
// the application's own, and graceful shutdown.
package grpcserver
