package router

import (
	"embed"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/middleware"
)

func TestOAuthProviderRoutes(t *testing.T) {
	engine := gin.New()
	SetApiRouter(engine)
	want := map[string]bool{
		"POST /api/oauth/github/start": false,
		"POST /api/oauth/github":       false,
		"POST /api/oauth/google/start": false,
		"POST /api/oauth/google":       false,
		"GET /api/oauth/email/bind":    false,
	}
	for _, route := range engine.Routes() {
		if !middleware.IsOAuthPath(route.Path) {
			continue
		}
		key := route.Method + " " + route.Path
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected OAuth route %s", key)
		}
		want[key] = true
	}
	for key, found := range want {
		if !found {
			t.Errorf("missing OAuth route %s", key)
		}
	}
}

func TestOAuthCallbacksDoNotFollowFrontendRedirect(t *testing.T) {
	master := config.IsMasterNode
	config.IsMasterNode = false
	t.Cleanup(func() { config.IsMasterNode = master })
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.example.test")

	engine := gin.New()
	engine.Use(middleware.Recovery())
	SetRouter(engine, embed.FS{})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/oauth/google?code=fixture-code&state=fixture-state", nil))
	if response.Code != http.StatusNotFound || response.Header().Get("Location") != "" {
		t.Fatalf("OAuth callback returned HTTP %d with a cross-origin forwarding rule", response.Code)
	}
}
