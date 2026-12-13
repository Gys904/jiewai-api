package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestOAuthCallbackPrivacy(t *testing.T) {
	var output bytes.Buffer
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	server := gin.New()
	server.Use(Recovery())
	SetUpLogger(server)
	server.Use(Cache())
	server.Any("/oauth/google", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	server.Any("/api/oauth/github", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, test := range []struct{ method, path string }{
		{http.MethodGet, "/oauth/google"},
		{http.MethodPost, "/api/oauth/github"},
	} {
		output.Reset()
		response := httptest.NewRecorder()
		server.ServeHTTP(response, httptest.NewRequest(test.method, test.path+"?code=fixture-code&state=fixture-state", nil))
		if response.Code != http.StatusNoContent || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("callback response lacks privacy headers: HTTP %d", response.Code)
		}
		if !strings.HasSuffix(output.String(), test.method+" "+test.path+"\n") || strings.Contains(output.String(), "fixture-") {
			t.Fatal("access log must include the callback path without credential parameters")
		}
	}
}
