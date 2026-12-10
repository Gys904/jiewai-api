package middleware

import (
	"compress/gzip"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"jiewai-api/relay/relaymode"
)

func GzipDecodeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Content-Encoding") == "gzip" {
			gzipReader, err := gzip.NewReader(c.Request.Body)
			if err != nil {
				if relaymode.IsNativeGeneration(relaymode.GetByPath(c.Request.URL.Path)) {
					abortWithMessage(c, http.StatusBadRequest, "invalid gzip request body")
				} else {
					c.AbortWithStatus(http.StatusBadRequest)
				}
				return
			}
			defer gzipReader.Close()

			// Replace the request body with the decompressed data
			c.Request.Body = io.NopCloser(gzipReader)
		}

		// Continue processing the request
		c.Next()
	}
}
