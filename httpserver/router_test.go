package httpserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/metrics"
	"go.uber.org/zap/zaptest"
)

type members struct {
	release chan struct{} // /slow answers when it is closed
}

func (r members) Register(g *gin.RouterGroup) {
	g.GET("/members/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	g.GET("/boom", func(*gin.Context) { panic("boom") })
	g.POST("/echo", func(c *gin.Context) {
		body, _ := io.ReadAll(c.Request.Body)
		c.Data(http.StatusOK, "text/plain", append(body, body...)) // twice the request
	})
	g.GET("/slow", func(c *gin.Context) {
		<-r.release
		c.Status(http.StatusOK)
	})
}

// series reads m's series of family name whose labels include want: a
// counter's value, or a histogram's count and sum.
func series(t *testing.T, m *metrics.Registry, name string, want map[string]string) (value, count, sum float64) {
	t.Helper()
	families, err := m.Gatherer().Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	next:
		for _, s := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range s.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			for k, v := range want {
				if labels[k] != v {
					continue next
				}
			}
			value += s.GetCounter().GetValue()
			count += float64(s.GetHistogram().GetSampleCount())
			sum += s.GetHistogram().GetSampleSum()
		}
	}
	return value, count, sum
}

// requests is m's http_requests_total with these labels.
func requests(t *testing.T, m *metrics.Registry, method, route, code string) float64 {
	t.Helper()
	v, _, _ := series(t, m, "http_requests_total", map[string]string{"method": method, "route": route, "code": code})
	return v
}

func TestMetrics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := metrics.New()
	r := NewGinRouter(zaptest.NewLogger(t), &HttpServerConfig{}, RouterRegistries{members{release: make(chan struct{})}}, m, nil)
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
	r := NewGinRouter(zaptest.NewLogger(t), &HttpServerConfig{}, RouterRegistries{members{release: make(chan struct{})}}, nil, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/members/1", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", metrics.Path, nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestMetricsStartedAndSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := metrics.New()
	reg := members{release: make(chan struct{})}
	r := NewGinRouter(zaptest.NewLogger(t), &HttpServerConfig{}, RouterRegistries{reg}, m, nil)
	slow := map[string]string{"method": "GET", "route": "/slow"}
	inProgress := func() float64 {
		started, _, _ := series(t, m, "http_requests_started_total", slow)
		handled, _, _ := series(t, m, "http_requests_total", slow)
		return started - handled
	}

	t.Run("in progress is started minus handled", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/slow", nil))
		}()
		assert.Eventually(t, func() bool { return inProgress() == 1 }, time.Second, 5*time.Millisecond)
		close(reg.release)
		<-done
		assert.Equal(t, 0.0, inProgress())
	})

	t.Run("body sizes", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/echo", strings.NewReader("hello")))
		require.Equal(t, http.StatusOK, w.Code)
		echo := map[string]string{"method": "POST", "route": "/echo"}
		_, n, size := series(t, m, "http_request_size_bytes", echo)
		assert.Equal(t, 1.0, n)
		assert.Equal(t, 5.0, size)
		_, n, size = series(t, m, "http_response_size_bytes", echo)
		assert.Equal(t, 1.0, n)
		assert.Equal(t, 10.0, size)
	})
}
