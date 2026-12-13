package middleware

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/relay/relaymode"
)

func IsOAuthPath(path string) bool {
	return strings.HasPrefix(path, "/oauth/") || strings.HasPrefix(path, "/api/oauth/")
}

func Recovery() gin.HandlerFunc {
	regular := gin.Recovery()
	// The default recovery may dump a sensitive URL and cookies.
	private := gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) {
		logger.Error(c.Request.Context(), "unexpected error in private request")
		c.AbortWithStatus(http.StatusInternalServerError)
	})
	return func(c *gin.Context) {
		if IsOAuthPath(c.Request.URL.Path) || relaymode.IsWebChatPath(c.Request.URL.Path) {
			c.Header("Cache-Control", "no-store")
			c.Header("Referrer-Policy", "no-referrer")
			private(c)
			return
		}
		regular(c)
	}
}

func SetUpLogger(server *gin.Engine) {
	server.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		var requestID string
		if param.Keys != nil {
			requestID = param.Keys[helper.RequestIdKey].(string)
		}
		return fmt.Sprintf("[GIN] %s | %s | %3d | %13v | %15s | %7s %s\n",
			param.TimeStamp.Format("2006/01/02 - 15:04:05"),
			requestID,
			param.StatusCode,
			param.Latency,
			param.ClientIP,
			param.Method,
			accessLogPath(param.Request.URL),
		)
	}))
}

func accessLogPath(u *url.URL) string {
	if u.RawQuery == "" || IsOAuthPath(u.Path) || relaymode.IsWebChatPath(u.Path) {
		return u.Path
	}

	// Filter only the logged query without changing the request or re-encoding other values.
	parts := strings.Split(u.RawQuery, "&")
	kept := parts[:0]
	for _, part := range parts {
		key, _, _ := strings.Cut(part, "=")
		key, err := url.QueryUnescape(key)
		if err == nil && (strings.EqualFold(key, "turnstile") || strings.EqualFold(key, turnstileTokenHeader)) {
			continue
		}
		kept = append(kept, part)
	}
	if query := strings.Join(kept, "&"); query != "" {
		return u.Path + "?" + query
	}
	return u.Path
}
