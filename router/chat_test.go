package router

import (
	"embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common/blacklist"
	"jiewai-api/common/config"
	"jiewai-api/model"
	"jiewai-api/relay/relaymode"
)

func TestWebChatRoutesDoNotFallThroughToCORSOrFrontend(t *testing.T) {
	master := config.IsMasterNode
	config.IsMasterNode = false
	t.Cleanup(func() { config.IsMasterNode = master })
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.example.test")
	engine := gin.New()
	SetRouter(engine, embed.FS{})

	for _, tc := range []struct{ method, path string }{
		{http.MethodOptions, relaymode.WebChatCompletionsPath},
		{http.MethodOptions, relaymode.WebChatModelsPath},
		{http.MethodOptions, "/api/chat/unknown"},
		{http.MethodGet, "/api/chat"},
		{http.MethodGet, "/api/chat/"},
		{http.MethodGet, "/api/chat/unknown"},
		{http.MethodGet, relaymode.WebChatModelsPath + "/"},
		{http.MethodPost, relaymode.WebChatCompletionsPath + "/"},
		{http.MethodGet, relaymode.WebChatCompletionsPath},
		{http.MethodPost, relaymode.WebChatModelsPath},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Origin", "https://foreign.example.test")
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		req.Header.Set("X-Forwarded-Prefix", "//foreign.example.test")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s %s fell through: HTTP %d %v", tc.method, tc.path, w.Code, w.Header())
		}
	}

	req := httptest.NewRequest(http.MethodOptions, "/v1/chat/completions", nil)
	req.Header.Set("Origin", "https://foreign.example.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("public relay preflight changed: HTTP %d %v", w.Code, w.Header())
	}
}

func TestWebChatRoutesRequireSignedCurrentAccountAndSavedOrigin(t *testing.T) {
	const origin = "https://webchat.example.test"
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "browser-chat.sqlite")), &gorm.Config{})
	if err != nil && strings.Contains(err.Error(), "go-sqlite3 requires cgo") {
		t.Skip("SQLite tests require CGO")
	}
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	oldDB, oldAddress, oldLimit := model.DB, config.ServerAddress, config.GlobalApiRateLimitNum
	model.DB, config.ServerAddress, config.GlobalApiRateLimitNum = db, origin, 0
	t.Cleanup(func() {
		model.DB, config.ServerAddress, config.GlobalApiRateLimitNum = oldDB, oldAddress, oldLimit
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&model.User{}, &model.Option{}, &model.Ability{}); err != nil {
		t.Fatal(err)
	}
	user := model.User{Id: 62833, Username: "webchat", Group: "fixture-group", Status: model.UserStatusEnabled}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { blacklist.UnbanUser(user.Id) })

	var fixtureID any
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("isolated-webchat-route-test-cookie"))))
	engine.GET("/fixture/sign", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", fixtureID)
		session.Set("status", model.UserStatusEnabled) // may be stale
		session.Set("group", "ignored-cookie-group")
		if err := session.Save(); err != nil {
			t.Error(err)
		}
		c.Status(http.StatusNoContent)
	})
	SetRouter(engine, embed.FS{})
	signedCookie := func(id any) *http.Cookie {
		t.Helper()
		fixtureID = id
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fixture/sign", nil))
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("fixture produced no signed session")
		}
		return cookies[0]
	}
	cookie := signedCookie(user.Id)
	tampered := *cookie
	tampered.Value = "tampered" + cookie.Value

	call := func(method, path string, session *http.Cookie, headers http.Header, status int) *httptest.ResponseRecorder {
		t.Helper()
		// The body intentionally fails validation. A 400 on POST with a valid
		// origin demonstrates admission without invoking a model provider.
		req := httptest.NewRequest(method, path, strings.NewReader(`{"model":"fixture","messages":[]}`))
		req.Header = headers.Clone()
		if req.Header == nil {
			req.Header = make(http.Header)
		}
		if host := req.Header.Get("Host"); host != "" {
			req.Host = host
			req.Header.Del("Host")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" ||
			w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s %s returned HTTP %d %v: %s; want %d", method, path, w.Code, w.Header(), w.Body, status)
		}
		return w
	}

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, relaymode.WebChatModelsPath},
		{http.MethodPost, relaymode.WebChatCompletionsPath},
	} {
		for _, key := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"} {
			call(route.method, route.path, nil, http.Header{key: {"fixture-api-key"}}, http.StatusUnauthorized)
			call(route.method, route.path, cookie, http.Header{key: {"fixture-api-key"}}, http.StatusBadRequest)
		}
		for _, invalid := range []*http.Cookie{&tampered, signedCookie(strconv.Itoa(user.Id)), signedCookie(0), signedCookie(-1)} {
			call(route.method, route.path, invalid, nil, http.StatusUnauthorized)
		}
	}
	call(http.MethodGet, relaymode.WebChatModelsPath, signedCookie(user.Id+1), nil, http.StatusUnauthorized)

	siteOrigin := http.Header{"Origin": {origin}}
	call(http.MethodPost, relaymode.WebChatCompletionsPath, cookie, nil, http.StatusForbidden)
	// The runtime address, Host and forwarded headers do not establish trust.
	unpersisted := siteOrigin.Clone()
	unpersisted.Set("Host", "webchat.example.test")
	unpersisted.Set("X-Forwarded-Host", "webchat.example.test")
	unpersisted.Set("X-Forwarded-Proto", "https")
	call(http.MethodPost, relaymode.WebChatCompletionsPath, cookie, unpersisted, http.StatusServiceUnavailable)
	if err := db.Create(&model.Option{Key: "ServerAddress", Value: "HTTPS://WEBCHAT.example.test:443/"}).Error; err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, relaymode.WebChatCompletionsPath, cookie, siteOrigin, http.StatusBadRequest)
	call(http.MethodPost, relaymode.WebChatCompletionsPath+"?channel=1", cookie, siteOrigin, http.StatusBadRequest)
	for _, origins := range [][]string{{origin, origin}, {origin + ", " + origin}, {origin + "/"}, {"https://foreign.example.test"}, {"null"}} {
		foreign := http.Header{"Origin": origins}
		call(http.MethodPost, relaymode.WebChatCompletionsPath, cookie, foreign, http.StatusForbidden)
		call(http.MethodGet, relaymode.WebChatModelsPath, cookie, foreign, http.StatusForbidden)
	}
	for _, headers := range []http.Header{nil, siteOrigin} {
		w := call(http.MethodGet, relaymode.WebChatModelsPath, cookie, headers, http.StatusOK)
		var result struct {
			Success bool     `json:"success"`
			Data    []string `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.Success || result.Data == nil {
			t.Fatalf("GET did not return a model-list envelope: %s", w.Body)
		}
	}

	blacklist.BanUser(user.Id)
	call(http.MethodGet, relaymode.WebChatModelsPath, cookie, nil, http.StatusForbidden)
	blacklist.UnbanUser(user.Id)
	for _, status := range []int{model.UserStatusDisabled, model.UserStatusDeleted} {
		if err := db.Model(&user).Update("status", status).Error; err != nil {
			t.Fatal(err)
		}
		call(http.MethodGet, relaymode.WebChatModelsPath, cookie, nil, http.StatusForbidden)
		call(http.MethodPost, relaymode.WebChatCompletionsPath, cookie, siteOrigin, http.StatusForbidden)
	}
	if err := db.Model(&user).Updates(map[string]any{"status": model.UserStatusEnabled, "group": ""}).Error; err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, relaymode.WebChatModelsPath, cookie, nil, http.StatusForbidden)
}
