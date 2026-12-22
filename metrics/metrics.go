// Package metrics is a process's Prometheus metrics as one object, Registry:
// the metrics of the framework's servers and clients, those the application
// adds, and the handler that serves them all. See README.md.
package metrics

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"
	grpcprom "github.com/grpc-ecosystem/go-grpc-middleware/providers/prometheus"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Path is where httpserver serves the metrics.
const Path = "/metrics"

// ProvideSet provides the process's one *Registry. Add it to the
// application's wire set next to httpserver's and grpcserver's, which take
// the Registry.
var ProvideSet = wire.NewSet(New)

// Registry holds a process's metrics in a Prometheus registry of its own,
// not the global default one, so that two Registries (in tests, say) never
// share or clash.
//
// The framework records into it: grpcserver through GRPCServer, grpcx
// through grpcx.WithMetrics, httpserver through Gin, which also serves
// Handler at Path. The application extends it with Register, Factory or
// Registerer; whatever is added is served at the same Path.
type Registry struct {
	reg        *prometheus.Registry
	grpcServer *grpcprom.ServerMetrics
	grpcClient *grpcprom.ClientMetrics
	http       *httpMetrics
}

// New makes a Registry with the framework's collectors and the Go runtime
// and process collectors.
func New() *Registry {
	r := &Registry{
		reg:        prometheus.NewRegistry(),
		grpcServer: grpcprom.NewServerMetrics(grpcprom.WithServerHandlingTimeHistogram()),
		grpcClient: grpcprom.NewClientMetrics(grpcprom.WithClientHandlingTimeHistogram()),
		http:       newHTTPMetrics(),
	}
	r.reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		r.grpcServer, r.grpcClient, r.http,
	)
	return r
}

// Register adds collectors: an error if one clashes with a metric already
// there (prometheus.AlreadyRegisteredError holds the one registered first,
// to use instead).
func (r *Registry) Register(cs ...prometheus.Collector) error {
	for _, c := range cs {
		if err := r.reg.Register(c); err != nil {
			return err
		}
	}
	return nil
}

// MustRegister is Register that panics: for metrics made once at startup,
// where a clash is a bug.
func (r *Registry) MustRegister(cs ...prometheus.Collector) {
	r.reg.MustRegister(cs...)
}

// Factory makes metrics already registered here: Factory().NewCounterVec
// and the like, in one step.
func (r *Registry) Factory() promauto.Factory {
	return promauto.With(r.reg)
}

// Registerer is for libraries that register their own collectors when
// given a prometheus.Registerer.
func (r *Registry) Registerer() prometheus.Registerer { return r.reg }

// Gatherer reads the metrics as Prometheus does, for tests among others.
func (r *Registry) Gatherer() prometheus.Gatherer { return r.reg }

// Handler serves every metric in the Prometheus text format.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{Registry: r.reg})
}

// GRPCServer is the gRPC server metrics: their interceptors, and
// InitializeMetrics to show every method at zero before its first call.
func (r *Registry) GRPCServer() *grpcprom.ServerMetrics { return r.grpcServer }

// GRPCClient is the gRPC client metrics and their interceptors.
func (r *Registry) GRPCClient() *grpcprom.ClientMetrics { return r.grpcClient }

// Gin counts and times each request of a gin engine but those to Path
// (always: Prometheus's scrapes) and to the skipped paths (health checks,
// say).
func (r *Registry) Gin(skip ...string) gin.HandlerFunc {
	return r.http.middleware(skip)
}
