package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
)

func TestTurnstileProtectsPublicAuthActions(t *testing.T) {
	f := newLogAccessFixture(t)
	user := f.user(t, "turnstile-fixture", model.RoleCommonUser)
	credentials := fmt.Sprintf(`{"username":%q,"password":%q}`, user.Username, logAccessPassword)
	enabled, siteKey, secretKey := config.TurnstileOptions()
	config.OptionMapRWMutex.Lock()
	config.TurnstileCheckEnabled, config.TurnstileSiteKey, config.TurnstileSecretKey = true, "fixture-site", "fixture-secret"
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		config.OptionMapRWMutex.Lock()
		config.TurnstileCheckEnabled, config.TurnstileSiteKey, config.TurnstileSecretKey = enabled, siteKey, secretKey
		config.OptionMapRWMutex.Unlock()
	})

	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/verification", ""},
		{http.MethodGet, "/api/reset_password", ""},
		{http.MethodPost, "/api/user/register", `{}`},
		{http.MethodPost, "/api/user/login", credentials},
	} {
		w, _ := f.call(t, logAccessAuth{}, route.method, route.path, route.body, http.StatusOK, false)
		var result struct{ Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Code != "turnstile_error" {
			t.Fatalf("%s %s did not require a challenge: %s", route.method, route.path, w.Body)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s allowed its verification result to be cached", route.method, route.path)
		}
	}
	w, data := f.call(t, logAccessAuth{}, http.MethodGet, "/api/status", "", http.StatusOK, true)
	status := decodeLogAccessData[struct {
		Enabled bool   `json:"turnstile_check"`
		SiteKey string `json:"turnstile_site_key"`
	}](t, data)
	if !status.Enabled || status.SiteKey != "fixture-site" || strings.Contains(string(data), "fixture-secret") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("public status must expose only fresh, public Turnstile settings")
	}
}

func TestSystemTokenLifecycle(t *testing.T) {
	f := newLogAccessFixture(t)
	if err := f.db.AutoMigrate(&model.Token{}); err != nil {
		t.Fatal(err)
	}
	oldRegister, oldPasswordRegister := config.RegisterEnabled, config.PasswordRegisterEnabled
	oldEmail, oldTurnstile := config.EmailVerificationEnabled, config.TurnstileCheckEnabled
	oldSignup, _, _, _, _ := config.LedgerOptions()
	const signupBonus money.Amount = 42_000_000
	config.RegisterEnabled, config.PasswordRegisterEnabled = true, true
	config.EmailVerificationEnabled, config.TurnstileCheckEnabled = false, false
	config.OptionMapRWMutex.Lock()
	config.SignupBonus = signupBonus
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		config.RegisterEnabled, config.PasswordRegisterEnabled = oldRegister, oldPasswordRegister
		config.EmailVerificationEnabled, config.TurnstileCheckEnabled = oldEmail, oldTurnstile
		config.OptionMapRWMutex.Lock()
		config.SignupBonus = oldSignup
		config.OptionMapRWMutex.Unlock()
	})

	const ownerName, ownerPassword = "tokenowner", "fixture-password"
	credentials := fmt.Sprintf(`{"username":%q,"password":%q}`, ownerName, ownerPassword)
	f.call(t, logAccessAuth{}, http.MethodPost, "/api/user/register", credentials, http.StatusOK, true)
	var owner model.User
	if err := f.db.Where("username = ?", ownerName).Take(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if owner.Balance != signupBonus {
		t.Fatalf("signup balance = %s, want %s", owner.Balance, signupBonus)
	}
	var relayTokens int64
	if err := f.db.Model(&model.Token{}).Where("user_id = ?", owner.Id).Count(&relayTokens).Error; err != nil || relayTokens != 0 {
		t.Fatalf("expected no relay tokens on signup, got %d: %v", relayTokens, err)
	}

	const listPath = "/api/user/system_tokens"
	list := func(session logAccessAuth) []model.SystemToken {
		t.Helper()
		recorder, data := f.call(t, session, http.MethodGet, listPath, "", http.StatusOK, true)
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("expected an uncached token list")
		}
		return decodeLogAccessData[[]model.SystemToken](t, data)
	}
	add := func(session logAccessAuth) model.SystemToken {
		t.Helper()
		recorder, data := f.call(t, session, http.MethodPost, listPath, "{}", http.StatusOK, true)
		item := decodeLogAccessData[model.SystemToken](t, data)
		if recorder.Header().Get("Cache-Control") != "no-store" || !model.IsSystemTokenID(item.Id) || item.Token == "" || item.CreatedTime == 0 {
			t.Fatal("expected an uncached created token")
		}
		return item
	}
	checkAuth := func(token model.SystemToken, success bool) {
		t.Helper()
		f.call(t, logAccessAuth{token: token.Token}, http.MethodGet, "/api/user/self", "", http.StatusOK, success)
	}

	loggedIn, _ := f.call(t, logAccessAuth{}, http.MethodPost, "/api/user/login", credentials, http.StatusOK, true)
	cookies := loggedIn.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected a login cookie for the new account")
	}
	ownerSession := logAccessAuth{cookie: cookies[0]}
	legacyRequest := httptest.NewRequest(http.MethodGet, "/api/user/token", nil)
	legacyRequest.AddCookie(ownerSession.cookie)
	legacyResponse := httptest.NewRecorder()
	f.engine.ServeHTTP(legacyResponse, legacyRequest)
	if legacyResponse.Code != http.StatusNotFound {
		t.Fatalf("GET /api/user/token returned HTTP %d, want 404: %s", legacyResponse.Code, legacyResponse.Body)
	}
	if tokens := list(ownerSession); tokens == nil || len(tokens) != 0 {
		t.Fatal("expected an empty system-token list for a new account")
	}

	otherSession := f.login(t, f.user(t, "tokenother", model.RoleCommonUser))
	first, second := add(ownerSession), add(ownerSession)
	other := add(otherSession)
	tokens := list(ownerSession)
	if len(tokens) != 2 || first.Id == second.Id {
		t.Fatal("expected two separately issued system tokens")
	}
	byID := map[string]string{tokens[0].Id: tokens[0].Token, tokens[1].Id: tokens[1].Token}
	if byID[first.Id] != first.Token || byID[second.Id] != second.Token {
		t.Fatal("owner token list does not contain both issued tokens")
	}
	if tokens := list(otherSession); len(tokens) != 1 || tokens[0].Id != other.Id || tokens[0].Token != other.Token {
		t.Fatal("another account must see only its own system token")
	}
	checkAuth(first, true)
	checkAuth(second, true)
	f.call(t, logAccessAuth{token: first.Token}, http.MethodGet, listPath, "", http.StatusUnauthorized, false)

	firstPath := listPath + "/" + first.Id
	f.call(t, otherSession, http.MethodDelete, firstPath, "", http.StatusOK, true)
	checkAuth(first, true)
	f.call(t, ownerSession, http.MethodDelete, firstPath, "", http.StatusOK, true)
	checkAuth(first, false)
	checkAuth(second, true)

	if err := f.db.Model(&owner).UpdateColumn("status", model.UserStatusDeleted).Error; err != nil {
		t.Fatal(err)
	}
	f.call(t, ownerSession, http.MethodGet, listPath, "", http.StatusUnauthorized, false)
	checkAuth(second, false)
}

