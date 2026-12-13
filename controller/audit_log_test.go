package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/middleware"
	"jiewai-api/model"
)

func newAuditTestDB(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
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
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.AutoMigrate(tables...); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestAuditLogEndpoints(t *testing.T) {
	db := newAuditTestDB(t, &model.User{}, &model.SystemToken{}, &model.Token{}, &model.Channel{}, &model.Ability{})
	logDB := newAuditTestDB(t, &model.AuditLog{})
	oldDB, oldLogDB, oldPasswordLogin := model.DB, model.LOG_DB, config.PasswordLoginEnabled
	oldRedis := common.RedisEnabled
	oldSignup, oldInviter, oldInvitee, oldLowBalance, _ := config.LedgerOptions()
	model.DB, model.LOG_DB, config.PasswordLoginEnabled = db, logDB, true
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB, model.LOG_DB, config.PasswordLoginEnabled = oldDB, oldLogDB, oldPasswordLogin
		common.RedisEnabled = oldRedis
		config.OptionMapRWMutex.Lock()
		config.SignupBonus, config.InviterBonus, config.InviteeBonus, config.LowBalanceThreshold = oldSignup, oldInviter, oldInvitee, oldLowBalance
		config.OptionMapRWMutex.Unlock()
	})
	initMoneyTestOptions(t, db)

	const password = "fixture-login-password"
	hash, err := common.Password2Hash(password)
	if err != nil {
		t.Fatal(err)
	}
	owner := model.User{Username: "auditowner", Role: model.RoleCommonUser, Password: hash, AffCode: "au01"}
	admin := model.User{Username: "auditadmin", Role: model.RoleAdminUser, Password: hash, AffCode: "au02"}
	root := model.User{Username: "auditroot", Role: model.RoleRootUser, Password: hash, AffCode: "au03"}
	for _, user := range []*model.User{&owner, &admin, &root} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	issueSystemToken := func(userID int) model.SystemToken {
		t.Helper()
		token, err := model.CreateSystemToken(userID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	ownerToken := issueSystemToken(owner.Id)
	adminToken := issueSystemToken(admin.Id)
	rootToken := issueSystemToken(root.Id)

	engine := gin.New()
	engine.Use(middleware.RequestId(), sessions.Sessions("session", cookie.NewStore([]byte("audit-isolated-cookie-fixture"))))
	api := engine.Group("/api", gzip.Gzip(gzip.DefaultCompression), middleware.Audit())
	api.POST("/user/login", Login)
	api.POST("/oauth/google", func(c *gin.Context) {
		middleware.NoteOAuthAuditUser(c, &owner)
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "fixture reason"})
	})
	api.GET("/user/self", middleware.UserAuth(), GetSelf)
	api.POST("/user/system_tokens", middleware.UserAuth(), middleware.RequireUserSession, AddSystemToken)
	api.DELETE("/user/system_tokens/:id", middleware.UserAuth(), middleware.RequireUserSession, DeleteSystemToken)
	api.POST("/token/", middleware.UserAuth(), AddToken)
	api.GET("/audit/self", middleware.UserAuth(), GetSecurityLogs)
	adminAPI := api.Group("/admin")
	adminAPI.PUT("/channel/", middleware.AdminAuth(), UpdateChannel)
	adminAPI.GET("/option/", middleware.RootAuth(), GetOptions)
	adminAPI.PUT("/option/", middleware.RootAuth(), UpdateOption)
	adminAPI.GET("/audit/", middleware.AdminAuth(), GetAuditLogs)

	type envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	call := func(method, path, body, token string, session *http.Cookie) (*httptest.ResponseRecorder, envelope) {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		if session != nil {
			request.AddCookie(session)
		}
		output := httptest.NewRecorder()
		engine.ServeHTTP(output, request)
		var response envelope
		if err := json.Unmarshal(output.Body.Bytes(), &response); err != nil {
			t.Fatalf("invalid envelope from %s %s (HTTP %d)", method, request.URL.Path, output.Code)
		}
		return output, response
	}
	readLogs := func(path, token string, session *http.Cookie) []model.AuditLog {
		t.Helper()
		output, response := call(http.MethodGet, path, "", token, session)
		var logs []model.AuditLog
		if !response.Success || json.Unmarshal(response.Data, &logs) != nil || logs == nil || output.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected uncached audit list from %s", path)
		}
		return logs
	}
	loginPath := "/api/user/login"
	failedOutput, failed := call(http.MethodPost, loginPath, `{"username":"auditowner","password":"incorrect-password"}`, "", nil)
	if failedOutput.Code != http.StatusOK || failed.Success {
		t.Fatal("expected failed password login with HTTP 200")
	}
	loginOutput, signedIn := call(http.MethodPost, loginPath, `{"username":"auditowner","password":"`+password+`"}`, "", nil)
	if !signedIn.Success || len(loginOutput.Result().Cookies()) != 1 {
		t.Fatal("expected owner session")
	}
	ownerSession := loginOutput.Result().Cookies()[0]
	call(http.MethodPost, "/api/oauth/google", `{"code":"fixture-oauth-code"}`, "", nil)
	if _, used := call(http.MethodGet, "/api/user/self?unused=fixture-query-secret", "", ownerToken.Token, nil); !used.Success {
		t.Fatal("expected fixture system token to authenticate")
	}
	denied, _ := call(http.MethodDelete, "/api/user/system_tokens/fixture-token-identifier", "", ownerToken.Token, nil)
	if denied.Code != http.StatusUnauthorized {
		t.Fatal("expected session-only token management to reject system-token authentication")
	}
	_, systemCreated := call(http.MethodPost, "/api/user/system_tokens", "{}", "", ownerSession)
	var systemToken model.SystemToken
	if !systemCreated.Success || json.Unmarshal(systemCreated.Data, &systemToken) != nil || systemToken.Id == "" || systemToken.Token == "" {
		t.Fatal("expected a new system token")
	}
	if _, used := call(http.MethodGet, "/api/user/self", "", systemToken.Token, nil); !used.Success {
		t.Fatal("expected new system token to authenticate")
	}
	otherToken := issueSystemToken(admin.Id)
	for _, id := range []string{systemToken.Token, otherToken.Id, systemToken.Id, systemToken.Id} {
		if _, revoked := call(http.MethodDelete, "/api/user/system_tokens/"+id, "", "", ownerSession); !revoked.Success {
			t.Fatal("expected idempotent revocation response")
		}
	}
	if _, used := call(http.MethodGet, "/api/user/self", "", systemToken.Token, nil); used.Success {
		t.Fatal("expected revocation to invalidate the issued system token")
	}
	_, created := call(http.MethodPost, "/api/token/", `{"name":"fixture-token-name","expired_time":-1,"remaining_amount":"4.25"}`, "", ownerSession)
	var token model.Token
	if !created.Success || json.Unmarshal(created.Data, &token) != nil || token.Key == "" || token.RemainingAmount != 425_000_000 {
		t.Fatal("expected a new finite API key with remaining amount 4.25")
	}

	status := model.UserStatusDisabled
	for _, log := range []model.AuditLog{
		{Category: model.AuditCategorySecurity, Action: "account_status_change", Result: model.AuditResultSuccess, ActorID: root.Id, Actor: root.Username, OwnerID: owner.Id, RootOnly: true, TargetType: "user", After: &model.AuditSnapshot{Status: &status}},
		{Category: model.AuditCategoryOperation, Action: "user_update", Result: model.AuditResultSuccess, ActorID: admin.Id, Actor: admin.Username, CreatedTime: 12},
		{Category: model.AuditCategoryOperation, Action: "user_update", Result: model.AuditResultSuccess, ActorID: root.Id, Actor: root.Username, RootOnly: true, CreatedTime: 13},
	} {
		if err := model.RecordAuditLog(context.Background(), &log); err != nil {
			t.Fatal(err)
		}
	}

	logs := readLogs("/api/audit/self?result=failed&action=password_login", "", ownerSession)
	if len(logs) != 1 || logs[0].TargetID != strconv.Itoa(owner.Id) || logs[0].Actor != "" || logs[0].RequestID == "" {
		t.Fatal("failed password login should belong to the intended owner without naming an actor")
	}
	if logs := readLogs("/api/audit/self?action=google_login", "", ownerSession); len(logs) != 1 || logs[0].Result != model.AuditResultFailed {
		t.Fatal("expected the identified OAuth failure in the owner's security log")
	}
	if logs := readLogs("/api/audit/self?action=account_status_change", "", ownerSession); len(logs) != 1 || logs[0].ActorID != 0 || logs[0].Actor != "" || logs[0].After != nil {
		t.Fatal("personal security list exposed another actor or their snapshot")
	}
	if logs := readLogs("/api/audit/self?action=password_login&user_id="+strconv.Itoa(owner.Id), adminToken.Token, nil); len(logs) != 0 {
		t.Fatal("a query parameter exposed another owner's security logs")
	}
	if logs := readLogs("/api/audit/self?action=api_key_create", "", ownerSession); len(logs) != 1 || logs[0].TargetID != strconv.Itoa(token.Id) ||
		logs[0].After == nil || logs[0].After.Amount == nil || *logs[0].After.Amount != token.RemainingAmount {
		t.Fatal("expected typed metadata with the initial remaining amount for API key creation")
	}
	if logs := readLogs("/api/audit/self?action=system_token_create", "", ownerSession); len(logs) != 1 || logs[0].TargetID != systemToken.Id {
		t.Fatal("expected the system token's fingerprint on creation")
	}
	logs = readLogs("/api/audit/self?action=system_token_use", "", ownerSession)
	wantUses := []struct{ target, result, route string }{
		{systemToken.Id, model.AuditResultSuccess, "/api/user/self"},
		{ownerToken.Id, model.AuditResultFailed, "/api/user/system_tokens/:id"},
		{ownerToken.Id, model.AuditResultSuccess, "/api/user/self"},
	}
	if len(logs) != len(wantUses) {
		t.Fatalf("got %d system-token use records, want %d", len(logs), len(wantUses))
	}
	for i, want := range wantUses {
		if logs[i].TargetID != want.target || logs[i].Result != want.result || logs[i].Route != want.route {
			t.Fatalf("system-token use record %d had the wrong fingerprint, outcome, or route template", i)
		}
	}
	logs = readLogs("/api/audit/self?action=system_token_revoke", "", ownerSession)
	wantRevocations := []string{"", systemToken.Id, "", "", ""}
	if len(logs) != len(wantRevocations) {
		t.Fatalf("got %d system-token revoke records, want %d", len(logs), len(wantRevocations))
	}
	for i, id := range wantRevocations {
		if logs[i].TargetID != id {
			t.Fatalf("system-token revoke record %d had the wrong fingerprint", i)
		}
	}
	priority := int64(1)
	channel := model.Channel{Type: 1, Name: "audit fixture", Key: "fixture-channel-key", Models: "fixture-model",
		Priority: &priority, Config: `{"sk":"fixture-old-provider-key"}`}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}
	channelConfig := `{"sk":"fixture-new-provider-key"}`
	channelBody := fmt.Sprintf(`{"id":%d,"priority":2,"config":%q}`, channel.Id, channelConfig)
	const channelPath = "/api/admin/channel/"
	if _, updated := call(http.MethodPut, channelPath, channelBody, adminToken.Token, nil); !updated.Success {
		t.Fatal("expected channel update to succeed")
	}
	channelLogs := readLogs("/api/admin/audit/?action=channel_update", adminToken.Token, nil)
	if len(channelLogs) != 1 || channelLogs[0].Route != channelPath ||
		channelLogs[0].Before == nil || channelLogs[0].Before.Priority == nil || *channelLogs[0].Before.Priority != 1 ||
		channelLogs[0].After == nil || channelLogs[0].After.Priority == nil || *channelLogs[0].After.Priority != 2 {
		t.Fatalf("expected a priority change audit for %s, got %+v", channelPath, channelLogs)
	}
	settings := map[string]struct {
		text  string
		atoms money.Amount
	}{
		"SignupBonus":         {"1.25000001", 125_000_001},
		"InviterBonus":        {"0.15", 15_000_000},
		"InviteeBonus":        {"0.05", 5_000_000},
		"LowBalanceThreshold": {"0.0025", 250_000},
	}
	const optionPath = "/api/admin/option/"
	for key, want := range settings {
		body := fmt.Sprintf(`{"key":%q,"value":%q}`, key, want.text)
		if _, updated := call(http.MethodPut, optionPath, body, rootToken.Token, nil); !updated.Success {
			t.Fatalf("expected updating %s to succeed", key)
		}
	}
	if output, changed := call(http.MethodPut, optionPath, `{"key":"SignupBonus","value":1}`, rootToken.Token, nil); output.Code != http.StatusBadRequest || changed.Success {
		t.Fatal("a numeric request changed a money setting")
	}
	if _, changed := call(http.MethodPut, optionPath, `{"key":"SignupBonus","value":"0.000000001"}`, rootToken.Token, nil); changed.Success {
		t.Fatal("a subatom configuration value was accepted")
	}
	_, options := call(http.MethodGet, optionPath, "", rootToken.Token, nil)
	var rows []model.Option
	if !options.Success || json.Unmarshal(options.Data, &rows) != nil {
		t.Fatal("expected valid settings list")
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	for key, want := range settings {
		if got := values[key]; got != want.text {
			t.Errorf("option %s = %q, want %q", key, got, want.text)
		}
	}
	settingLogs := readLogs("/api/admin/audit/?action=system_setting_update&result=success", rootToken.Token, nil)
	if len(settingLogs) != len(settings) {
		t.Fatalf("got %d successful setting events, want %d", len(settingLogs), len(settings))
	}
	for _, entry := range settingLogs {
		if entry.Route != optionPath {
			t.Errorf("setting audit route = %q, want %q", entry.Route, optionPath)
		}
		want, ok := settings[entry.TargetID]
		if !ok || entry.After == nil || entry.After.Amount == nil || *entry.After.Amount != want.atoms {
			t.Errorf("unexpected money setting snapshot for %q: %+v", entry.TargetID, entry.After)
		}
	}

	filter := "/api/admin/audit/?category=operation&action=user_update&start_timestamp=12&end_timestamp=13"
	if logs := readLogs(filter, adminToken.Token, nil); len(logs) != 1 || logs[0].Actor != admin.Username {
		t.Fatal("ordinary admin list included a root record")
	}
	if logs := readLogs(filter, rootToken.Token, nil); len(logs) != 2 || logs[0].CreatedTime != 13 || logs[1].CreatedTime != 12 {
		t.Fatal("expected inclusive date filters and newest-first root list")
	}
	if logs := readLogs(filter+"&actor="+admin.Username, rootToken.Token, nil); len(logs) != 1 || logs[0].Actor != admin.Username {
		t.Fatal("expected exact admin actor filter")
	}
	if logs := readLogs(filter+"&p=1", rootToken.Token, nil); len(logs) != 0 {
		t.Fatal("expected an empty second page")
	}
	var stored []model.AuditLog
	if err := logDB.Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{password, "incorrect-password", hash, ownerToken.Token, adminToken.Token, rootToken.Token,
		token.Key, systemToken.Token, otherToken.Token, otherToken.Id,
		"fixture-token-name", "fixture-token-identifier", "fixture-query-secret", "fixture-oauth-code", "fixture reason",
		"fixture-channel-key", "fixture-old-provider-key", "fixture-new-provider-key"} {
		if strings.Contains(string(encoded), private) {
			t.Fatal("audit log contained unapproved request or response data")
		}
	}
	if count, err := model.PurgeAuditLogs(model.AuditCategoryOperation, 13); err != nil || count != 1 {
		t.Fatalf("expected only operation before cutoff to be purged, got count=%d, err=%v", count, err)
	}
}
