package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

// Unmatched is the route of a request no route matched, so that scanners
// probing random paths add one series, not one a path.
const Unmatched = "unmatched"

// methods are the HTTP methods kept as they are; any other is "OTHER", so a
// client cannot make new series by inventing methods.
var methods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodPatch: true, http.MethodDelete: true, http.MethodOptions: true,
}

// sizeBuckets are for bodies, in bytes: 100 B to 10 MB.
var sizeBuckets = prometheus.ExponentialBuckets(100, 10, 6)

// httpMetrics are the HTTP server's metrics, one prometheus.Collector, as
// grpcprom's are. They answer what grpcprom's do: started and handled
// (in progress is the difference), time, and, as an HTTP request is one
// message each way, the size of those messages.
type httpMetrics struct {
	started  *prometheus.CounterVec
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	reqSize  *prometheus.HistogramVec
	respSize *prometheus.HistogramVec
}

var _ prometheus.Collector = (*httpMetrics)(nil)

func newHTTPMetrics() *httpMetrics {
	return &httpMetrics{
		started: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_started_total",
			Help: "HTTP requests started, by method and route.",
		}, []string{"method", "route"}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "HTTP requests handled, by method, route and status code.",
		}, []string{"method", "route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Time to handle an HTTP request, by method and route (WebSocket upgrades not included).",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		reqSize: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_size_bytes",
			Help:    "Size of an HTTP request's body, by method and route (requests of unknown length not included).",
			Buckets: sizeBuckets,
		}, []string{"method", "route"}),
		respSize: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_response_size_bytes",
			Help:    "Size of an HTTP response's body, by method and route (WebSocket upgrades not included).",
			Buckets: sizeBuckets,
		}, []string{"method", "route"}),
	}
}

func (m *httpMetrics) Describe(ch chan<- *prometheus.Desc) {
	m.started.Describe(ch)
	m.requests.Describe(ch)
	m.duration.Describe(ch)
	m.reqSize.Describe(ch)
	m.respSize.Describe(ch)
}

func (m *httpMetrics) Collect(ch chan<- prometheus.Metric) {
	m.started.Collect(ch)
	m.requests.Collect(ch)
	m.duration.Collect(ch)
	m.reqSize.Collect(ch)
	m.respSize.Collect(ch)
}

// middleware counts, times and sizes each request but those to Path, the
// scrapes, and to the skipped paths. The route is gin's pattern (/members/:id), so IDs make no series;
// gin has matched it before the middleware runs, so a request counts as
// started under the route it ends with. A WebSocket upgrade is counted, as
// in progress until its connection ends, but not timed or sized.
func (m *httpMetrics) middleware(skip []string) gin.HandlerFunc {
	skipped := map[string]bool{Path: true}
	for _, p := range skip {
		skipped[p] = true
	}
	return func(c *gin.Context) {
		if skipped[c.Request.URL.Path] {
			c.Next()
			return
		}
		route := c.FullPath()
		if route == "" {
			route = Unmatched
		}
		method := c.Request.Method
		if !methods[method] {
			method = "OTHER"
		}
		m.started.WithLabelValues(method, route).Inc()
		if n := c.Request.ContentLength; n >= 0 {
			m.reqSize.WithLabelValues(method, route).Observe(float64(n))
		}
		start := time.Now()
		c.Next()
		m.requests.WithLabelValues(method, route, strconv.Itoa(c.Writer.Status())).Inc()
		if c.GetHeader("Upgrade") == "" {
			m.duration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
			m.respSize.WithLabelValues(method, route).Observe(float64(max(c.Writer.Size(), 0)))
		}
	}
}
