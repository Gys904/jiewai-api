package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"jiewai-api/controller"
	"jiewai-api/middleware"
	"jiewai-api/relay/relaymode"
)

// SetChatRouter must run before the API/web gzip and relay CORS middleware.
func SetChatRouter(router *gin.Engine) {
	chat := router.Group("", webChatHeaders, middleware.WebChatDeadline, middleware.GlobalAPIRateLimit(), middleware.WebChatAuth)
	chat.GET(relaymode.WebChatModelsPath, controller.ListWebChatModels)
	chat.POST(relaymode.WebChatCompletionsPath, middleware.WebChatRequest,
		middleware.RelayLog(), middleware.RelayPanicRecover(), middleware.Distribute(), controller.Relay)

	// Gin's automatic trailing-slash redirect runs before middleware, so
	// register these two near-misses explicitly. This leaves /v1 unchanged.
	router.GET(relaymode.WebChatModelsPath+"/", webChatNotFound)
	router.POST(relaymode.WebChatCompletionsPath+"/", webChatNotFound)

	// NoRoute and NoMethod inherit engine middleware. Stop any other chat
	// path or method (including preflight) before CORS or the web fallback.
	router.Use(func(c *gin.Context) {
		if relaymode.IsWebChatPath(c.Request.URL.Path) {
			webChatNotFound(c)
			return
		}
		c.Next()
	})
}

func webChatHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
}

func webChatNotFound(c *gin.Context) {
	webChatHeaders(c)
	c.AbortWithStatus(http.StatusNotFound)
}
