// Package metrics holds the Prometheus metrics the framework's servers and
// clients record, in the default registry, and the handler that serves them.
//
//   - gRPC servers (grpcserver): grpc_server_started_total,
//     grpc_server_handled_total{grpc_type,grpc_service,grpc_method,grpc_code},
//     grpc_server_handling_seconds (go-grpc-middleware's provider)
//   - gRPC clients (grpcx.Dial): the same as grpc_client_*
//   - HTTP servers (httpserver): http_requests_total{method,route,code} and
//     http_request_duration_seconds{method,route}, where route is gin's route
//     pattern (/members/:id), so IDs do not make new series
//
// along with the Go runtime and process metrics of the default registry.
package metrics

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	grpcprom "github.com/grpc-ecosystem/go-grpc-middleware/providers/prometheus"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Path is where httpserver serves the metrics.
const Path = "/metrics"

// Unmatched is the route of a request no route matched, so that scanners
// probing random paths add one series, not one a path.
const Unmatched = "unmatched"

var (
	once         sync.Once
	grpcServer   *grpcprom.ServerMetrics
	grpcClient   *grpcprom.ClientMetrics
	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
)

// register creates the collectors and registers them once, however many
// servers and clients a process (or a test) builds.
func register() {
	once.Do(func() {
		grpcServer = grpcprom.NewServerMetrics(grpcprom.WithServerHandlingTimeHistogram())
		grpcClient = grpcprom.NewClientMetrics(grpcprom.WithClientHandlingTimeHistogram())
		httpRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "HTTP requests handled, by method, route and status code.",
		}, []string{"method", "route", "code"})
		httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Time to handle an HTTP request, by method and route (WebSocket upgrades not included).",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"})
		prometheus.MustRegister(grpcServer, grpcClient, httpRequests, httpDuration)
	})
}

// GRPCServer is the gRPC server metrics: its interceptors, and
// InitializeMetrics to show every method at zero before its first call.
func GRPCServer() *grpcprom.ServerMetrics {
	register()
	return grpcServer
}

// GRPCClient is the gRPC client metrics and their interceptors.
func GRPCClient() *grpcprom.ClientMetrics {
	register()
	return grpcClient
}

// Handler serves the default registry in the Prometheus text format.
func Handler() http.Handler {
	register()
	return promhttp.Handler()
}

// methods are the HTTP methods kept as they are; any other is "OTHER", so a
// client cannot make new series by inventing methods.
var methods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodPatch: true, http.MethodDelete: true, http.MethodOptions: true,
}

// Gin counts and times each request but those to the skipped paths (health
// checks, the metrics themselves). A WebSocket upgrade is counted, but not
// timed: it lasts as long as the connection.
func Gin(skip ...string) gin.HandlerFunc {
	register()
	skipped := make(map[string]bool, len(skip))
	for _, p := range skip {
		skipped[p] = true
	}
	return func(c *gin.Context) {
		if skipped[c.Request.URL.Path] {
			c.Next()
			return
		}
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = Unmatched
		}
		method := c.Request.Method
		if !methods[method] {
			method = "OTHER"
		}
		httpRequests.WithLabelValues(method, route, strconv.Itoa(c.Writer.Status())).Inc()
		if c.GetHeader("Upgrade") == "" {
			httpDuration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
		}
	}
}
