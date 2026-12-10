package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"jiewai-api/common"
	"jiewai-api/model"
)

func TestSystemTokenLifecycle(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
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
	conn.SetMaxOpenConns(1)
	oldDB, oldRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() {
		model.DB, common.RedisEnabled = oldDB, oldRedis
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&model.User{}, &model.SystemToken{}); err != nil {
		t.Fatal(err)
	}
	password, err := common.Password2Hash("local-preview-password")
	if err != nil {
		t.Fatal(err)
	}
	owner := model.User{Username: "owner", Password: password, AffCode: "own1", AccessToken: "fixture-owner-access-token"}
	other := model.User{Username: "other", Password: password, AffCode: "oth1", AccessToken: "fixture-other-access-token"}
	for _, user := range []*model.User{&owner, &other} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("isolated-system-token-test-secret"))))
	SetApiRouter(engine)
	type response struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	call := func(method, path, body string, session *http.Cookie, token string) (*httptest.ResponseRecorder, response) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if session != nil {
			req.AddCookie(session)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		var result response
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s %s returned an invalid response (HTTP %d)", method, path, recorder.Code)
		}
		return recorder, result
	}
	login := func(username string) *http.Cookie {
		t.Helper()
		body := `{"username":"` + username + `","password":"local-preview-password"}`
		recorder, result := call(http.MethodPost, "/api/user/login", body, nil, "")
		cookies := recorder.Result().Cookies()
		if !result.Success || len(cookies) != 1 {
			t.Fatalf("failed to sign in test account %s", username)
		}
		return cookies[0]
	}
	const listPath = "/api/user/system_tokens"
	ownerSession, otherSession := login(owner.Username), login(other.Username)
	add := func() model.SystemToken {
		t.Helper()
		recorder, result := call(http.MethodPost, listPath, "{}", ownerSession, "")
		var item model.SystemToken
		if !result.Success || recorder.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(result.Data, &item) != nil || item.Id == "" || item.Token == "" || item.CreatedTime == 0 {
			t.Fatal("expected an uncached created token")
		}
		return item
	}
	canAuthenticate := func(token string) bool {
		_, result := call(http.MethodGet, "/api/user/self", "", nil, token)
		return result.Success
	}

	first, second := add(), add()
	_, responseList := call(http.MethodGet, listPath, "", ownerSession, "")
	var tokens []model.SystemToken
	if !responseList.Success || json.Unmarshal(responseList.Data, &tokens) != nil || len(tokens) != 3 ||
		tokens[2].Token != owner.AccessToken || first.Id == second.Id {
		t.Fatal("expected both new tokens and the existing token for this account")
	}
	if !canAuthenticate(first.Token) || !canAuthenticate(second.Token) || !canAuthenticate(owner.AccessToken) {
		t.Fatal("adding must leave every token usable")
	}
	_, otherList := call(http.MethodGet, listPath, "", otherSession, "")
	var otherTokens []model.SystemToken
	if !otherList.Success || json.Unmarshal(otherList.Data, &otherTokens) != nil || len(otherTokens) != 1 ||
		otherTokens[0].Token != other.AccessToken {
		t.Fatal("another account must see only its own tokens")
	}
	recorder, result := call(http.MethodGet, listPath, "", nil, first.Token)
	if recorder.Code != http.StatusUnauthorized || result.Success {
		t.Fatal("listing credentials requires a signed-in session")
	}

	firstPath := listPath + "/" + first.Id
	call(http.MethodDelete, firstPath, "", otherSession, "")
	if !canAuthenticate(first.Token) {
		t.Fatal("another account must not be able to revoke the token")
	}
	_, result = call(http.MethodDelete, firstPath, "", ownerSession, "")
	if !result.Success || canAuthenticate(first.Token) || !canAuthenticate(second.Token) {
		t.Fatal("deleting a token must revoke only that token")
	}

	legacyPath := listPath + "/" + tokens[2].Id
	_, result = call(http.MethodDelete, legacyPath, "", ownerSession, "")
	owner.DisplayName = "Edited profile"
	if err := owner.Update(false); err != nil {
		t.Fatal(err)
	}
	if !result.Success || canAuthenticate(owner.AccessToken) || !canAuthenticate(second.Token) {
		t.Fatal("a profile update must not restore a revoked legacy token")
	}
	if _, _, err := owner.UpdateAsAdmin(false, nil); err != nil {
		t.Fatal(err)
	}
	if canAuthenticate(owner.AccessToken) {
		t.Fatal("an administrative profile update must not restore a revoked legacy token")
	}
	_, result = call(http.MethodGet, "/api/user/token", "", ownerSession, "")
	var rotated string
	if !result.Success || json.Unmarshal(result.Data, &rotated) != nil || !canAuthenticate(rotated) || !canAuthenticate(second.Token) {
		t.Fatal("legacy issuance must return a usable string and preserve list tokens")
	}
	if err := db.Model(&owner).UpdateColumn("status", model.UserStatusDeleted).Error; err != nil {
		t.Fatal(err)
	}
	recorder, result = call(http.MethodGet, listPath, "", ownerSession, "")
	if recorder.Code != http.StatusUnauthorized || result.Success || canAuthenticate(second.Token) || canAuthenticate(rotated) {
		t.Fatal("deleted users must lose access through both sessions and tokens")
	}
}
