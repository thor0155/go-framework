package httpx

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/authx"
	"github.com/thor0155/go-framework/internal/testenv"
)

var (
	redisEnv testenv.Redis
	prefixes atomic.Int64 // gives each test its own counters
)

func TestMain(m *testing.M) {
	code := m.Run()
	redisEnv.Stop()
	os.Exit(code)
}

func newLimiter(t *testing.T) *RateLimiter {
	c := redisEnv.Client(t)
	return NewRateLimiter(func() redis.UniversalClient { return c }, fmt.Sprintf("test%d:", prefixes.Add(1)))
}

// hit sends one request from ip, as subject when not empty, and returns the status.
func hit(r *gin.Engine, ip, subject string) int {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = ip + ":1234"
	if subject != "" {
		req.Header.Set("X-Subject", subject)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func router(handlers ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/", append(handlers, func(c *gin.Context) { c.Status(http.StatusOK) })...)
	return r
}

// fakeAuth sets claims from X-Subject, standing in for RequireAuth.
func fakeAuth(c *gin.Context) {
	if s := c.GetHeader("X-Subject"); s != "" {
		SetClaims(c, &authx.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: s}})
	}
}

func expectCodes(t *testing.T, got []int, want ...int) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("statuses %v, want %v", got, want)
	}
}

var perMinute = Limit{Max: 2, Window: time.Minute}

func TestByIP(t *testing.T) {
	r := router(newLimiter(t).ByIP("login", perMinute))
	expectCodes(t, []int{hit(r, "10.0.0.1", ""), hit(r, "10.0.0.1", ""), hit(r, "10.0.0.1", ""), hit(r, "10.0.0.2", "")},
		200, 200, 429, 200)
}

func TestBySubject(t *testing.T) {
	r := router(fakeAuth, newLimiter(t).BySubject("me", perMinute))
	expectCodes(t, []int{hit(r, "10.0.0.1", "1"), hit(r, "10.0.0.2", "1"), hit(r, "10.0.0.3", "1"), hit(r, "10.0.0.1", "2"), hit(r, "10.0.0.1", "")},
		200, 200, 429, 200, 401)
}

func TestScaled(t *testing.T) {
	l := newLimiter(t)
	r := router(l.Scaled(2).ByIP("login", perMinute))
	var got []int
	for range 5 {
		got = append(got, hit(r, "10.0.0.1", ""))
	}
	expectCodes(t, got, 200, 200, 200, 200, 429)

	// below 1 counts as 1, and scaling shares the counters
	if l.Scaled(0).scale != 1 {
		t.Fatal("Scaled(0) must count as 1")
	}
	if hit(router(l.ByIP("login", perMinute)), "10.0.0.1", "") != 429 {
		t.Fatal("scaled and unscaled limiters must share counters")
	}
}

func TestLimitWindowExpires(t *testing.T) {
	r := router(newLimiter(t).ByIP("burst", Limit{Max: 1, Window: 500 * time.Millisecond}))
	// align to the start of a window so both hits land in the same one
	time.Sleep(time.Duration(500-time.Now().UnixMilli()%500) * time.Millisecond)
	expectCodes(t, []int{hit(r, "10.0.0.9", ""), hit(r, "10.0.0.9", "")}, 200, 429)
	time.Sleep(600 * time.Millisecond)
	expectCodes(t, []int{hit(r, "10.0.0.9", "")}, 200)
}