func TestInitialRootTokenSeeding(t *testing.T) {
	// A missing relay token table makes the last operation of root creation fail.
	db := newLogAccessDB(t, &model.User{}, &model.SystemToken{})
	oldDB := model.DB
	oldRelay, oldSystem := config.InitialRootToken, config.InitialRootAccessToken
	const relayValue, systemValue = "localrootrelayfixture", "local-root-system-fixture"
	model.DB = db
	config.InitialRootToken, config.InitialRootAccessToken = relayValue, systemValue
	t.Cleanup(func() {
		model.DB = oldDB
		config.InitialRootToken, config.InitialRootAccessToken = oldRelay, oldSystem
	})

	if err := model.CreateRootAccountIfNeed(); err == nil || !strings.Contains(err.Error(), "INITIAL_ROOT_TOKEN") {
		t.Fatalf("root bootstrap with missing relay table = %v; want a relay token provisioning error", err)
	}
	for _, table := range []any{&model.User{}, &model.SystemToken{}} {
		var count int64
		if err := db.Model(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("after failed root bootstrap, %T count = %d: %v", table, count, err)
		}
	}
	if err := db.AutoMigrate(&model.Token{}); err != nil {
		t.Fatal(err)
	}
	if err := model.CreateRootAccountIfNeed(); err != nil {
		t.Fatal(err)
	}
	root, systemID := model.ValidateAccessToken("Bearer " + systemValue)
	if root == nil || root.Role != model.RoleRootUser || !model.IsSystemTokenID(systemID) {
		t.Fatal("configured root system token did not authenticate with a modern ID")
	}
	items, err := model.GetSystemTokens(root.Id)
	if err != nil || len(items) != 1 || items[0].Id != systemID || items[0].Token != systemValue || items[0].CreatedTime == 0 {
		t.Fatalf("configured root system token is not in the current token list: %v", err)
	}
	relay, err := model.ValidateUserToken(relayValue)
	if err != nil || relay == nil || relay.UserId != root.Id || !relay.UnlimitedQuota {
		t.Fatalf("configured root relay token did not authenticate with unlimited quota: %v", err)
	}

	if err := model.DeleteSystemToken(root.Id, systemID); err != nil {
		t.Fatal(err)
	}
	if err := model.DeleteTokenById(relay.Id, root.Id); err != nil {
		t.Fatal(err)
	}
	if err := model.CreateRootAccountIfNeed(); err != nil {
		t.Fatal(err)
	}
	if user, _ := model.ValidateAccessToken(systemValue); user != nil {
		t.Fatal("startup restored a revoked root system token")
	}
	if token, err := model.ValidateUserToken(relayValue); token != nil || err == nil {
		t.Fatal("startup restored a revoked root relay token")
	}
}
