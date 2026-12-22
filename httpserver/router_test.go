package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/metrics"
	"go.uber.org/zap/zaptest"
)

type members struct{}

func (members) Register(r *gin.RouterGroup) {
	r.GET("/members/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/boom", func(*gin.Context) { panic("boom") })
}

// requests is m's http_requests_total with these labels.
func requests(t *testing.T, m *metrics.Registry, method, route, code string) float64 {
	t.Helper()
	families, err := m.Gatherer().Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != "http_requests_total" {
			continue
		}
		for _, s := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range s.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["method"] == method && labels["route"] == route && labels["code"] == code {
				return s.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestMetrics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := metrics.New()
	r := NewGinRouter(zaptest.NewLogger(t), &HttpServerConfig{}, RouterRegistries{members{}}, m)
	serve := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	type count struct{ method, route, code string }
	counted := []count{
		{"GET", "/members/:id", "200"},
		{"GET", "unmatched", "404"},
		{"GET", "/boom", "500"},
		{"OTHER", "unmatched", "404"},
		{"GET", "/healthz", "200"},
		{"GET", "/metrics", "200"},
	}
	before := map[count]float64{}
	for _, c := range counted {
		before[c] = requests(t, m, c.method, c.route, c.code)
	}

	serve("GET", "/members/1")
	serve("GET", "/members/2")
	serve("GET", "/no/such/path")
	serve("GET", "/boom")
	serve("BREW", "/pot")
	serve("GET", "/healthz")

	w := serve("GET", "/metrics")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "http_request_duration_seconds")

	want := map[count]float64{
		{"GET", "/members/:id", "200"}: 2, // by route: one series for every ID
		{"GET", "unmatched", "404"}:    1,
		{"GET", "/boom", "500"}:        1, // the recovery's 500
		{"OTHER", "unmatched", "404"}:  1, // an invented method makes no series
		{"GET", "/healthz", "200"}:     0, // probes and scrapes are not counted
		{"GET", "/metrics", "200"}:     0,
	}
	for c, n := range want {
		assert.Equal(t, before[c]+n, requests(t, m, c.method, c.route, c.code), "%v", c)
	}
}

func TestWithoutMetrics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewGinRouter(zaptest.NewLogger(t), &HttpServerConfig{}, RouterRegistries{members{}}, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/members/1", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", metrics.Path, nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
