package httpserver

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/metrics"
)

// healthPaths are the Kubernetes probe endpoints every server exposes. The
// request logger skips them.
var healthPaths = []string{"/healthz", "/readyz", "/livez"}

// quietPaths are not logged: the probes and the scrapes,
// which come every few seconds.
var quietPaths = append([]string{metrics.Path}, healthPaths...)

// quiet reports whether path is one of quietPaths: they get no span either.
func quiet(path string) bool {
	for _, p := range quietPaths {
		if p == path {
			return true
		}
	}
	return false
}

func registerHealth(rg *gin.RouterGroup) {
	rg.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	rg.GET("/readyz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ready"}) })
	rg.GET("/livez", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "alive"}) })
}
