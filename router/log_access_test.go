package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/middleware"
	"jiewai-api/model"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
)

func TestManagementAPINamespace(t *testing.T) {
	f := newLogAccessFixture(t)
	member := f.user(t, "namespace-member", model.RoleCommonUser)
	memberAuth := f.login(t, member)
	adminAuth := f.login(t, f.user(t, "namespace-admin", model.RoleAdminUser))

	f.call(t, logAccessAuth{}, http.MethodGet, "/api/status", "", http.StatusOK, true)
	f.call(t, memberAuth, http.MethodGet, "/api/user/self", "", http.StatusOK, true)
	f.call(t, logAccessAuth{}, http.MethodPost, "/api/user/topup", "", http.StatusUnauthorized, false)

	const adminUsers = "/api/admin/user/"
	f.call(t, logAccessAuth{}, http.MethodGet, adminUsers, "", http.StatusUnauthorized, false)
	f.call(t, memberAuth, http.MethodGet, adminUsers, "", http.StatusOK, false)
	f.call(t, adminAuth, http.MethodGet, adminUsers, "", http.StatusOK, true)
	f.call(t, adminAuth, http.MethodGet, fmt.Sprintf("%s%d", adminUsers, member.Id), "", http.StatusOK, true)
	f.call(t, adminAuth, http.MethodGet, "/api/admin/group/", "", http.StatusOK, true)

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/user/"},
		{http.MethodGet, fmt.Sprintf("/api/user/%d", member.Id)},
		{http.MethodPost, "/api/user/manage"},
		{http.MethodPost, "/api/topup"},
		{http.MethodGet, "/api/channel/"},
		{http.MethodGet, "/api/model/"},
		{http.MethodGet, "/api/option/"},
		{http.MethodGet, "/api/group/"},
		{http.MethodGet, "/api/redemption/"},
		{http.MethodGet, "/api/log/"},
		{http.MethodGet, "/api/audit/"},
		{http.MethodGet, "/api/system/update"},
	} {
		req := httptest.NewRequest(route.method, route.path, nil)
		req.AddCookie(adminAuth.cookie)
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s returned HTTP %d, want 404: %s", route.method, route.path, w.Code, w.Body)
		}
	}
}

func TestLogSelfCallFilters(t *testing.T) {
	f := newLogAccessFixture(t)
	owner := f.user(t, "log-owner", model.RoleCommonUser)
	other := f.user(t, "log-other", model.RoleCommonUser)
	const requestID, protocol = "call-fixture", "anthropic_messages"
	billing := &model.LogBilling{Status: "settled", InputTokens: 18, OutputTokens: 5, ReservedAmount: 30_000_000, AdditionalAmount: 12_000_000, SettledAmount: 42_000_000}
	match := model.Log{
		UserId: owner.Id, Username: owner.Username, Type: model.LogTypeConsume,
		RequestId: requestID, Protocol: protocol, Outcome: "succeeded",
		ModelName: "internal-model", RequestedModel: "public-model",
		ChannelId: 17, Group: "internal-group", ActorId: other.Id,
		Attempts: []model.LogAttempt{{ChannelId: 17, ChannelName: "private-channel", Outcome: "succeeded"}},
		Amount:   42_000_000, Billing: billing,
	}
	otherCall := match
	otherCall.UserId, otherCall.Username = other.Id, other.Username
	logs := []model.Log{
		match, otherCall,
		{UserId: owner.Id, Type: model.LogTypeConsume, RequestId: requestID + "-suffix", Protocol: protocol, Outcome: "succeeded"},
		{UserId: owner.Id, Type: model.LogTypeConsume, RequestId: requestID, Protocol: "gemini", Outcome: "succeeded"},
		{UserId: owner.Id, Type: model.LogTypeCallResult, RequestId: requestID, Protocol: protocol, Outcome: "failed"},
		{UserId: owner.Id, Type: model.LogTypeTest, RequestId: requestID, Protocol: protocol, Outcome: "succeeded"},
	}
	if err := f.logDB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}

	path := "/api/log/self?category=call&request_id=" + requestID + "&protocol=" + protocol + "&outcome="
	ownerSession := f.login(t, owner)
	_, data := f.call(t, ownerSession, http.MethodGet, path+"succeeded", "", http.StatusOK, true)
	rows := decodeLogAccessData[[]model.Log](t, data)
	if len(rows) != 1 {
		t.Fatalf("expected one matching personal call, got %s", data)
	}
	row := rows[0]
	if row.UserId != owner.Id || row.Type != model.LogTypeConsume || row.RequestId != requestID || row.Protocol != protocol || row.Outcome != "succeeded" {
		t.Errorf("unexpected personal call %s", data)
	}
	if row.Id != 0 || row.ChannelId != 0 || row.Group != "" || len(row.Attempts) != 0 || row.ActorId != 0 || row.ModelName != match.RequestedModel {
		t.Errorf("personal call exposed internal routing or admin fields: %s", data)
	}
	if row.Amount != match.Amount || !reflect.DeepEqual(row.Billing, billing) {
		t.Errorf("personal call lost billing information: %s", data)
	}

	_, data = f.call(t, ownerSession, http.MethodGet, path+"failed", "", http.StatusOK, true)
	rows = decodeLogAccessData[[]model.Log](t, data)
	if len(rows) != 1 || rows[0].Type != model.LogTypeCallResult || rows[0].Outcome != "failed" {
		t.Errorf("expected the failed call result, got %s", data)
	}
}

