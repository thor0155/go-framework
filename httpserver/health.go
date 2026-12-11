package httpserver

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// healthPaths are the Kubernetes probe endpoints every server exposes. The
// request logger skips them.
var healthPaths = []string{"/healthz", "/readyz", "/livez"}

func registerHealth(rg *gin.RouterGroup) {
	rg.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	rg.GET("/readyz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ready"}) })
	rg.GET("/livez", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "alive"}) })
}
