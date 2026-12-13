package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/middleware"
	"jiewai-api/model"
)

func TestEmailVerificationRequiresSMTPSender(t *testing.T) {
	oldFrom, oldEnabled := config.SMTPFrom, config.EmailVerificationEnabled
	t.Cleanup(func() {
		config.SMTPFrom, config.EmailVerificationEnabled = oldFrom, oldEnabled
	})
	config.SMTPFrom, config.EmailVerificationEnabled = "", false
	db, _ := setupMoneyTestDBs(t)
	initMoneyTestOptions(t, db)

	const sender = "sender@example.test"
	steps := []struct {
		key, value string
		success    bool
		from       string
		enabled    bool
	}{
		{"EmailVerificationEnabled", "true", false, "", false},
		{"SMTPFrom", " " + sender + " ", true, sender, false},
		{"EmailVerificationEnabled", "true", true, sender, true},
		{"SMTPFrom", "  ", false, sender, true},
		{"EmailVerificationEnabled", "false", true, sender, false},
		{"SMTPFrom", "", true, "", false},
	}
	for _, step := range steps {
		body := fmt.Sprintf(`{"key":%q,"value":%q}`, step.key, step.value)
		req := httptest.NewRequest(http.MethodPut, "/api/admin/option/", strings.NewReader(body))
		response := callMoneyTestHandler[moneyTestResponse](t, UpdateOption, req, model.User{Role: model.RoleRootUser})
		if response.Success != step.success || config.SMTPFrom != step.from || config.EmailVerificationEnabled != step.enabled {
			t.Fatalf("setting %s to %q: success=%t, sender=%q, verification=%t; want %t, %q, %t",
				step.key, step.value, response.Success, config.SMTPFrom, config.EmailVerificationEnabled, step.success, step.from, step.enabled)
		}
	}
}