func TestLogCleanupRequiresCurrentRoot(t *testing.T) {
	f := newLogAccessFixture(t)
	admin := f.user(t, "log-admin", model.RoleAdminUser)
	root := f.user(t, "log-root", model.RoleRootUser)
	const cutoff = 100
	logs := []model.Log{
		{Type: model.LogTypeConsume, CreatedAt: cutoff - 1, RequestId: "old-charge"},
		{Type: model.LogTypeCallResult, CreatedAt: cutoff - 1, RequestId: "old-failure"},
		{Type: model.LogTypeConsume, CreatedAt: cutoff, RequestId: "at-cutoff"},
		{Type: model.LogTypeCallResult, CreatedAt: cutoff + 1, RequestId: "new-call"},
		{Type: model.LogTypeTopup, CreatedAt: cutoff - 1, RequestId: "old-quota"},
		{Type: model.LogTypeTest, CreatedAt: cutoff - 1, RequestId: "old-channel"},
	}
	audit := []model.AuditLog{
		{Category: model.AuditCategorySecurity, CreatedTime: cutoff - 1, Action: "password_login", Result: model.AuditResultSuccess},
		{Category: model.AuditCategoryOperation, CreatedTime: cutoff - 1, Action: "user_update", Result: model.AuditResultSuccess},
	}
	if err := f.logDB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.logDB.Create(&audit).Error; err != nil {
		t.Fatal(err)
	}

	rootSession := f.login(t, root)
	path := fmt.Sprintf("/api/admin/log/?category=call&target_timestamp=%d", cutoff)
	f.call(t, f.login(t, admin), http.MethodDelete, path, "", http.StatusOK, false)
	f.call(t, rootSession, http.MethodDelete, fmt.Sprintf("/api/admin/log/?target_timestamp=%d", cutoff), "", http.StatusOK, false)
	_, data := f.call(t, rootSession, http.MethodDelete, path, "", http.StatusOK, true)
	if count := decodeLogAccessData[int](t, data); count != 2 {
		t.Errorf("purged %d rows, want 2 old calls", count)
	}

	if err := f.db.Model(&root).UpdateColumn("role", model.RoleAdminUser).Error; err != nil {
		t.Fatal(err)
	}
	// This cutoff would delete the boundary row if the saved root role still granted access.
	stalePath := fmt.Sprintf("/api/admin/log/?category=call&target_timestamp=%d", cutoff+1)
	f.call(t, rootSession, http.MethodDelete, stalePath, "", http.StatusForbidden, false)

	var remaining []string
	if err := f.logDB.Model(&model.Log{}).Order("id").Pluck("request_id", &remaining).Error; err != nil {
		t.Fatal(err)
	}
	want := []string{"at-cutoff", "new-call", "old-quota", "old-channel"}
	if !reflect.DeepEqual(remaining, want) {
		t.Errorf("remaining logs = %v, want %v", remaining, want)
	}
	var auditCount int64
	if err := f.logDB.Model(&model.AuditLog{}).Where("id IN ?", []int64{audit[0].ID, audit[1].ID}).Count(&auditCount).Error; err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Errorf("only %d of 2 preexisting audit rows survived call cleanup", auditCount)
	}
}

