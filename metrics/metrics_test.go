package metrics_test

import (
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/metrics"
)

// bets is what an application's own metrics look like: a struct of its
// collectors, made from the Registry, with methods in the domain's words.
type bets struct {
	placed *prometheus.CounterVec
}

func newBets(m *metrics.Registry) *bets {
	return &bets{placed: m.Factory().NewCounterVec(prometheus.CounterOpts{
		Name: "slot_bets_total",
		Help: "Bets placed, by game.",
	}, []string{"game"})}
}

func (b *bets) Placed(game string) { b.placed.WithLabelValues(game).Inc() }

func scrape(t *testing.T, m *metrics.Registry) string {
	t.Helper()
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest("GET", metrics.Path, nil))
	require.Equal(t, 200, w.Code)
	return w.Body.String()
}

func TestBuiltIn(t *testing.T) {
	body := scrape(t, metrics.New())
	for _, name := range []string{"go_goroutines", "process_cpu_seconds_total"} {
		assert.Contains(t, body, name)
	}
}

func TestExtend(t *testing.T) {
	m := metrics.New()

	t.Run("factory", func(t *testing.T) {
		b := newBets(m)
		b.Placed("lucky7")
		assert.Contains(t, scrape(t, m), `slot_bets_total{game="lucky7"} 1`)
	})

	t.Run("register", func(t *testing.T) {
		queue := prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "outbox_pending", Help: "Rows waiting."},
			func() float64 { return 3 }) // read at every scrape
		require.NoError(t, m.Register(queue))
		assert.Contains(t, scrape(t, m), "outbox_pending 3")
	})

	t.Run("a clash is an error, with the metric already there", func(t *testing.T) {
		again := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "slot_bets_total", Help: "Bets placed, by game."}, []string{"game"})
		err := m.Register(again)
		var are prometheus.AlreadyRegisteredError
		require.ErrorAs(t, err, &are)
		assert.NotSame(t, again, are.ExistingCollector)
	})

	t.Run("registries are apart", func(t *testing.T) {
		other := metrics.New()
		newBets(other) // no clash with m's
		assert.NotContains(t, scrape(t, other), `game="lucky7"`)
	})
}
