package router

import (
	"embed"
	"net/http"
	"strings"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/controller"
	"jiewai-api/middleware"
)

func SetWebRouter(router *gin.Engine, buildFS embed.FS) {
	const frontendDir = "web/build/jiewai"
	indexPageData, err := buildFS.ReadFile(frontendDir + "/index.html")
	hasFrontend := err == nil && len(indexPageData) > 0

	router.Use(gzip.Gzip(gzip.DefaultCompression))
	router.Use(middleware.GlobalWebRateLimit())
	router.Use(middleware.Cache())
	if hasFrontend {
		router.Use(static.Serve("/", common.EmbedFolder(buildFS, frontendDir)))
	} else {
		logger.SysError("embedded " + config.DefaultSystemName + " frontend is unavailable")
	}

	router.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.RequestURI, "/v1") || strings.HasPrefix(c.Request.RequestURI, "/api") {
			controller.RelayNotFound(c)
			return
		}
		if !middleware.IsOAuthPath(c.Request.URL.Path) {
			c.Header("Cache-Control", "no-cache")
		}
		if !hasFrontend {
			c.String(http.StatusServiceUnavailable, config.DefaultSystemName+" frontend assets are unavailable")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexPageData)
	})
}