func TestLogRetentionSettings(t *testing.T) {
	f := newLogAccessFixture(t)
	root := f.systemToken(t, f.user(t, "log-root", model.RoleRootUser))
	const path = "/api/admin/log/retention"
	_, data := f.call(t, root, http.MethodGet, path, "", http.StatusOK, true)
	assertLogRetentionDays(t, data, map[string]int{"call": 0, "quota": 0, "channel": 0, "security": 0, "operation": 0})

	const fourCategories = `{"call":0,"quota":30,"channel":3650,"security":90`
	want := map[string]int{"call": 0, "quota": 30, "channel": 3650, "security": 90, "operation": 180}
	_, data = f.call(t, root, http.MethodPut, path, fourCategories+`,"operation":180}`, http.StatusOK, true)
	assertLogRetentionDays(t, data, want)

	for _, tc := range []struct{ name, suffix string }{
		{"missing category", `}`},
		{"unknown category", `,"unexpected":180}`},
		{"extra category", `,"operation":180,"unexpected":180}`},
		{"negative days", `,"operation":-1}`},
		{"above maximum", `,"operation":3651}`},
		{"fractional days", `,"operation":1.5}`},
		{"string days", `,"operation":"180"}`},
		{"null days", `,"operation":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.call(t, root, http.MethodPut, path, fourCategories+tc.suffix, http.StatusBadRequest, false)
		})
	}
	_, data = f.call(t, root, http.MethodGet, path, "", http.StatusOK, true)
	assertLogRetentionDays(t, data, want)
	var stored model.Option
	if err := f.db.Take(&stored, model.Option{Key: model.LogRetentionOption}).Error; err != nil {
		t.Fatal(err)
	}
	assertLogRetentionDays(t, json.RawMessage(stored.Value), want)
}

func TestLogRuntimeDiagnostics(t *testing.T) {
	f := newLogAccessFixture(t)
	admin := f.user(t, "log-admin", model.RoleAdminUser)
	root := f.systemToken(t, f.user(t, "log-root", model.RoleRootUser))
	const path = "/api/admin/log/runtime"
	const code, message = "upstream_request_failed", "Unable to reach upstream"
	failedAttempt := model.LogAttempt{ChannelId: 17, Outcome: "failed", HTTPStatus: http.StatusBadGateway, ErrorCode: code, ErrorMessage: message}
	retry := model.Log{
		UserId: admin.Id, RequestId: "retry-call", Type: model.LogTypeConsume, Outcome: "succeeded", HTTPStatus: http.StatusOK,
		Content: "private billing note", TokenName: "private token label", Billing: &model.LogBilling{Status: "settled", SettledAmount: 42_000_000},
		Attempts: []model.LogAttempt{failedAttempt, {ChannelId: 18, Outcome: "succeeded", HTTPStatus: http.StatusOK}},
	}
	failure := model.Log{
		UserId: admin.Id, RequestId: "failed-call", Type: model.LogTypeCallResult, Outcome: "failed",
		HTTPStatus: http.StatusBadGateway, ErrorCode: code, ErrorMessage: message,
	}
	logs := []model.Log{
		retry, failure,
		{RequestId: "retry-call-suffix", Type: model.LogTypeCallResult, Outcome: "failed", ErrorCode: code},
		{RequestId: "healthy-call", Type: model.LogTypeConsume, Outcome: "succeeded"},
	}
	if err := f.logDB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}

	f.call(t, f.login(t, admin), http.MethodGet, path+"?request_id="+retry.RequestId, "", http.StatusOK, false)
	f.call(t, root, http.MethodGet, path, "", http.StatusBadRequest, false)
	f.call(t, root, http.MethodGet, path+"?request_id="+strings.Repeat("x", 129), "", http.StatusBadRequest, false)
	for _, want := range []model.Log{retry, failure} {
		t.Run(want.RequestId, func(t *testing.T) {
			_, data := f.call(t, root, http.MethodGet, path+"?request_id="+want.RequestId, "", http.StatusOK, true)
			rows := decodeLogAccessData[[]model.Log](t, data)
			if len(rows) != 1 || rows[0].RequestId != want.RequestId {
				t.Fatalf("expected one diagnostic for %s, got %s", want.RequestId, data)
			}
			row := rows[0]
			if row.Content != "" || row.TokenName != "" || row.Billing != nil {
				t.Errorf("runtime log exposed content, token label, or billing: %s", data)
			}
			if row.Outcome != want.Outcome || row.HTTPStatus != want.HTTPStatus || row.ErrorCode != want.ErrorCode ||
				row.ErrorMessage != want.ErrorMessage || !reflect.DeepEqual(row.Attempts, want.Attempts) {
				t.Errorf("runtime log lost diagnostic details: %s", data)
			}
		})
	}
	_, data := f.call(t, root, http.MethodGet, path+"?request_id=healthy-call", "", http.StatusOK, true)
	if rows := decodeLogAccessData[[]model.Log](t, data); rows == nil || len(rows) != 0 {
		t.Errorf("expected an empty diagnostic list for the healthy call, got %s", data)
	}
}

func TestMoneyTopUpRelaySettlementAndRefund(t *testing.T) {
	f := newLogAccessFixture(t)
	if err := f.db.AutoMigrate(&model.Token{}, &model.Channel{}, &model.Ability{}, &model.RelayCharge{}); err != nil {
		t.Fatal(err)
	}
	SetRelayRouter(f.engine)

	const modelName, relayPath = "wallet-fixture-model", "/v1/chat/completions"
	const charge = 2_000_000 // 0.02
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != relayPath || r.Header.Get("Authorization") != "Bearer fixture-provider-key" {
			t.Errorf("unexpected loopback upstream request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"id":"fixture","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"mock failure","type":"invalid_request_error","code":"fixture_failure"}}`)
	}))
	t.Cleanup(upstream.Close)
	oldClient, oldGroups := client.HTTPClient, billingratio.GroupRatio2JSONString()
	oldSQLite, oldPostgres := common.UsingSQLite, common.UsingPostgreSQL
	oldCache, oldApprox := config.MemoryCacheEnabled, config.ApproximateTokenEnabled
	oldLog, oldRetry := config.LogConsumeEnabled, config.RetryTimes
	client.HTTPClient = upstream.Client()
	client.HTTPClient.Timeout = 3 * time.Second
	common.UsingSQLite, common.UsingPostgreSQL = true, false
	config.MemoryCacheEnabled, config.ApproximateTokenEnabled = false, true
	config.LogConsumeEnabled, config.RetryTimes = true, 0
	t.Cleanup(func() {
		if err := f.db.Exec("DELETE FROM options").Error; err != nil {
			t.Error(err)
		}
		model.InitOptionMap()
		if err := billingratio.UpdateGroupRatioByJSONString(oldGroups); err != nil {
			t.Error(err)
		}
		client.HTTPClient = oldClient
		common.UsingSQLite, common.UsingPostgreSQL = oldSQLite, oldPostgres
		config.MemoryCacheEnabled, config.ApproximateTokenEnabled = oldCache, oldApprox
		config.LogConsumeEnabled, config.RetryTimes = oldLog, oldRetry
	})
	if err := model.UpdateOption("GroupRatio", `{"default":1}`); err != nil {
		t.Fatal(err)
	}
	channel := model.Channel{Type: channeltype.OpenAI, Name: "wallet upstream", Group: "default", Models: modelName, BaseURL: &upstream.URL, Key: "fixture-provider-key"}
	if err := channel.Insert(); err != nil {
		t.Fatal(err)
	}
	price := 0.02
	if _, err := model.UpdateModelPrice(model.ModelPrice{
		ModelName: modelName, ChannelType: channel.Type,
		ModelPriceRates: model.ModelPriceRates{TokenPrices: model.TokenPrices{RequestPrice: &price}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	owner := f.user(t, "wallet-owner", model.RoleCommonUser)
	ownerAuth := f.login(t, owner)
	adminAuth := f.login(t, f.user(t, "wallet-admin", model.RoleAdminUser))
	assertWallet := func(balance, spent string, requests int) {
		t.Helper()
		_, data := f.call(t, ownerAuth, http.MethodGet, "/api/user/self", "", http.StatusOK, true)
		row := decodeLogAccessData[struct {
			Balance      string `json:"balance"`
			Spent        string `json:"spent_amount"`
			RequestCount int    `json:"request_count"`
		}](t, data)
		if row.Balance != balance || row.Spent != spent || row.RequestCount != requests {
			t.Fatalf("wallet = %+v, want balance %q, spent %q and %d requests", row, balance, spent, requests)
		}
	}
	const topUpPath = "/api/admin/topup"
	topUpBody := fmt.Sprintf(`{"user_id":%d,"remark":"fixture top-up","amount":`, owner.Id)
	for _, invalid := range []string{`10`, `"1e1"`, `"0.000000001"`} {
		f.call(t, adminAuth, http.MethodPost, topUpPath, topUpBody+invalid+`}`, http.StatusOK, false)
	}
	assertWallet("0", "0", 0)
	f.call(t, adminAuth, http.MethodPost, topUpPath, topUpBody+`"10"}`, http.StatusOK, true)
	assertWallet("10", "0", 0)
	_, topUps := f.call(t, ownerAuth, http.MethodGet, "/api/log/self?category=quota&event=admin_topup", "", http.StatusOK, true)
	credits := decodeLogAccessData[[]model.Log](t, topUps)
	if len(credits) != 1 || credits[0].Amount != 1_000_000_000 || credits[0].AmountBefore == nil || *credits[0].AmountBefore != 0 ||
		credits[0].AmountAfter == nil || *credits[0].AmountAfter != 1_000_000_000 {
		t.Fatalf("expected one committed credit of 10, got %s", topUps)
	}
	_, audit := f.call(t, adminAuth, http.MethodGet, "/api/admin/audit/?action=user_quota_topup&result=success", "", http.StatusOK, true)
	events := decodeLogAccessData[[]model.AuditLog](t, audit)
	if len(events) != 1 || events[0].Route != topUpPath ||
		events[0].After == nil || events[0].After.AmountDelta == nil || *events[0].After.AmountDelta != credits[0].Amount {
		t.Fatalf("expected one successful top-up audit for %s with the credited amount: %s", topUpPath, audit)
	}

	const tokenPath = "/api/token/"
	_, created := f.call(t, ownerAuth, http.MethodPost, tokenPath, `{"name":"wallet-key","expired_time":-1,"remaining_amount":"4"}`, http.StatusOK, true)
	token := decodeLogAccessData[model.Token](t, created)
	if token.Key == "" || token.RemainingAmount != 400_000_000 || token.UnlimitedQuota {
		t.Fatalf("expected a finite token with 4 remaining: %s", created)
	}
	for _, want := range []struct {
		httpStatus int
		logType    int
		status     string
		billed     string
		refunded   string
	}{
		{http.StatusOK, model.LogTypeConsume, "settled", "0.02", "0"},
		{http.StatusBadRequest, model.LogTypeCallResult, "refunded", "0", "0.02"},
	} {
		req := httptest.NewRequest(http.MethodPost, relayPath, strings.NewReader(`{"model":"`+modelName+`","messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		waitForRelayTestSettlements(t)
		if w.Code != want.httpStatus {
			t.Fatalf("relay returned HTTP %d, want %d: %s", w.Code, want.httpStatus, w.Body)
		}
		assertWallet("9.98", "0.02", 1)
		_, data := f.call(t, ownerAuth, http.MethodGet, fmt.Sprintf("%s%d", tokenPath, token.Id), "", http.StatusOK, true)
		row := decodeLogAccessData[model.Token](t, data)
		if row.RemainingAmount != 398_000_000 || row.SpentAmount != charge {
			t.Errorf("finite token did not keep the net charge of 0.02: %s", data)
		}
		requestID := w.Header().Get(helper.RequestIdKey)
		if requestID == "" {
			t.Fatal("relay response has no request ID")
		}
		_, data = f.call(t, ownerAuth, http.MethodGet, "/api/log/self?category=call&request_id="+requestID, "", http.StatusOK, true)
		rows := decodeLogAccessData[[]model.Log](t, data)
		if len(rows) != 1 || rows[0].Type != want.logType || rows[0].Amount.String() != want.billed || rows[0].Billing == nil ||
			rows[0].Billing.Status != want.status || rows[0].Billing.ReservedAmount != charge ||
			rows[0].Billing.SettledAmount.String() != want.billed || rows[0].Billing.RefundedAmount.String() != want.refunded {
			t.Errorf("expected one %s call log (charged %s, refunded %s): %s", want.status, want.billed, want.refunded, data)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("loopback upstream received %d calls, want 2", got)
	}
	savedChannel, err := model.GetChannelById(channel.Id, false)
	if err != nil || savedChannel.SpentAmount != charge {
		t.Errorf("channel did not keep exactly one charge: %+v (%v)", savedChannel, err)
	}
}

const logAccessPassword = "local-log-test-password"

type logAccessFixture struct {
	db, logDB    *gorm.DB
	engine       *gin.Engine
	passwordHash string
}

type logAccessAuth struct {
	cookie *http.Cookie
	token  string
}

func newLogAccessDB(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "fixture.sqlite")), &gorm.Config{})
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

func newLogAccessFixture(t *testing.T) *logAccessFixture {
	t.Helper()
	db := newLogAccessDB(t, &model.User{}, &model.SystemToken{}, &model.Option{})
	logDB := newLogAccessDB(t, &model.Log{}, &model.AuditLog{})
	hash, err := common.Password2Hash(logAccessPassword)
	if err != nil {
		t.Fatal(err)
	}

	oldDB, oldLogDB, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	oldLogin := config.PasswordLoginEnabled
	oldAPI, oldCritical := config.GlobalApiRateLimitNum, config.CriticalRateLimitNum
	config.OptionMapRWMutex.Lock()
	oldOptions := config.OptionMap
	config.OptionMap = make(map[string]string)
	config.OptionMapRWMutex.Unlock()
	model.DB, model.LOG_DB, common.RedisEnabled = db, logDB, false
	config.PasswordLoginEnabled = true
	// Keep repeated test requests independent of the process-wide rate limiter.
	config.GlobalApiRateLimitNum, config.CriticalRateLimitNum = 0, 0
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLogDB, oldRedis
		config.PasswordLoginEnabled = oldLogin
		config.GlobalApiRateLimitNum, config.CriticalRateLimitNum = oldAPI, oldCritical
		config.OptionMapRWMutex.Lock()
		config.OptionMap = oldOptions
		config.OptionMapRWMutex.Unlock()
	})

	engine := gin.New()
	engine.Use(middleware.RequestId(), sessions.Sessions("session", cookie.NewStore([]byte("isolated-log-access-cookie-secret"))))
	SetApiRouter(engine)
	return &logAccessFixture{db: db, logDB: logDB, engine: engine, passwordHash: hash}
}

func (f *logAccessFixture) user(t *testing.T, username string, role int) model.User {
	t.Helper()
	user := model.User{Username: username, Password: f.passwordHash, Role: role, AffCode: username}
	if err := f.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	return user
}

func (f *logAccessFixture) login(t *testing.T, user model.User) logAccessAuth {
	t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":%q}`, user.Username, logAccessPassword)
	w, _ := f.call(t, logAccessAuth{}, http.MethodPost, "/api/user/login", body, http.StatusOK, true)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected a login cookie for %s", user.Username)
	}
	return logAccessAuth{cookie: cookies[0]}
}

func (f *logAccessFixture) systemToken(t *testing.T, user model.User) logAccessAuth {
	t.Helper()
	token, err := model.CreateSystemToken(user.Id)
	if err != nil {
		t.Fatal(err)
	}
	return logAccessAuth{token: token.Token}
}

func (f *logAccessFixture) call(t *testing.T, auth logAccessAuth, method, path, body string, status int, success bool) (*httptest.ResponseRecorder, json.RawMessage) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth.cookie != nil {
		req.AddCookie(auth.cookie)
	}
	if auth.token != "" {
		req.Header.Set("Authorization", "Bearer "+auth.token)
	}
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	var response struct {
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("%s %s returned invalid JSON (HTTP %d): %v", method, path, w.Code, err)
	}
	if w.Code != status || response.Success == nil || *response.Success != success {
		t.Fatalf("%s %s returned HTTP %d with %s, want HTTP %d and success=%t", method, path, w.Code, w.Body, status, success)
	}
	return w, response.Data
}

func decodeLogAccessData[T any](t *testing.T, data json.RawMessage) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode response data %s: %v", data, err)
	}
	return value
}

func assertLogRetentionDays(t *testing.T, data json.RawMessage, want map[string]int) {
	t.Helper()
	got := decodeLogAccessData[map[string]*int](t, data)
	if len(got) != len(want) {
		t.Fatalf("retention = %s, want %v", data, want)
	}
	for category, days := range want {
		if value := got[category]; value == nil || *value != days {
			t.Errorf("retention for %s should be %d days, got %s", category, days, data)
		}
	}
}
