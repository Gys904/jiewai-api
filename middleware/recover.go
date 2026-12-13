package middleware

import (
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/common/render"
	"jiewai-api/relay/relaymode"
)

func RelayPanicRecover() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if err := recover(); err != nil {
				ctx := c.Request.Context()
				if c.GetBool(ctxkey.WebChat) {
					logger.Error(ctx, "unexpected error relaying web chat")
					failure := gin.H{"error": gin.H{"type": "jiewai_api_error", "code": "web_chat_failed", "message": "站内聊天暂时不可用，请稍后重试。"}}
					if c.Writer.Written() {
						_ = render.ObjectData(c, failure)
						c.Abort()
					} else {
						c.Writer.Header().Del("Transfer-Encoding")
						c.Header("Content-Type", "application/json; charset=utf-8")
						c.AbortWithStatusJSON(http.StatusInternalServerError, failure)
					}
					return
				}
				mode := relaymode.GetByPath(c.Request.URL.Path)
				native := relaymode.IsNativeGeneration(mode)
				panicMessage := fmt.Sprint(err)
				if native {
					panicMessage = render.RedactNativeCredentials(c, panicMessage)
				}
				logger.Errorf(ctx, "panic detected: %s", panicMessage)
				logger.Errorf(ctx, "stacktrace from panic: %s", debug.Stack())
				logger.Errorf(ctx, "request: %s %s", c.Request.Method, c.Request.URL.Path)
				const message = "Internal server error. Contact the site administrator with the request ID."
				if native {
					render.NativeError(c, mode, http.StatusInternalServerError, message)
					c.Abort()
					return
				}
				body, _ := common.GetRequestBody(c)
				logger.Errorf(ctx, "request body: %s", body)
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": gin.H{
						"message": message,
						"type":    "jiewai_api_panic",
					},
				})
				c.Abort()
			}
		}()
		c.Next()
	}
}
