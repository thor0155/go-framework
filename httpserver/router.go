package httpserver

import (
	"net/http"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/requestid"
	ginzap "github.com/gin-contrib/zap"
	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/metrics"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type RouterRegistry interface {
	Register(router *gin.RouterGroup)
}

type RouterRegistries = []RouterRegistry

func ConvGinEngineToHandler(g *gin.Engine) http.Handler {
	return g
}

// NewGinRouter builds the engine: trusted proxies, metrics (when m is not
// nil), a span per request (package tracing; not for the probes and
// scrapes), recovery, security headers, request IDs, the request log (with
// the trace_id), CORS, the health endpoints, the metrics at metrics.Path
// (when m is not nil), then the application's routes.
func NewGinRouter(log *zap.Logger, cfg *HttpServerConfig, routerRegistries RouterRegistries, m *metrics.Registry) *gin.Engine {

	r := gin.New()
	// Without this gin trusts every proxy and X-Forwarded-For can fake the
	// client IP, which would defeat per-IP rate limits.
	if err := r.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		log.Error("invalid trusted proxies", zap.Error(err))
	}
	if m != nil {
		// outermost, so a request a recovery turned into a 500 counts as one
		r.Use(m.Gin(healthPaths...))
	}
	// when the process traces (package tracing), the span is named after the
	// route ("GET /api/game/v1/games/:code") and continues the trace of a
	// caller that sent a traceparent header. The router is made before
	// tracing is initialized, so the choice is made per request.
	traced := otelgin.Middleware("", otelgin.WithGinFilter(func(c *gin.Context) bool { return !quiet(c.Request.URL.Path) }))
	r.Use(func(c *gin.Context) {
		if tracing.Enabled() {
			traced(c)
			return
		}
		c.Next()
	})
	r.Use(gin.Recovery())
	r.Use(securityHeaders)
	r.Use(requestid.New())
	r.Use(ginzap.GinzapWithConfig(log, &ginzap.Config{
		TimeFormat: time.RFC3339,
		UTC:        false,
		SkipPaths:  quietPaths,
		Context: func(ctx *gin.Context) []zapcore.Field {
			var fields []zapcore.Field

			if len(ctx.Errors) > 0 {
				errors := make([]error, 0, len(ctx.Errors))
				for _, e := range ctx.Errors {
					errors = append(errors, e.Err)
				}
				fields = append(fields, zap.Errors("errors", errors))
			}
			fields = append(fields, tracing.LogFields(ctx.Request.Context())...)
			return append(fields, zap.String("request_id", requestid.Get(ctx)))
		},
	}))
	r.Use(ginzap.RecoveryWithZap(log, true))

	if cfg.Cors.Enabled {

		corscfg := cors.DefaultConfig()
		corscfg.AllowCredentials = cfg.Cors.AllowCredentials
		corscfg.AllowOrigins = cfg.Cors.AllowOrigins
		// Wildcard(*) will not work with Access-Control-Allow-Originand need to have a list of origin/domains as mentioned above.
		corscfg.AllowAllOrigins = len(corscfg.AllowOrigins) == 0

		corscfg.AddAllowHeaders("Authorization")
		if len(cfg.Cors.ExposeHeaders) > 0 {
			corscfg.AddExposeHeaders(cfg.Cors.ExposeHeaders...)
		}

		r.Use(cors.New(corscfg))
	}

	root := r.Group("/")
	registerHealth(root)
	if m != nil {
		root.GET(metrics.Path, gin.WrapH(m.Handler()))
	}
	for _, router := range routerRegistries {
		router.Register(root)
	}

	return r
}

func securityHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	c.Next()
}
