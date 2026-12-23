package tracing

import (
	"context"

	"google.golang.org/grpc/stats"
)

// StatsHandler hands each connection and call to h only while Enabled. gRPC
// servers and clients are made before the lifecycle initializes tracing, so
// they cannot choose then whether to install OpenTelemetry's handler; the
// choice is made per call instead, which costs one atomic load when tracing
// is off.
func StatsHandler(h stats.Handler) stats.Handler { return gatedStats{h} }

type gatedStats struct{ h stats.Handler }

func (g gatedStats) TagRPC(ctx context.Context, info *stats.RPCTagInfo) context.Context {
	if !Enabled() {
		return ctx
	}
	return g.h.TagRPC(ctx, info)
}

func (g gatedStats) HandleRPC(ctx context.Context, s stats.RPCStats) {
	if Enabled() {
		g.h.HandleRPC(ctx, s)
	}
}

func (g gatedStats) TagConn(ctx context.Context, info *stats.ConnTagInfo) context.Context {
	if !Enabled() {
		return ctx
	}
	return g.h.TagConn(ctx, info)
}

func (g gatedStats) HandleConn(ctx context.Context, s stats.ConnStats) {
	if Enabled() {
		g.h.HandleConn(ctx, s)
	}
}
