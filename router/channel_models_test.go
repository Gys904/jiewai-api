package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/model"
)

func TestFetchChannelModelsRequiresAdminAndJSON(t *testing.T) {
	var upstreamCalls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamCalls, 1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
	}))
	t.Cleanup(upstream.Close)
	oldClient, oldRedis := client.HTTPClient, common.RedisEnabled
	client.HTTPClient, common.RedisEnabled = upstream.Client(), false
	t.Cleanup(func() { client.HTTPClient, common.RedisEnabled = oldClient, oldRedis })

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-session-secret"))))
	engine.Use(func(c *gin.Context) {
		username := c.Request.Header.Get("X-Test-User")
		if username == "" {
			return
		}
		role := model.RoleCommonUser
		if username == "admin" {
			role = model.RoleAdminUser
		}
		session := sessions.Default(c)
		session.Set("username", username)
		session.Set("role", role)
		session.Set("id", 50981)
		session.Set("status", model.UserStatusEnabled)
	})
	SetApiRouter(engine)

	jsonType := []string{"application/json"}
	body := fmt.Sprintf(`{"type":1,"base_url":%q,"key":"fixture-key"}`, upstream.URL)
	for _, tc := range []struct {
		name, user   string
		contentTypes []string
		status       int
		success      bool
	}{
		{name: "unauthenticated", contentTypes: jsonType, status: http.StatusUnauthorized},
		{name: "member", user: "member", contentTypes: jsonType, status: http.StatusOK},
		{name: "missing type", user: "admin", status: http.StatusUnsupportedMediaType},
		{name: "plain text", user: "admin", contentTypes: []string{"text/plain; charset=UTF-8"}, status: http.StatusUnsupportedMediaType},
		{name: "urlencoded form", user: "admin", contentTypes: []string{"application/x-www-form-urlencoded"}, status: http.StatusUnsupportedMediaType},
		{name: "multipart form", user: "admin", contentTypes: []string{"multipart/form-data; boundary=fixture"}, status: http.StatusUnsupportedMediaType},
		{name: "malformed type", user: "admin", contentTypes: []string{"application/json; charset"}, status: http.StatusUnsupportedMediaType},
		{name: "ambiguous types", user: "admin", contentTypes: []string{"application/json", "text/plain"}, status: http.StatusUnsupportedMediaType},
		{name: "admin JSON", user: "admin", contentTypes: jsonType, status: http.StatusOK, success: true},
		{name: "admin JSON with charset", user: "admin", contentTypes: []string{"application/json; charset=utf-8"}, status: http.StatusOK, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCalls := atomic.LoadInt32(&upstreamCalls)
			if tc.success {
				wantCalls++
			}
			req := httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", strings.NewReader(body))
			req.Header.Set("X-Test-User", tc.user)
			for _, contentType := range tc.contentTypes {
				req.Header.Add("Content-Type", contentType)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)

			var result struct {
				Success bool     `json:"success"`
				Message string   `json:"message"`
				Data    []string `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != tc.status || result.Success != tc.success {
				t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body)
			}
			if tc.status == http.StatusUnsupportedMediaType && result.Message != "请求参数无效。" {
				t.Fatalf("unexpected media-type error %q", result.Message)
			}
			if tc.success && (len(result.Data) != 1 || result.Data[0] != "fixture-model") {
				t.Fatalf("unexpected model list %v", result.Data)
			}
			if got := atomic.LoadInt32(&upstreamCalls); got != wantCalls {
				t.Fatalf("mock server received %d requests, want %d", got, wantCalls)
			}
		})
	}
}