func TestTurnstileOptionEndpoints(t *testing.T) {
	oldEnabled, oldSite, oldSecret := config.TurnstileOptions()
	oldDB, oldLogDB := model.DB, model.LOG_DB
	db := newAuditTestDB(t, &model.User{}, &model.SystemToken{})
	logDB := newAuditTestDB(t, &model.AuditLog{})
	model.DB, model.LOG_DB = db, logDB
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		config.OptionMapRWMutex.Lock()
		config.TurnstileCheckEnabled, config.TurnstileSiteKey, config.TurnstileSecretKey = oldEnabled, oldSite, oldSecret
		config.OptionMapRWMutex.Unlock()
	})
	initMoneyTestOptions(t, db)
	root := model.User{Username: "turnstile-root", Role: model.RoleRootUser, Status: model.UserStatusEnabled, AffCode: "ts01"}
	if err := db.Create(&root).Error; err != nil {
		t.Fatal(err)
	}
	rootToken, err := model.CreateSystemToken(root.Id)
	if err != nil {
		t.Fatal("could not create fixture root token")
	}

	const optionPath, statusPath, auditPath = "/api/admin/option/", "/api/status", "/api/admin/audit/"
	const enabledKey, siteKey, secretKey = "TurnstileCheckEnabled", "TurnstileSiteKey", "TurnstileSecretKey"
	const site, secret, rotated = "fixture-public-site", "fixture-private-key", "fixture-rotated-private-key"
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("turnstile-option-test-cookie"))), middleware.Audit())
	engine.GET(optionPath, middleware.RootAuth(), GetOptions)
	engine.PUT(optionPath, middleware.RootAuth(), UpdateOption)
	engine.GET(statusPath, GetStatus)
	engine.GET(auditPath, middleware.AdminAuth(), GetAuditLogs)

	type envelope struct {
		Success bool            `json:"success"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	call := func(method, path, body string) envelope {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if path != statusPath {
			req.Header.Set("Authorization", "Bearer "+rootToken.Token)
		}
		output := httptest.NewRecorder()
		engine.ServeHTTP(output, req)
		if output.Code != http.StatusOK {
			t.Fatalf("%s %s returned HTTP %d", method, path, output.Code)
		}
		if path == statusPath && output.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("public status may be cached")
		}
		if strings.Contains(output.Body.String(), secret) || strings.Contains(output.Body.String(), rotated) {
			t.Fatalf("%s %s exposed a Turnstile secret", method, path)
		}
		var response envelope
		if err := json.Unmarshal(output.Body.Bytes(), &response); err != nil {
			t.Fatalf("invalid response from %s %s", method, path)
		}
		return response
	}
	put := func(key, value, wantError string) {
		t.Helper()
		body := fmt.Sprintf(`{"key":%q,"value":%q}`, key, value)
		response := call(http.MethodPut, optionPath, body)
		if response.Success != (wantError == "") || response.Message != wantError {
			t.Fatalf("update %s: success=%t, message=%q, want message %q", key, response.Success, response.Message, wantError)
		}
	}
	checkReads := func(enabled, site string) {
		t.Helper()
		options := call(http.MethodGet, optionPath, "")
		var rows []model.Option
		if !options.Success || json.Unmarshal(options.Data, &rows) != nil {
			t.Fatal("expected a settings list")
		}
		values := make(map[string]string, len(rows))
		for _, row := range rows {
			values[row.Key] = row.Value
		}
		if _, exposed := values[secretKey]; exposed {
			t.Fatal("GET options returned the Turnstile secret field")
		}
		if values[enabledKey] != enabled || values[siteKey] != site {
			t.Fatal("GET options returned the wrong Turnstile settings")
		}
		status := call(http.MethodGet, statusPath, "")
		var data map[string]any
		if !status.Success || json.Unmarshal(status.Data, &data) != nil || data["turnstile_check"] != (enabled == "true") || data["turnstile_site_key"] != site {
			t.Fatal("public status returned the wrong Turnstile settings")
		}
		if _, exposed := data["turnstile_secret_key"]; exposed {
			t.Fatal("public status returned the Turnstile secret field")
		}
	}

	const missing = "启用 Turnstile 校验前，请填写 Site Key 和 Secret Key。"
	const disableFirst = "请先关闭 Turnstile 校验，再清空 Site Key 或 Secret Key。"
	put(enabledKey, "true", missing)
	put(siteKey, " "+site+"\t", "")
	put(enabledKey, "true", missing)
	put(siteKey, "", "")
	put(secretKey, " "+secret+"\t", "")
	put(enabledKey, "true", missing)
	put(siteKey, site, "")
	put(enabledKey, "true", "")
	put(enabledKey, "", "Turnstile 校验开关必须为 true 或 false。")
	put(siteKey, "  ", disableFirst)
	put(secretKey, " \t ", disableFirst)
	if enabled, gotSite, gotSecret := config.TurnstileOptions(); !enabled || gotSite != site || gotSecret != secret {
		t.Fatal("a rejected update changed the active Turnstile settings")
	}
	put(secretKey, rotated, "")
	checkReads("true", site)
	put(enabledKey, "false", "")
	put(siteKey, "", "")
	put(secretKey, "", "")
	if _, _, gotSecret := config.TurnstileOptions(); gotSecret != "" {
		t.Fatal("disabled Turnstile secret was not cleared")
	}
	checkReads("false", "")

	audit := call(http.MethodGet, auditPath+"?action=system_setting_update&page_size=50", "")
	var logs []model.AuditLog
	if !audit.Success || json.Unmarshal(audit.Data, &logs) != nil {
		t.Fatal("expected Turnstile setting audit records")
	}
	secretUpdates := 0
	for _, entry := range logs {
		if entry.TargetID == secretKey && entry.Result == model.AuditResultSuccess {
			secretUpdates++
			if entry.Before != nil || entry.After != nil {
				t.Fatal("Turnstile secret audit must record only the setting name")
			}
		}
	}
	if secretUpdates != 3 {
		t.Fatalf("expected three successful secret updates in the audit log, got %d", secretUpdates)
	}
}

func TestOAuthOptionsAndStatus(t *testing.T) {
	oldAddress := config.ServerAddress
	t.Cleanup(func() {
		config.OptionMapRWMutex.Lock()
		defer config.OptionMapRWMutex.Unlock()
		config.ServerAddress = oldAddress
	})
	db, _ := setupMoneyTestDBs(t)
	initMoneyTestOptions(t, db)

	const optionPath, statusPath = "/api/admin/option/", "/api/status"
	const address, origin = "HTTPS://Jiewai.Example:443/", "https://jiewai.example"
	const githubID, googleID = "github-fixture-client", "google-fixture-client"
	const githubSecret, googleSecret = "github-fixture-private", "google-fixture-private"
	engine := gin.New()
	engine.GET(optionPath, GetOptions)
	engine.PUT(optionPath, UpdateOption)
	engine.GET(statusPath, GetStatus)

	type envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	call := func(method, path, body string) envelope {
		t.Helper()
		req := httptest.NewRequest(method, "http://request-host.example"+path, strings.NewReader(body))
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		if out.Code != http.StatusOK || strings.Contains(out.Body.String(), githubSecret) || strings.Contains(out.Body.String(), googleSecret) {
			t.Fatalf("unexpected status or exposed OAuth secret for %s %s", method, path)
		}
		if path == statusPath && out.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("public status may be cached")
		}
		var response envelope
		if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
			t.Fatalf("invalid response for %s %s: %v", method, path, err)
		}
		return response
	}
	put := func(key, value string, want bool) {
		t.Helper()
		if got := call(http.MethodPut, optionPath, fmt.Sprintf(`{"key":%q,"value":%q}`, key, value)); got.Success != want {
			t.Fatalf("update %s succeeded = %t, want %t", key, got.Success, want)
		}
	}
	checkStatus := func(githubReady, googleReady bool, rawAddress, normalized string) {
		t.Helper()
		response := call(http.MethodGet, statusPath, "")
		var data map[string]any
		if !response.Success || json.Unmarshal(response.Data, &data) != nil {
			t.Fatal("expected status")
		}
		githubCallback, googleCallback := "", ""
		if normalized != "" {
			githubCallback, googleCallback = normalized+"/oauth/github", normalized+"/oauth/google"
		}
		if data["github_oauth"] != githubReady || data["google_oauth"] != googleReady || data["server_address"] != rawAddress ||
			data["github_callback_url"] != githubCallback || data["google_callback_url"] != googleCallback {
			t.Fatal("public status returned the wrong OAuth readiness, callbacks, or server address")
		}
		for key := range data {
			if key == "github_oauth" || key == "google_oauth" || key == "github_callback_url" || key == "google_callback_url" {
				continue
			}
			for _, prefix := range []string{"github_", "google_", "wechat_", "lark_", "oidc"} {
				if strings.HasPrefix(key, prefix) {
					t.Fatalf("unexpected OAuth status field %s", key)
				}
			}
		}
	}

	checkStatus(false, false, oldAddress, "")
	const unrelatedAddress = "http://internal.example/prefix"
	put("ServerAddress", unrelatedAddress, true)
	checkStatus(false, false, unrelatedAddress, "")
	put("ServerAddress", address, true)
	checkStatus(false, false, address, origin)
	for _, provider := range []struct{ name, id, secret string }{{"GitHub", githubID, githubSecret}, {"Google", googleID, googleSecret}} {
		put(provider.name+"OAuthEnabled", "true", false)
		put(provider.name+"ClientId", " "+provider.id+" ", true)
		put(provider.name+"OAuthEnabled", "true", false)
		put(provider.name+"ClientSecret", provider.secret, true)
		put(provider.name+"OAuthEnabled", "true", true)
		put(provider.name+"OAuthEnabled", "1", false)
		put(provider.name+"ClientId", "", false)
		put(provider.name+"ClientSecret", " ", false)
	}
	checkStatus(true, true, address, origin)

	response := call(http.MethodGet, optionPath, "")
	var rows []model.Option
	if !response.Success || json.Unmarshal(response.Data, &rows) != nil {
		t.Fatal("expected a settings list")
	}
	options := make(map[string]string, len(rows))
	for _, row := range rows {
		options[row.Key] = row.Value
	}
	if options["GitHubClientId"] != githubID || options["GoogleClientId"] != googleID ||
		options["GitHubOAuthEnabled"] != "true" || options["GoogleOAuthEnabled"] != "true" {
		t.Fatal("Root settings returned the wrong OAuth client IDs or switches")
	}
	for _, key := range []string{"GitHubClientSecret", "GoogleClientSecret", "LarkClientId", "OidcEnabled", "WeChatAuthEnabled"} {
		if _, exists := options[key]; exists {
			t.Fatalf("Root settings exposed secret or retired option %s", key)
		}
	}
	for _, key := range []string{"LarkClientId", "OidcEnabled", "WeChatAuthEnabled"} {
		put(key, "true", false)
	}

	put("GitHubOAuthEnabled", "false", true)
	put("GitHubClientSecret", "", true)
	put("ServerAddress", "", false) // Google remains enabled.
	put("ServerAddress", "https://jiewai.example/other", false)
	checkStatus(false, true, address, origin)
	put("GoogleOAuthEnabled", "false", true)
	put("ServerAddress", "", true)
	checkStatus(false, false, "", "")
}
