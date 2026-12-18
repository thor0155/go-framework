// Package grpcx holds gRPC conventions that match httpx's: error codes
// carried in a status (ToStatusError on the server, FromStatusError on the client), the
// shared internal token of service-to-service calls (as a server interceptor
// and as client credentials), server interceptors that turn returned errors
// into statuses, and Dial, a client connection with those conventions that
// closes with the lifecycle.
package grpcx
