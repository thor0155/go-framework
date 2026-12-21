package httpserver

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/metrics"
)

// healthPaths are the Kubernetes probe endpoints every server exposes. The
// request logger skips them.
var healthPaths = []string{"/healthz", "/readyz", "/livez"}

// quietPaths are neither logged nor counted: the probes and the scrapes,
// which come every few seconds.
var quietPaths = append([]string{metrics.Path}, healthPaths...)

func registerHealth(rg *gin.RouterGroup) {
	rg.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	rg.GET("/readyz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ready"}) })
	rg.GET("/livez", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "alive"}) })
}
