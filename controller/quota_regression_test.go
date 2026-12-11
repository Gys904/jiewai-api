package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/blacklist"
	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/common/money"
	"jiewai-api/middleware"
	"jiewai-api/model"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	relaymodel "jiewai-api/relay/model"
)

func TestAdminUserBalanceUpdate(t *testing.T) {
	const originalBalance = 600_000_000 // 6
	const rejectBalanceWrite = `CREATE TRIGGER reject_balance_write BEFORE UPDATE OF balance ON users
		BEGIN SELECT RAISE(ABORT, 'unexpected balance write'); END`
	const normalizeBalance = `CREATE TRIGGER normalize_balance AFTER UPDATE OF balance ON users
		WHEN NEW.balance = 500000000 BEGIN UPDATE users SET balance = 800000000 WHERE id = NEW.id; END`

	tests := []struct {
		name        string
		balanceJSON string
		trigger     string
		self        bool
		wantFailure bool
		wantBalance money.Amount
	}{
		{name: "explicit zero", balanceJSON: `,"balance":"0"`, wantBalance: 0},
		{name: "explicit positive", balanceJSON: `,"balance":"9"`, wantBalance: 900_000_000},
		{name: "explicit negative", balanceJSON: `,"balance":"-0.01"`, wantBalance: -1_000_000},
		{name: "same value", balanceJSON: `,"balance":"6"`, wantBalance: originalBalance},
		{name: "omitted balance", trigger: rejectBalanceWrite, wantBalance: originalBalance},
		{name: "null balance is not a decimal string", balanceJSON: `,"balance":null`, trigger: rejectBalanceWrite, wantFailure: true, wantBalance: originalBalance},
		{name: "database adjusts balance", balanceJSON: `,"balance":"5"`, trigger: normalizeBalance, wantBalance: 800_000_000},
		{name: "balance write fails", balanceJSON: `,"balance":"0"`, trigger: rejectBalanceWrite, wantFailure: true, wantBalance: originalBalance},
		{name: "self update ignores balance", balanceJSON: `,"balance":"9"`, trigger: rejectBalanceWrite, self: true, wantBalance: originalBalance},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, logDB := setupMoneyTestDBs(t)
			user := model.User{
				Username: "customer", DisplayName: "Original", Password: "stored-hash", Balance: originalBalance, SpentAmount: 20_000_000,
			}
			if err := db.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { blacklist.UnbanUser(user.Id) })
			if tt.trigger != "" {
				if err := db.Exec(tt.trigger).Error; err != nil {
					t.Fatal(err)
				}
			}

			caller := model.User{Id: user.Id + 1, Role: model.RoleAdminUser}
			handler := UpdateUser
			target := "/api/user/"
			if tt.self {
				caller = user
				handler = UpdateSelf
				target = "/api/user/self"
			}
			body := fmt.Sprintf(`{"id":%d,"display_name":"Changed","status":%d,"spent_amount":"13"%s}`, user.Id, model.UserStatusDisabled, tt.balanceJSON)
			response := callMoneyTestHandler[moneyTestResponse](t, handler, httptest.NewRequest(http.MethodPut, target, strings.NewReader(body)), caller)
			if response.Success != !tt.wantFailure {
				t.Fatalf("success = %t, want %t (message: %s)", response.Success, !tt.wantFailure, response.Message)
			}

			saved, err := model.GetUserById(user.Id, true)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Balance != tt.wantBalance || saved.SpentAmount != user.SpentAmount {
				t.Errorf("persisted balance/spent = %s/%s, want %s/%s", saved.Balance, saved.SpentAmount, tt.wantBalance, user.SpentAmount)
			}
			if saved.Password != user.Password {
				t.Error("omitted password changed")
			}
			wantName := "Changed"
			if tt.wantFailure {
				wantName = user.DisplayName
			}
			if saved.DisplayName != wantName {
				t.Errorf("display name = %q, want %q", saved.DisplayName, wantName)
			}
			wantStatus := model.UserStatusDisabled
			if tt.self || tt.wantFailure {
				wantStatus = model.UserStatusEnabled
			}
			if saved.Status != wantStatus || blacklist.IsUserBanned(user.Id) != (wantStatus == model.UserStatusDisabled) {
				t.Errorf("persisted status = %d, banned = %t, want status %d", saved.Status, blacklist.IsUserBanned(user.Id), wantStatus)
			}

			var audit []model.Log
			if err := logDB.Find(&audit).Error; err != nil {
				t.Fatal(err)
			}
			if tt.wantBalance == originalBalance {
				if len(audit) != 0 {
					t.Errorf("unexpected audit log: %+v", audit)
				}
				return
			}
			if len(audit) != 1 {
				t.Fatalf("got %d audit rows, want 1", len(audit))
			}
			entry := audit[0]
			if entry.UserId != user.Id || entry.ActorId != caller.Id || entry.Type != model.LogTypeManage || entry.Event != "admin_adjustment" {
				t.Errorf("unexpected audit row %+v", entry)
			}
			if entry.AmountBefore == nil || *entry.AmountBefore != originalBalance || entry.AmountAfter == nil ||
				*entry.AmountAfter != tt.wantBalance || entry.Amount != tt.wantBalance-originalBalance {
				t.Errorf("unexpected audit amount, want balance %s to %s with signed change %s: %+v",
					user.Balance, tt.wantBalance, tt.wantBalance-originalBalance, entry)
			}
		})
	}
}

func TestLogStatAmountScopes(t *testing.T) {
	_, logDB := setupMoneyTestDBs(t)
	caller := model.User{Id: 7, Username: "current", Role: model.RoleCommonUser}
	logs := []model.Log{
		{UserId: caller.Id, Username: "former", Type: model.LogTypeConsume, Amount: 5_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeConsume, Amount: 7_000_000, ChannelId: 2, CreatedAt: 200, ModelName: "model", TokenName: "token"},
		{UserId: 8, Username: "current", Type: model.LogTypeConsume, Amount: 11_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeTopup, Amount: 1_000_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeManage, Amount: -50_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeSystem, Amount: 100_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeTest, Amount: 20_000_000, ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
	}
	if err := logDB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		handler    gin.HandlerFunc
		target     string
		wantAmount string
	}{
		{"self total follows user ID across rename", GetLogsSelfStat, "/api/log/self/stat?type=1&username=current", "0.12"},
		{"self filters", GetLogsSelfStat, "/api/log/self/stat?start_timestamp=200&end_timestamp=200&model_name=model&token_name=token&channel=2", "0.07"},
		{"self empty total", GetLogsSelfStat, "/api/log/self/stat?model_name=missing", "0"},
		{"admin exact username and channel", GetLogsStat, "/api/log/stat?type=1&username=current&channel=1", "0.11"},
		{"admin without username", GetLogsStat, "/api/log/stat?channel=1", "0.16"},
		{"admin test type still counts consumption", GetLogsStat, "/api/log/stat?type=5", "0.23"},
		{"self test type still counts consumption", GetLogsSelfStat, "/api/log/self/stat?type=5", "0.12"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := callMoneyTestHandler[moneyTestResponse](t, tt.handler, httptest.NewRequest(http.MethodGet, tt.target, nil), caller)
			if !response.Success || response.Data.Amount != tt.wantAmount {
				t.Errorf("response = %+v, want success with amount %q", response, tt.wantAmount)
			}
		})
	}
}

func TestLogListQuotaCategory(t *testing.T) {
	_, logDB := setupMoneyTestDBs(t)
	oldItemsPerPage := config.ItemsPerPage
	config.ItemsPerPage = 2
	t.Cleanup(func() { config.ItemsPerPage = oldItemsPerPage })

	caller := model.User{Id: 7, Username: "current", Role: model.RoleCommonUser}
	logs := []model.Log{
		{UserId: caller.Id, Username: "former", Type: model.LogTypeTopup, Content: "self topup", ChannelId: 1, CreatedAt: 100, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeManage, Content: "self manage", ChannelId: 2, CreatedAt: 200, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeSystem, Content: "self system", ChannelId: 1, CreatedAt: 300, ModelName: "other-model", TokenName: "other-token"},
		{UserId: 8, Username: "current", Type: model.LogTypeTopup, Content: "other topup", ChannelId: 1, CreatedAt: 200, ModelName: "model", TokenName: "token"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeConsume, Content: "consume"},
		{UserId: caller.Id, Username: "current", Type: model.LogTypeTest, Content: "test"},
	}
	if err := logDB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		handler gin.HandlerFunc
		target  string
		want    []string
	}{
		{"admin first quota page", GetAllLogs, "/api/log/?category=quota&type=0", []string{"other topup", "self system"}},
		{"admin second quota page", GetAllLogs, "/api/log/?category=quota&type=0&p=1", []string{"self manage", "self topup"}},
		{"self first quota page", GetUserLogs, "/api/log/self?category=quota&type=0", []string{"self system", "self manage"}},
		{"self second quota page", GetUserLogs, "/api/log/self?category=quota&type=0&p=1", []string{"self topup"}},
		{"admin topup filter", GetAllLogs, "/api/log/?category=quota&type=1", []string{"other topup", "self topup"}},
		{"self manage filter", GetUserLogs, "/api/log/self?category=quota&type=3", []string{"self manage"}},
		{"self system filter", GetUserLogs, "/api/log/self?category=quota&type=4", []string{"self system"}},
		{"admin date and other filters", GetAllLogs, "/api/log/?category=quota&type=0&username=current&model_name=model&token_name=token&start_timestamp=200&end_timestamp=200&channel=1", []string{"other topup"}},
		{"self date and other filters", GetUserLogs, "/api/log/self?category=quota&type=0&model_name=model&token_name=token&start_timestamp=200&end_timestamp=200", []string{"self manage"}},
		{"admin legacy all types", GetAllLogs, "/api/log/?type=0", []string{"test", "consume"}},
		{"self legacy all types", GetUserLogs, "/api/log/self?type=0", []string{"test", "consume"}},
		{"admin channel test filter", GetAllLogs, "/api/log/?type=5", []string{"test"}},
		{"self usage filter", GetUserLogs, "/api/log/self?type=2", []string{"consume"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := callMoneyTestHandler[logListTestResponse](t, tt.handler, httptest.NewRequest(http.MethodGet, tt.target, nil), caller)
			if !response.Success {
				t.Fatalf("expected successful log list: %+v", response)
			}
			if len(response.Data) != len(tt.want) {
				t.Fatalf("got %d logs, want %d: %+v", len(response.Data), len(tt.want), response.Data)
			}
			for i, want := range tt.want {
				if response.Data[i].Content != want {
					t.Errorf("log %d content = %q, want %q", i, response.Data[i].Content, want)
				}
			}
		})
	}
}

func TestLogListRejectsInvalidCategory(t *testing.T) {
	endpoints := []struct {
		target  string
		handler gin.HandlerFunc
	}{
		{"/api/log/", GetAllLogs},
		{"/api/log/self", GetUserLogs},
	}
	queries := []string{
		"category=quota&type=2",
		"category=quota&type=5",
		"category=quota&type=6",
		"category=quota&type=-1",
		"category=quota&type=invalid",
		"category=unknown&type=0",
	}
	for _, endpoint := range endpoints {
		for _, query := range queries {
			target := endpoint.target + "?" + query
			t.Run(target, func(t *testing.T) {
				response := callMoneyTestHandler[moneyTestResponse](t, endpoint.handler, httptest.NewRequest(http.MethodGet, target, nil), model.User{Id: 7})
				if response.Success || response.Message == "" {
					t.Fatalf("expected a failure response for %s: %+v", target, response)
				}
			})
		}
	}
}

const (
	moneyTestPrimaryHost  = "primary.relay.test"
	moneyTestFallbackHost = "fallback.relay.test"
)

func TestRelayRefundsAmountOnTransportFailure(t *testing.T) {
	recorder := runRelayAmountFailure(t, false, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("mock upstream transport failure")
	}, moneyTestPrimaryHost, moneyTestFallbackHost)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("HTTP status = %d, want %d (body: %s)", recorder.Code, http.StatusInternalServerError, recorder.Body)
	}
	assertRelayTestError(t, recorder.Body.String(), "do_request_failed")
}

func TestRelayRefundsAmountOnPartialStream(t *testing.T) {
	const chunk = `{"choices":[{"index":0,"delta":{"content":"partial reply"},"finish_reason":null}]}`
	recorder := runRelayAmountFailure(t, true, func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: " + chunk + "\n\n")),
		}, nil
	}, moneyTestPrimaryHost)

	if recorder.Code != http.StatusOK || recorder.Result().Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected a committed SSE response, got HTTP %d with headers %v", recorder.Code, recorder.Result().Header)
	}
	events := strings.Split(recorder.Body.String(), "\n\n")
	if len(events) != 3 || events[0] != "data: "+chunk || !strings.HasPrefix(events[1], "data: ") || events[2] != "" {
		t.Fatalf("expected the partial chunk and a single SSE error frame, got %q", recorder.Body.String())
	}
	assertRelayTestError(t, strings.TrimPrefix(events[1], "data: "), "stream_interrupted")
}

func assertRelayTestError(t *testing.T, payload, wantCode string) {
	t.Helper()
	var response struct {
		Error relaymodel.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(payload), &response); err != nil {
		t.Fatalf("invalid relay error payload %q: %v", payload, err)
	}
	if response.Error.Code != wantCode {
		t.Fatalf("relay error code = %v, want %q (payload: %s)", response.Error.Code, wantCode, payload)
	}
}

type moneyTestTransport func(*http.Request) (*http.Response, error)

func (f moneyTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func runRelayAmountFailure(t *testing.T, stream bool, upstream moneyTestTransport, wantHosts ...string) *httptest.ResponseRecorder {
	t.Helper()
	db, logDB := setupRelayPricingTestDBs(t)
	config.RetryTimes = 1

	const modelName = "gpt-4o"
	user := model.User{Username: "relay-customer", Group: "default", Balance: 1_000_000_000, SpentAmount: 17_000_000, RequestCount: 2}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token := model.Token{UserId: user.Id, Name: "relay-token", RemainingAmount: 800_000_000, SpentAmount: 31_000_000}
	if err := token.Insert(); err != nil {
		t.Fatal(err)
	}
	primaryURL, fallbackURL := "https://"+moneyTestPrimaryHost, "https://"+moneyTestFallbackHost
	primary := model.Channel{Type: channeltype.OpenAI, Name: "primary", Group: user.Group, Models: modelName, BaseURL: &primaryURL}
	fallback := primary
	fallback.Name, fallback.BaseURL = "fallback", &fallbackURL
	// The primary is already selected. Make only the fallback eligible for retry lookup.
	if err := db.Create(&primary).Error; err != nil {
		t.Fatal(err)
	}
	if err := fallback.Insert(); err != nil {
		t.Fatal(err)
	}
	input, output := 2.0, 6.0
	if _, err := model.UpdateModelPrice(model.ModelPrice{
		ModelName: modelName, ChannelType: channeltype.OpenAI,
		ModelPriceRates: model.ModelPriceRates{TokenPrices: model.TokenPrices{InputPrice: &input, OutputPrice: &output}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	loadLedger := func() (*model.User, *model.Token) {
		t.Helper()
		savedUser, err := model.GetUserById(user.Id, true)
		if err != nil {
			t.Fatal(err)
		}
		savedToken, err := model.GetTokenById(token.Id)
		if err != nil {
			t.Fatal(err)
		}
		return savedUser, savedToken
	}
	var attempts []string
	var attemptContexts []context.Context
	var reserved money.Amount
	client.HTTPClient = &http.Client{Transport: moneyTestTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		attempts = append(attempts, req.URL.Host)
		attemptContexts = append(attemptContexts, req.Context())
		savedUser, savedToken := loadLedger()
		debit := user.Balance - savedUser.Balance
		if len(attempts) == 1 {
			reserved = debit
		}
		if debit <= 0 || debit != reserved || savedToken.RemainingAmount != token.RemainingAmount-reserved ||
			savedUser.SpentAmount != user.SpentAmount || savedToken.SpentAmount != token.SpentAmount || savedUser.RequestCount != user.RequestCount {
			t.Errorf("attempt %d should hold %s from the wallet and token without recording spend: user %+v, token %+v",
				len(attempts), reserved, savedUser, savedToken)
		}
		channelID := primary.Id
		if req.URL.Host == moneyTestFallbackHost {
			channelID = fallback.Id
		}
		assertRelayDispatch(t, db, req, channelID, modelName, reserved)
		return upstream(req)
	})}

	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"stream":%t}`, modelName, stream)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(ctxkey.Id, user.Id)
	c.Set(ctxkey.TokenId, token.Id)
	c.Set(ctxkey.TokenName, token.Name)
	c.Set(ctxkey.Group, user.Group)
	middleware.SetupContextForSelectedChannel(c, &primary, modelName)
	original := c.Request
	Relay(c)

	if strings.Join(attempts, ",") != strings.Join(wantHosts, ",") {
		t.Errorf("upstream attempts = %v, want %v", attempts, wantHosts)
	}
	if c.Request != original || original.Context().Err() != nil {
		t.Error("relay did not restore the uncanceled original request")
	}
	for i, ctx := range attemptContexts {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("attempt %d context survived its handler: %v", i+1, ctx.Err())
		}
	}
	savedUser, savedToken := loadLedger()
	if savedUser.Balance != user.Balance || savedUser.SpentAmount != user.SpentAmount || savedUser.RequestCount != user.RequestCount {
		t.Errorf("stored user balance, spend, and requests = (%s, %s, %d), want (%s, %s, %d)",
			savedUser.Balance, savedUser.SpentAmount, savedUser.RequestCount, user.Balance, user.SpentAmount, user.RequestCount)
	}
	if savedToken.RemainingAmount != token.RemainingAmount || savedToken.SpentAmount != token.SpentAmount {
		t.Errorf("stored token remaining amount and spend = (%s, %s), want (%s, %s)",
			savedToken.RemainingAmount, savedToken.SpentAmount, token.RemainingAmount, token.SpentAmount)
	}
	var logs []model.Log
	if err := logDB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 0 {
		t.Errorf("failed relay recorded consumption: %+v", logs)
	}
	return recorder
}

func assertRelayDispatch(t *testing.T, db *gorm.DB, req *http.Request, channelID int, modelName string, held money.Amount) {
	t.Helper()
	if ctx := req.Context(); ctx.Done() == nil || ctx.Err() != nil {
		t.Errorf("outbound request has no live, cancellable context: %v", ctx.Err())
	}
	var charge model.RelayCharge
	if err := db.Take(&charge, "status = ?", "held").Error; err != nil || !charge.Dispatched ||
		charge.ChannelID != channelID || charge.ModelName != modelName || charge.HeldAmount != held {
		t.Errorf("dispatch did not have the committed hold for %s on channel %d: %+v (error: %v)", modelName, channelID, charge, err)
	}
}

func TestResponsesRoutingAndSettlement(t *testing.T) {
	db, logDB := setupRelayPricingTestDBs(t)
	if err := model.UpdateOption("GroupRatio", `{"response-group":2}`); err != nil {
		t.Fatal(err)
	}

	modelName := "gpt-4o"
	user := model.User{Username: "response-customer", Group: "response-group", Balance: 1_000_000_000}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token := model.Token{UserId: user.Id, Key: "localresponsesfixture", Models: &modelName, RemainingAmount: 800_000_000}
	if err := token.Insert(); err != nil {
		t.Fatal(err)
	}
	priority := int64(10)
	base, instructions := "https://responses.relay.test/v1", "channel instructions"
	mapping := `{"gpt-4o":"gpt-4o-mini"}`
	incompatible := model.Channel{Type: channeltype.Anthropic, Name: "higher priority", Group: user.Group,
		Models: modelName, ModelMapping: &mapping, Priority: &priority}
	if err := incompatible.Insert(); err != nil {
		t.Fatal(err)
	}
	channel := model.Channel{Type: channeltype.OpenAI, Name: "Responses", Group: user.Group, Models: modelName,
		BaseURL: &base, ModelMapping: &mapping, SystemPrompt: &instructions, Key: "fixtureupstream"}
	if err := channel.Insert(); err != nil {
		t.Fatal(err)
	}

	const nativeResponse = `{"id":"resp_fixture","object":"response","status":"completed","output":[],"usage":{"input_tokens":17,"output_tokens":7}}`
	attempts := 0
	client.HTTPClient = &http.Client{Transport: moneyTestTransport(func(req *http.Request) (*http.Response, error) {
		attempts++
		defer req.Body.Close()
		var body map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if req.URL.String() != base+"/responses" || req.Header.Get("Authorization") != "Bearer fixtureupstream" {
			t.Errorf("unexpected upstream URL or authorization: %s", req.URL)
		}
		for field, want := range map[string]string{"model": `"gpt-4o-mini"`, "instructions": `"channel instructions"`, "store": `false`, "input": `"hello"`, "tool_choice": `"auto"`} {
			if got := string(body[field]); got != want {
				t.Errorf("upstream field %s = %s, want %s", field, got, want)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(nativeResponse))}, nil
	})}

	router := gin.New()
	router.Use(moneyTestRequestIDs("responses"))
	router.POST("/v1/responses", middleware.RelayLog(), middleware.TokenAuth(), middleware.Distribute(), Relay)
	request := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	if w := request(`{"model":"unlisted","input":"hello"}`); w.Code != http.StatusForbidden {
		t.Fatalf("model restriction returned HTTP %d: %s", w.Code, w.Body)
	}
	for _, body := range []string{
		`{"model":"gpt-4o","previous_response_id":"resp_other","input":"hello"}`,
		`{"model":"gpt-4o","input":[{"id":"msg_other"}]}`,
		`{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_file","file_id":"file_other"}]}]}`,
		`{"model":"gpt-4o","input":"hello","tools":[{"type":"file_search","vector_store_ids":["vs_other"]}]}`,
	} {
		if w := request(body); w.Code != http.StatusBadRequest {
			t.Fatalf("stored reference returned HTTP %d: %s", w.Code, w.Body)
		}
	}
	const validRequest = `{"model":"gpt-4o","input":"hello","tool_choice":"auto","store":true}`
	w := request(validRequest)
	if w.Code != http.StatusServiceUnavailable || attempts != 0 {
		t.Fatalf("unpriced Responses returned HTTP %d with %d upstream attempts: %s", w.Code, attempts, w.Body)
	}
	assertRelayTestError(t, w.Body.String(), "model_price_not_configured")
	assertUnpricedRelayLog(t, logDB, w, channel.Id)
	if saved, err := model.GetUserById(user.Id, true); err != nil || saved.Balance != user.Balance || saved.SpentAmount != 0 || saved.RequestCount != 0 {
		t.Fatalf("unpriced Responses changed the user balance or counters: %+v, error = %v", saved, err)
	}
	if saved, err := model.GetTokenById(token.Id); err != nil || saved.RemainingAmount != token.RemainingAmount || saved.SpentAmount != 0 {
		t.Fatalf("unpriced Responses changed the token balance or counters: %+v, error = %v", saved, err)
	}

	otherMapping := `{"gpt-4o":"unpriced-deployment"}`
	unpriced := model.Channel{Type: channeltype.OpenAI, Name: "unpriced higher priority", Group: user.Group,
		Models: modelName, ModelMapping: &otherMapping, Priority: &priority, BaseURL: &base}
	if err := unpriced.Insert(); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cached   bool
		prices   string
		wantCost money.Amount
	}{
		// (17 * 0.25 + 7 * 0.75) * 2 / 1e6 = 0.000019, exactly 1,900 atoms.
		{prices: `,"input_price":0.25,"output_price":0.75`, wantCost: 1_900},
		{cached: true, wantCost: 1_900},
		// Input and output cost 0.34 and 0.14 atoms respectively; round their sum only once.
		{cached: true, prices: `,"input_price":0.0001,"output_price":0.0001`, wantCost: 1},
		{cached: true, prices: `,"input_price":0,"output_price":0`},
	}
	var total money.Amount
	version := ""
	for i, tc := range cases {
		if tc.prices != "" {
			body := fmt.Sprintf(`{"model_name":"gpt-4o-mini","channel_type":%d,"expected_version":%q%s}`, channeltype.OpenAI, version, tc.prices)
			version = putMoneyTestPrice(t, body, http.StatusOK).Version
			model.InitOptionMap()
		}
		config.MemoryCacheEnabled = tc.cached
		if tc.cached {
			model.InitChannelCache()
		}
		w := request(validRequest)
		if w.Code != http.StatusOK || w.Body.String() != nativeResponse || attempts != i+1 {
			t.Fatalf("cached=%v: HTTP %d, attempts=%d, body=%s", tc.cached, w.Code, attempts, w.Body)
		}
		waitForMoneyTestSettlements(t)
		total += tc.wantCost
		current, err := model.GetChannelById(channel.Id, false)
		if err != nil || current.SpentAmount != total {
			t.Fatalf("channel after request %d = %+v, want %s spent (error: %v)", i+1, current, total, err)
		}
	}
	savedUser, err := model.GetUserById(user.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	savedToken, err := model.GetTokenById(token.Id)
	if err != nil {
		t.Fatal(err)
	}
	if savedUser.Balance != user.Balance-total || savedUser.SpentAmount != total || savedUser.RequestCount != len(cases) ||
		savedToken.RemainingAmount != token.RemainingAmount-total || savedToken.SpentAmount != total {
		t.Fatalf("inconsistent settlement after %d requests costing %s: user %+v, token %+v", len(cases), total, savedUser, savedToken)
	}
	var logs []model.Log
	if err := logDB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != len(cases) {
		t.Fatalf("got %d Responses usage logs, want %d", len(logs), len(cases))
	}
	for i, entry := range logs {
		if entry.PromptTokens != 17 || entry.CompletionTokens != 7 || entry.ModelName != "gpt-4o-mini" || entry.ChannelId != channel.Id ||
			entry.Amount != cases[i].wantCost || entry.Billing == nil || entry.Billing.SettledAmount != cases[i].wantCost {
			t.Errorf("usage was not settled at the expected price: %+v", entry)
		}
	}
	free := logs[len(logs)-1].Billing
	if free == nil || free.Mode != "tokens" || free.Status != "settled" || free.ReservedAmount != 0 ||
		free.Prices == nil || free.Prices.InputPrice == nil || *free.Prices.InputPrice != 0 ||
		free.Prices.OutputPrice == nil || *free.Prices.OutputPrice != 0 {
		t.Errorf("zero price was not recorded as an explicit rate: %+v", free)
	}
}

func TestModelPricesPreserveLegacyExplicitRates(t *testing.T) {
	db, _ := setupMoneyTestDBs(t)
	if err := db.AutoMigrate(&model.Channel{}); err != nil {
		t.Fatal(err)
	}
	initMoneyTestOptions(t, db)

	mapping := `{"text-alias":"gpt-4o-mini","second-alias":"gpt-4o-mini","unused-alias":"unused-model"}`
	channels := []model.Channel{
		{Type: channeltype.OpenAI, Models: "text-alias,second-alias,legacy-fixed,dall-e-3,tts-1", ModelMapping: &mapping},
		{Type: channeltype.Anthropic, Models: "text-alias", ModelMapping: &mapping},
		{Type: channeltype.DeepL, Models: "deepl-en"},
		{Type: channeltype.OpenAI, Models: "disabled-model", Status: model.ChannelStatusManuallyDisabled},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	const oldText = `{"input_price":0.25,"output_price":0.75,"cache":{"read_price":0},"fast":{"input_price":1}}`
	const oldFixed = `{"input_price":2,"output_price":8,"request_price":0.00006}`
	legacyPrices := fmt.Sprintf(`{"%d:gpt-4o-mini":%s,"%d:legacy-fixed":%s}`, channeltype.OpenAI, oldText, channeltype.OpenAI, oldFixed)
	obsoleteRates := fmt.Sprintf(`{"gpt-4o-mini(%d)":9,"gpt-4o-mini(%d)":9}`, channeltype.OpenAI, channeltype.Anthropic)
	options := []model.Option{
		{Key: "ModelTokenPrices", Value: legacyPrices},
		{Key: "ModelRatio", Value: obsoleteRates},
		{Key: "CompletionRatio", Value: obsoleteRates},
	}
	if err := db.Create(&options).Error; err != nil {
		t.Fatal(err)
	}
	model.InitOptionMap()
	for _, key := range []string{"ModelRatio", "CompletionRatio"} {
		if _, ok := config.OptionMap[key]; ok {
			t.Errorf("obsolete option %q was loaded", key)
		}
		if err := model.UpdateOption(key, `{}`); err == nil {
			t.Errorf("obsolete option %q was accepted", key)
		}
	}

	response := callMoneyTestHandler[struct {
		Success bool              `json:"success"`
		Data    []json.RawMessage `json:"data"`
	}](t, GetModelPrices, httptest.NewRequest(http.MethodGet, moneyTestPricesPath, nil), model.User{Role: model.RoleRootUser})
	if !response.Success || len(response.Data) != 6 {
		t.Fatalf("unexpected enabled price catalog: %q", response.Data)
	}
	legacyVersion := fmt.Sprintf("%x", sha256.Sum256([]byte(oldText)))
	fixedVersion := fmt.Sprintf("%x", sha256.Sum256([]byte(oldFixed)))
	type modelKey struct {
		name        string
		channelType int
	}
	legacyTextKey := modelKey{"gpt-4o-mini", channeltype.OpenAI}
	legacyFixedKey := modelKey{"legacy-fixed", channeltype.OpenAI}
	unpriced := map[modelKey]string{
		{"gpt-4o-mini", channeltype.Anthropic}: "",
		{"dall-e-3", channeltype.OpenAI}:       "image",
		{"tts-1", channeltype.OpenAI}:          "speech",
		{"deepl-en", channeltype.DeepL}:        "translation",
	}
	seen := make(map[modelKey]bool)
	for _, raw := range response.Data {
		var row model.ModelPrice
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		key := modelKey{row.ModelName, row.ChannelType}
		if seen[key] {
			t.Fatalf("duplicate price catalog row: %s", raw)
		}
		seen[key] = true
		switch key {
		case legacyTextKey:
			if row.Version != legacyVersion || row.ModelPriceRates.Version() != legacyVersion ||
				row.CacheType != channeltype.CachePricingOpenAI || !row.SupportsRequestPrice || !row.SupportsFastPrice {
				t.Errorf("legacy text price changed: %s", raw)
			}
		case legacyFixedKey:
			if row.Version != fixedVersion || row.ModelPriceRates.Version() != fixedVersion || row.RequestPrice == nil || *row.RequestPrice != 0.00006 {
				t.Errorf("legacy fixed price changed: %s", raw)
			}
		default:
			wantHint, ok := unpriced[key]
			if !ok {
				t.Errorf("unexpected price catalog row: %s", raw)
				continue
			}
			if wantHint != "" && row.DefaultPriceType != wantHint {
				t.Errorf("price type for %s = %q, want %q", row.ModelName, row.DefaultPriceType, wantHint)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"input_price", "output_price", "request_price", "cache", "fast", "image_price", "speech_price", "transcription_price", "translation_price", "version"} {
				if _, ok := fields[field]; ok {
					t.Errorf("unpriced catalog row contains %q: %s", field, raw)
				}
			}
		}
	}

	put := func(version, prices string, wantStatus int) model.ModelPrice {
		t.Helper()
		body := fmt.Sprintf(`{"model_name":"gpt-4o-mini","channel_type":%d,"expected_version":%q,%s}`, channeltype.OpenAI, version, prices)
		return putMoneyTestPrice(t, body, wantStatus)
	}
	merged := put(legacyVersion, `"image_price":0`, http.StatusOK)
	if merged.Version == legacyVersion || merged.ImagePrice == nil || *merged.ImagePrice != 0 {
		t.Fatalf("first save did not preserve the explicit zero image rate: %+v", merged)
	}
	if got := (model.ModelPriceRates{TokenPrices: merged.TokenPrices}).Version(); got != legacyVersion {
		t.Errorf("image save changed the existing text rates: %+v", merged.TokenPrices)
	}
	// The first save used the legacy version displayed by GET. A second editor with
	// that version must reload before changing any rate on the same row.
	put(legacyVersion, `"image_price":1`, http.StatusConflict)
	updated := put(merged.Version, `"input_price":0,"output_price":4`, http.StatusOK)
	model.InitOptionMap()
	if rates, ok := model.GetModelPriceRates("gpt-4o-mini", channeltype.OpenAI); !ok || rates.Version() != updated.Version ||
		rates.InputPrice == nil || *rates.InputPrice != 0 || rates.OutputPrice == nil || *rates.OutputPrice != 4 || rates.ImagePrice == nil || *rates.ImagePrice != 0 {
		t.Errorf("text save lost the explicit image rate or failed to persist: %+v", rates)
	}
	if rates, ok := model.GetModelPriceRates("legacy-fixed", channeltype.OpenAI); !ok || rates.Version() != fixedVersion {
		t.Errorf("first save lost the unrelated legacy row: %+v", rates)
	}
	if _, ok := model.GetModelPriceRates("gpt-4o-mini", channeltype.Anthropic); ok {
		t.Error("an old ratio configured a price on another channel type")
	}
}

func TestTextCacheAndRequestPricing(t *testing.T) {
	db, logDB := setupRelayPricingTestDBs(t)
	if err := billingratio.UpdateGroupRatioByJSONString(`{"priced":2}`); err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "pricing-customer", Group: "priced", Balance: 1_000_000_000}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token := model.Token{UserId: user.Id, Key: "localpricingfixture", RemainingAmount: 500_000_000}
	if err := token.Insert(); err != nil {
		t.Fatal(err)
	}
	const base = "http://pricing.relay.test"
	models := map[int]string{channeltype.OpenAI: "gpt-fixture", channeltype.Anthropic: "claude-fixture", channeltype.Gemini: "gemini-fixture"}
	for channelType, modelName := range models {
		url := base
		channel := model.Channel{Type: channelType, Name: modelName, Group: user.Group, Models: modelName, BaseURL: &url, Key: "localmock"}
		if err := channel.Insert(); err != nil {
			t.Fatal(err)
		}
	}
	versions := map[int]string{}
	save := func(t *testing.T, channelType int, prices string, wantStatus int) {
		t.Helper()
		body := fmt.Sprintf(`{"model_name":%q,"channel_type":%d,"expected_version":%q%s}`,
			models[channelType], channelType, versions[channelType], prices)
		row := putMoneyTestPrice(t, body, wantStatus)
		if wantStatus == http.StatusOK {
			versions[channelType] = row.Version
			model.InitOptionMap()
		}
	}
	const tokens = `,"input_price":2,"output_price":8`
	save(t, channeltype.OpenAI, `,"input_price":2`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, "", http.StatusBadRequest)
	save(t, channeltype.Gemini, tokens+`,"cache":{"write_price":1}`, http.StatusBadRequest)
	save(t, channeltype.Gemini, tokens+`,"fast":{"input_price":2}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"cache":{},"fast":{"cache":{"read_price":-1}}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"fast":{"request_price":1}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, `,"request_price":1,"fast":{"input_price":2}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"fast":{"cache":{"write_price":2}}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"cache":{"long_write_price":-1}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"cache":{"read_price":-1}`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"cache":{},"request_price":1`, http.StatusBadRequest)
	save(t, channeltype.OpenAI, tokens+`,"cache":{"read_price":0}`, http.StatusOK)
	openAIVersion := versions[channeltype.OpenAI]
	versions[channeltype.OpenAI] = ""
	save(t, channeltype.OpenAI, `,"request_price":1`, http.StatusConflict)
	versions[channeltype.OpenAI] = openAIVersion
	save(t, channeltype.Anthropic, tokens, http.StatusOK)
	save(t, channeltype.Gemini, tokens+`,"cache":{"read_price":0.5}`, http.StatusOK)

	const chat = "/v1/chat/completions"
	const responses = "/v1/responses"
	const embeddings = "/v1/embeddings"
	const moderations = "/v1/moderations"
	router := gin.New()
	for _, path := range []string{chat, responses, embeddings, moderations} {
		router.POST(path, middleware.TokenAuth(), middleware.Distribute(), Relay)
	}
	const chatChoice = `"choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]`
	const chatUsage = `"usage":{"prompt_tokens":17,"completion_tokens":7,"total_tokens":24,"prompt_tokens_details":{"cached_tokens":5}}`
	const response = `{"object":"response","status":"completed","output":[],"usage":{"input_tokens":17,"output_tokens":7,"input_tokens_details":{"cached_tokens":5}}}`
	const claudeUsage = `"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":30,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":15}`
	const claude = `{"type":"message","id":"msg_fixture","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{` + claudeUsage + `}}`
	const claudeRates = tokens + `,"cache":{"read_price":0,"write_price":3,"long_write_price":6}`
	const chatFinal = "data: {\"choices\":[{\"index\":0,\"finish_reason\":\"stop\"}]}\n\n"
	const claudeSSE = `data: {"type":"message_start","message":` + claude + "}\n\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10,"cache_read_input_tokens":30}}` + "\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	const responsesSSE = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + response + "}\n\n"
	const openAIWriteUsage = `"cached_tokens":5,"cache_write_tokens":7`
	const openAIWriteSplit = openAIWriteUsage + `,"cache_write_tokens_details":{"ttl_30m_tokens":3,"ttl_12h_tokens":4}`
	const openAIWritePrices = tokens + `,"cache":{"read_price":0,"write_price":3,"long_write_price":5}`
	chatWriteUsage := strings.Replace(chatUsage, `"cached_tokens":5`, openAIWriteUsage, 1)
	responseWithWrites := strings.Replace(response, `"cached_tokens":5`, openAIWriteSplit, 1)
	const gemini = `{"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":70,"toolUsePromptTokenCount":10,"cachedContentTokenCount":30,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":90}}`
	const geminiSSE = `data: {"candidates":[{"content":{"parts":[{"text":"answer"}]}}],"usageMetadata":{"promptTokenCount":70,"cachedContentTokenCount":30}}` + "\n\n" +
		`data: {"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"toolUsePromptTokenCount":10,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":90}}` + "\n\n"
	const done = "data: [DONE]\n\n"
	const fastTokenPrices = tokens + `,"cache":{"write_price":3,"long_write_price":5},"fast":{"input_price":4,"cache":{"read_price":0,"long_write_price":6}}`
	const fastFixedPrices = `,"request_price":0.00006,"fast":{"request_price":0.00011}`
	responseFast := strings.Replace(responseWithWrites, `"status":"completed"`, `"status":"completed","service_tier":"priority"`, 1)
	responseStandard := strings.Replace(responseFast, `"service_tier":"priority"`, `"service_tier":"default"`, 1)
	claudeFast := strings.Replace(claude, `"usage":{`, `"usage":{"speed":"fast",`, 1)
	claudeStandardStream := strings.Replace(claudeSSE, claude, claudeFast, 1)
	claudeStandardStream = strings.Replace(claudeStandardStream, `"usage":{"output_tokens":10`, `"usage":{"speed":"standard","output_tokens":10`, 1)
	// These prices use group ratio 2: each unit of the per-million rate costs 200 atoms per token.
	const flatCharge = 12_000     // 0.00006 * 2
	const fastFlatCharge = 22_000 // 0.00011 * 2
	const outputOnly = `,"input_price":0,"output_price":8`
	const cappedClaude = `{"type":"message","id":"msg_fixture","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":17,"output_tokens":10}}`
	const cappedGemini = `{"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":10,"totalTokenCount":30}}`
	tests := []struct {
		name, path, body, prices, note     string
		changePrice, requestTier, wireTier string
		capFields, wantUsageSource         string
		channelType, wireCap               int
		stream, allowFast, fail            bool
		want, hold                         money.Amount
	}{
		{name: "OpenAI cache free and in-flight price update", path: chat, body: "{" + chatChoice + "," + chatUsage + "}", channelType: channeltype.OpenAI, changePrice: tokens + `,"cache":{"read_price":99}`, want: 16_000, note: "普通输入 12，缓存读取 5"},
		{name: "Chat SSE with terminal usage", path: chat, body: chatFinal + "data: {\"choices\":[]," + chatUsage + "}\n\n" + done, channelType: channeltype.OpenAI, stream: true, prices: tokens + `,"cache":{"read_price":0}`, want: 16_000},
		{name: "split usage without total retains cache discount", path: chat, body: "{" + chatChoice + "," + strings.Replace(chatUsage, `,"total_tokens":24`, "", 1) + "}", channelType: channeltype.OpenAI, want: 16_000, note: "普通输入 12，缓存读取 5", wantUsageSource: "upstream"},
		{name: "Responses JSON", path: responses, body: response, channelType: channeltype.OpenAI, want: 16_000},
		{name: "Responses SSE", path: responses, body: responsesSSE, channelType: channeltype.OpenAI, stream: true, want: 16_000},
		{name: "invalid detail uses aggregate", path: chat, body: "{" + chatChoice + "," + strings.Replace(chatUsage, `"cached_tokens":5`, `"cached_tokens":"invalid"`, 1) + "}", channelType: channeltype.OpenAI, want: 18_000, note: "缓存明细无效"},
		{name: "missing detail uses aggregate", path: responses, body: strings.Replace(response, `,"input_tokens_details":{"cached_tokens":5}`, "", 1), channelType: channeltype.OpenAI, want: 18_000, note: "上游未提供缓存明细"},
		{name: "legacy read-only price inherits input for writes", path: chat, body: "{" + chatChoice + "," + chatWriteUsage + "}", channelType: channeltype.OpenAI, want: 16_000},
		{name: "Chat JSON cache writes", path: chat, body: "{" + chatChoice + "," + chatWriteUsage + "}", channelType: channeltype.OpenAI, prices: openAIWritePrices, want: 17_400, note: "缓存写入 7，12 小时写入 0"},
		{name: "Chat SSE cache writes", path: chat, body: chatFinal + "data: {\"choices\":[]," + chatWriteUsage + "}\n\n" + done, channelType: channeltype.OpenAI, stream: true, want: 17_400},
		{name: "Responses JSON cache write TTLs", path: responses, body: responseWithWrites, channelType: channeltype.OpenAI, want: 19_000, note: "缓存写入 3，12 小时写入 4"},
		{name: "Responses SSE cache write TTLs", path: responses, body: strings.Replace(responsesSSE, response, responseWithWrites, 1), channelType: channeltype.OpenAI, stream: true, want: 19_000},
		{name: "overlapping prefixes retain valid reads", path: chat, body: "{" + chatChoice + "," + strings.Replace(chatWriteUsage, `"cache_write_tokens":7`, `"cache_write_tokens":15`, 1) + "}", channelType: channeltype.OpenAI, want: 16_000, note: "缓存读写超过输入总量"},
		{name: "invalid TTL split retains write total", path: responses, body: strings.Replace(responseWithWrites, `{"ttl_30m_tokens":3,"ttl_12h_tokens":4}`, `"invalid"`, 1), channelType: channeltype.OpenAI, want: 17_400, note: "缓存写入时长明细无效"},
		{name: "explicit zero 12-hour price stays free", path: responses, body: responseWithWrites, channelType: channeltype.OpenAI, prices: tokens + `,"cache":{"read_price":0,"write_price":3,"long_write_price":0}`, want: 15_000},
		{name: "Claude before opt in", path: chat, body: claude, channelType: channeltype.Anthropic, want: 56_000},
		{name: "Claude write total and TTLs", path: chat, body: claude, channelType: channeltype.Anthropic, prices: claudeRates, want: 77_000, note: "缓存写入 5，1 小时写入 15"},
		{name: "Claude SSE cumulative", path: chat, body: claudeSSE, channelType: channeltype.Anthropic, stream: true, want: 77_000},
		{name: "Claude blank prices inherit", path: chat, body: claude, channelType: channeltype.Anthropic, prices: tokens + `,"cache":{}`, want: 76_000},
		{name: "Gemini cache excludes tool prompts", path: chat, body: gemini, channelType: channeltype.Gemini, want: 39_000},
		{name: "Gemini SSE preserves early cache counts", path: chat, body: geminiSSE, channelType: channeltype.Gemini, stream: true, want: 39_000},
		{name: "Gemini can't assign tool prompts to cache", path: chat, body: strings.Replace(gemini, `"cachedContentTokenCount":30`, `"cachedContentTokenCount":75`, 1), channelType: channeltype.Gemini, want: 48_000, note: "缓存明细无效"},
		{name: "fixed JSON without usage", path: chat, body: "{" + chatChoice + "}", channelType: channeltype.OpenAI, prices: `,"request_price":0.00006`, hold: flatCharge, want: flatCharge, note: "计费次数 1"},
		{name: "fixed SSE without usage", path: chat, body: chatFinal + done, channelType: channeltype.OpenAI, stream: true, hold: flatCharge, want: flatCharge, note: "计费次数 1"},
		{name: "fixed Responses ignores token quantity", path: responses, body: responsesSSE, channelType: channeltype.OpenAI, stream: true, hold: flatCharge, want: flatCharge},
		{name: "fixed Responses terminal incomplete", path: responses, body: strings.Replace(response, `"completed"`, `"incomplete"`, 1), channelType: channeltype.OpenAI, hold: flatCharge, note: "请求未完成"},
		{name: "fixed fee refunded after interrupted stream", path: chat, body: `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n", channelType: channeltype.OpenAI, stream: true, hold: flatCharge, fail: true},
		{name: "fixed zero remains free", path: chat, body: "{" + chatChoice + "}", channelType: channeltype.OpenAI, prices: `,"request_price":0`, note: "计费次数 1"},
		{
			name: "Fast filtered by channel cannot be charged", path: responses, body: responseFast,
			channelType: channeltype.OpenAI, prices: fastTokenPrices, requestTier: "fast", want: 21_000,
			note: "出站档位 标准，回包档位 Fast，计费档位 标准",
		},
		{
			name: "Fast response uses frozen price and cache overrides", path: responses, body: responseFast,
			channelType: channeltype.OpenAI, requestTier: "fast", wireTier: "priority", allowFast: true, want: 21_800,
			changePrice: tokens + `,"cache":{"write_price":50},"fast":{"input_price":30,"cache":{"read_price":5}}`,
			note:        "出站档位 Fast，回包档位 Fast，计费档位 Fast",
		},
		{
			name: "Responses terminal downgrade uses frozen standard cache price", path: responses,
			body:        `data: {"type":"response.created","response":` + responseFast + "}\n\n" + strings.Replace(responsesSSE, response, responseStandard, 1),
			channelType: channeltype.OpenAI, prices: fastTokenPrices, stream: true, requestTier: "priority", wireTier: "priority", allowFast: true, want: 21_000,
			changePrice: tokens + `,"cache":{"read_price":99},"fast":{"input_price":30}`,
			note:        "出站档位 Fast，回包档位 标准，计费档位 标准",
		},
		{
			name: "unconfirmed Fast inherits effective standard cache prices", path: responses, body: responseWithWrites,
			channelType: channeltype.OpenAI, prices: tokens + `,"cache":{"write_price":3,"long_write_price":5},"fast":{"input_price":4}`,
			requestTier: "fast", wireTier: "priority", allowFast: true, want: 23_000,
			note: "出站档位 Fast，回包档位 上游未确认，计费档位 Fast",
		},
		{
			name: "Claude Fast long cache override is free", path: chat, body: claudeFast,
			channelType: channeltype.Anthropic, prices: claudeRates + `,"fast":{"output_price":10,"cache":{"long_write_price":0}}`,
			requestTier: "priority", wireTier: "fast", allowFast: true, want: 63_000, note: "计费档位 Fast",
		},
		{
			name: "Claude final usage speed downgrades", path: chat, body: claudeStandardStream,
			channelType: channeltype.Anthropic, requestTier: "fast", wireTier: "fast", allowFast: true, stream: true, want: 77_000,
			note: "出站档位 Fast，回包档位 标准，计费档位 标准",
		},
		{
			name: "Fast fixed charge without usage", path: chat, body: "{" + chatChoice + `,"service_tier":"priority"}`,
			channelType: channeltype.OpenAI, prices: fastFixedPrices, requestTier: "fast", wireTier: "priority", allowFast: true, hold: fastFlatCharge, want: fastFlatCharge,
			note: "计费次数 1",
		},
		{
			name: "Fast reservation refunded on truncated Chat stream", path: chat,
			body:        `data: {"choices":[{"index":0,"delta":{"content":"partial"}}],"service_tier":"priority"}` + "\n\n",
			channelType: channeltype.OpenAI, stream: true, requestTier: "priority", wireTier: "priority", allowFast: true, hold: fastFlatCharge, fail: true,
		},
		{
			name: "Fast zero still reserves the possible standard downgrade", path: chat,
			body: "{" + chatChoice + `,"service_tier":"priority"}`, channelType: channeltype.OpenAI,
			prices: `,"request_price":0.00006,"fast":{"request_price":0}`, requestTier: "fast", wireTier: "priority", allowFast: true,
			hold: flatCharge, note: "按次单价 0",
		},
		{name: "Claude forwards modern cap and reserves it", path: chat, body: cappedClaude, channelType: channeltype.Anthropic, prices: outputOnly, capFields: `,"max_completion_tokens":48`, wireCap: 48, hold: 76_800, want: 16_000},
		{name: "Claude uses smaller modern cap", path: chat, body: cappedClaude, channelType: channeltype.Anthropic, capFields: `,"max_tokens":80,"max_completion_tokens":32`, wireCap: 32, hold: 51_200, want: 16_000},
		{name: "Gemini uses smaller legacy cap", path: chat, body: cappedGemini, channelType: channeltype.Gemini, prices: outputOnly, capFields: `,"max_tokens":40,"max_completion_tokens":70`, wireCap: 40, hold: 64_000, want: 16_000},
		{name: "Claude without a cap keeps default and hold buffer", path: chat, body: cappedClaude, channelType: channeltype.Anthropic, wireCap: 4096, hold: 800_000, want: 16_000},
		{name: "converted fixed-price request still forwards cap", path: chat, body: cappedClaude, channelType: channeltype.Anthropic, prices: `,"request_price":0.00006`, capFields: `,"max_completion_tokens":24`, wireCap: 24, hold: flatCharge, want: flatCharge},
		{name: "batch embedding fallback counts each input", path: embeddings, body: `{"embeddings":[{"values":[0.1]},{"values":[0.2]}]}`, channelType: channeltype.Gemini, prices: tokens, hold: 200_800, want: 800, wantUsageSource: "estimated"},
		{name: "embedding upstream usage replaces the estimate", path: embeddings, body: `{"embeddings":[{"values":[0.1]},{"values":[0.2]}],"usageMetadata":{"promptTokenCount":6}}`, channelType: channeltype.Gemini, hold: 200_800, want: 2_400, wantUsageSource: "upstream"},
		{name: "embedding upstream zero returns the hold", path: embeddings, body: `{"embeddings":[{"values":[0.1]},{"values":[0.2]}],"usageMetadata":{"promptTokenCount":0}}`, channelType: channeltype.Gemini, hold: 200_800, want: 0, wantUsageSource: "upstream"},
		{name: "batch moderation fallback counts each input", path: moderations, body: `{"results":[{"flagged":false},{"flagged":false}]}`, channelType: channeltype.OpenAI, prices: tokens, hold: 200_800, want: 800, wantUsageSource: "estimated"},
	}
	var total money.Amount
	var requests int
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.prices != "" {
				save(t, tc.channelType, tc.prices, http.StatusOK)
			}
			if tc.requestTier != "" {
				cfg := fmt.Sprintf(`{"allow_fast":%t}`, tc.allowFast)
				if err := db.Model(&model.Channel{}).Where("type = ?", tc.channelType).Update("config", cfg).Error; err != nil {
					t.Fatal(err)
				}
			}
			client.HTTPClient = &http.Client{Transport: moneyTestTransport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				if req.URL.Host != "pricing.relay.test" {
					t.Errorf("unexpected upstream %s", req.URL)
				}
				if tc.requestTier != "" || tc.wireCap > 0 {
					var sent struct {
						ServiceTier string `json:"service_tier"`
						Speed       string `json:"speed"`
						MaxTokens   int    `json:"max_tokens"`
						Generation  struct {
							MaxOutputTokens int `json:"maxOutputTokens"`
						} `json:"generation_config"`
					}
					if err := json.NewDecoder(req.Body).Decode(&sent); err != nil {
						t.Fatal(err)
					}
					if tc.requestTier != "" {
						wantTier, wantSpeed := tc.wireTier, ""
						if tc.channelType == channeltype.Anthropic {
							wantTier, wantSpeed = "", tc.wireTier
						}
						if sent.ServiceTier != wantTier || sent.Speed != wantSpeed {
							t.Errorf("sent tier = %q and speed = %q, want %q and %q", sent.ServiceTier, sent.Speed, wantTier, wantSpeed)
						}
					}
					if tc.wireCap > 0 {
						got := sent.MaxTokens
						if tc.channelType == channeltype.Gemini {
							got = sent.Generation.MaxOutputTokens
						}
						if got != tc.wireCap {
							t.Errorf("upstream output cap = %d, want %d", got, tc.wireCap)
						}
					}
				}
				if tc.hold > 0 {
					held, err := model.GetTokenById(token.Id)
					if err != nil || held.RemainingAmount != token.RemainingAmount-total-tc.hold || held.SpentAmount != total {
						t.Errorf("token before upstream = %+v (%v), want %s reserved and %s spent", held, err, tc.hold, total)
					}
				}
				if tc.changePrice != "" {
					save(t, tc.channelType, tc.changePrice, http.StatusOK)
				}
				contentType := "application/json"
				if tc.stream {
					contentType = "text/event-stream"
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			input := `"messages":[{"role":"user","content":"hello"}]`
			switch tc.path {
			case responses:
				input = `"input":"hello"`
			case embeddings, moderations:
				input = `"input":["alpha","bravo"]`
			}
			if tc.requestTier != "" {
				input += fmt.Sprintf(`,"service_tier":%q`, tc.requestTier)
			}
			input += tc.capFields
			body := fmt.Sprintf(`{"model":%q,"stream":%t,%s}`, models[tc.channelType], tc.stream, input)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"code":"stream_interrupted"`) != tc.fail {
				t.Fatalf("relay returned HTTP %d: %s", w.Code, w.Body)
			}
			if !tc.fail {
				requests++
				total += tc.want
			}
			waitForMoneyTestSettlements(t)
			savedUser, err := model.GetUserById(user.Id, true)
			if err != nil || savedUser.Balance != user.Balance-total || savedUser.SpentAmount != total || savedUser.RequestCount != requests {
				t.Fatalf("unexpected user balance after %d calls costing %s: %+v (error: %v)", requests, total, savedUser, err)
			}
			savedToken, err := model.GetTokenById(token.Id)
			if err != nil || savedToken.RemainingAmount != token.RemainingAmount-total || savedToken.SpentAmount != total {
				t.Fatalf("unexpected token balance after spending %s: %+v (error: %v)", total, savedToken, err)
			}
			var spent money.Amount
			if err := db.Model(&model.Channel{}).Select("COALESCE(SUM(spent_amount), 0)").Scan(&spent).Error; err != nil || spent != total {
				t.Fatalf("channel spend = %s, want %s (error: %v)", spent, total, err)
			}
			var logs []model.Log
			if err := logDB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error; err != nil {
				t.Fatal(err)
			}
			if len(logs) != requests {
				t.Fatalf("%d billing logs for %d settled requests", len(logs), requests)
			}
			if !tc.fail && (logs[requests-1].Amount != tc.want || !strings.Contains(logs[requests-1].Content, tc.note)) {
				t.Fatalf("expected amount %s and %q in billing log, got %+v", tc.want, tc.note, logs[requests-1])
			}
			if tc.wantUsageSource != "" {
				bill := logs[requests-1].Billing
				if bill == nil || bill.UsageSource != tc.wantUsageSource {
					t.Errorf("billing usage source = %+v, want %q", bill, tc.wantUsageSource)
				}
			}
		})
	}
}

func TestTextContextTierCrossesThresholdAndRecoversSavedPrice(t *testing.T) {
	for _, tc := range []struct {
		name           string
		input, minimum int64
		amount         money.Amount
		recover        bool
	}{
		{"below the threshold returns unused hold", 19, 0, 3_100, false},
		{"at the threshold keeps the in-flight price through recovery", 20, 20, 8_200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, logDB := setupRelayPricingTestDBs(t)
			if err := model.UpdateOption("GroupRatio", `{"context-pricing":1}`); err != nil {
				t.Fatal(err)
			}
			// With this prompt's estimate (8), the buffer (11) reaches only 19.
			config.ReservationTokenBuffer = 11
			const held money.Amount = 4_600
			const modelName = "context-fixture"
			const base = "https://context.relay.test"
			user := model.User{Username: "context-customer", Group: "context-pricing", Balance: 100_000}
			if err := db.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			token := model.Token{UserId: user.Id, Key: "localcontextpricingfixture", RemainingAmount: 80_000}
			if err := token.Insert(); err != nil {
				t.Fatal(err)
			}
			url := base
			channel := model.Channel{Type: channeltype.OpenAI, Name: modelName, Group: user.Group, Models: modelName, BaseURL: &url, Key: "localmock"}
			if err := channel.Insert(); err != nil {
				t.Fatal(err)
			}
			const basePrice = `{"model_name":"context-fixture","channel_type":%d,"expected_version":%q,"input_price":2,"output_price":4,"cache":{"read_price":1},"context_tiers":[%s]}`
			original := putMoneyTestPrice(t, fmt.Sprintf(basePrice, channel.Type, "", `{"min_input_tokens":20,"input_price":5,"output_price":6,"cache":{"read_price":3}}`), http.StatusOK)
			calls := 0
			client.HTTPClient = &http.Client{Transport: moneyTestTransport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				calls++
				assertRelayDispatch(t, db, req, channel.Id, modelName, held)
				if tc.recover {
					putMoneyTestPrice(t, fmt.Sprintf(basePrice, channel.Type, original.Version, `{"min_input_tokens":20,"input_price":99}`), http.StatusOK)
					if err := db.Exec(`CREATE TRIGGER block_context_settlement BEFORE UPDATE OF spent_amount ON channels
						BEGIN SELECT RAISE(ABORT, 'fixture settlement error'); END`).Error; err != nil {
						t.Fatal(err)
					}
				}
				body := fmt.Sprintf(`{"choices":[{"index":0,"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":15}}}`, tc.input)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			engine := gin.New()
			engine.Use(moneyTestRequestIDs("context-tier"))
			engine.POST("/v1/chat/completions", middleware.RelayLog(), middleware.TokenAuth(), middleware.Distribute(), Relay)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"context-fixture","max_tokens":2,"messages":[{"role":"user","content":"hello"}]}`))
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("relay returned HTTP %d: %s", w.Code, w.Body)
			}
			waitForMoneyTestSettlements(t)
			if tc.recover {
				var saved model.RelayCharge
				if err := db.Take(&saved, "status = ?", "settlement_pending").Error; err != nil || saved.ActualAmount != tc.amount {
					t.Fatalf("saved amount = %s (%v), want %s", saved.ActualAmount, err, tc.amount)
				}
				if err := db.Exec("DROP TRIGGER block_context_settlement").Error; err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 2; i++ {
					if err := model.RecoverRelayCharges(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
			}
			if calls != 1 {
				t.Fatalf("upstream called %d times, want one", calls)
			}
			updatedUser, err := model.GetUserById(user.Id, true)
			if err != nil || updatedUser.Balance != user.Balance-tc.amount || updatedUser.SpentAmount != tc.amount || updatedUser.RequestCount != 1 {
				t.Fatalf("wallet was not settled once: %+v (%v)", updatedUser, err)
			}
			updatedToken, err := model.GetTokenById(token.Id)
			if err != nil || updatedToken.RemainingAmount != token.RemainingAmount-tc.amount || updatedToken.SpentAmount != tc.amount {
				t.Fatalf("key was not settled once: %+v (%v)", updatedToken, err)
			}
			var logs []model.Log
			if err := logDB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error; err != nil || len(logs) != 1 {
				t.Fatalf("expected one consumption entry: %+v (%v)", logs, err)
			}
			billing := logs[0].Billing
			if billing == nil || billing.Context == nil || billing.Prices == nil || billing.Context.InputTokens != tc.input ||
				billing.Context.MinInputTokens != tc.minimum || billing.Context.Source != "upstream" || billing.Prices.Version != original.Version ||
				billing.ReservedAmount != held || billing.SettledAmount != tc.amount {
				t.Fatalf("wrong billing snapshot: %+v", billing)
			}
		})
	}
}

func TestMediaRelayRequiresExplicitModePrice(t *testing.T) {
	const (
		transcription    = "/v1/audio/transcriptions"
		audioTranslation = "/v1/audio/translations"
		base             = "https://media.relay.test"
		audio            = "fixture audio bytes"
		unicodeInput     = "A猫\U00010437"
	)
	checkAudio := func(t *testing.T, req *http.Request) {
		t.Helper()
		if got := req.FormValue("model"); got != "whisper-1" {
			t.Errorf("upstream audio model = %q, want whisper-1", got)
		}
		if got := req.FormValue("response_format"); got != "json" {
			t.Errorf("upstream response_format = %q, want json", got)
		}
		if got := req.FormValue("prompt"); got != "fixture hint" {
			t.Errorf("upstream prompt = %q, want fixture hint", got)
		}
		file, header, err := req.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if data, err := io.ReadAll(file); err != nil || header.Filename != "fixture.wav" || string(data) != audio {
			t.Errorf("upstream file = %q (%s), error = %v", data, header.Filename, err)
		}
	}
	for _, tc := range []struct {
		name, path, modelName, upstreamModel string
		request, reply, contentType          string
		rejectedRequest                      string
		mode, unit, rateField                string
		channelType                          int
		amount                               money.Amount
		quantity                             int64
		unitPrice                            float64
		checkUpstream                        func(*testing.T, *http.Request)
	}{
		{
			name: "forwarded image count", path: "/v1/images/generations", modelName: "dall-e-2", upstreamModel: "dall-e-2",
			request: `{"model":"dall-e-2","prompt":"test image","size":"1024x1024","n":2}`,
			reply:   `{"created":1,"data":[{"b64_json":"YQ=="}]}`, contentType: "application/json",
			rateField: "image_price", unitPrice: 0.000007, mode: "images", unit: "image", quantity: 2, amount: 2_800,
			checkUpstream: func(t *testing.T, req *http.Request) {
				var sent struct{ N int }
				if err := json.NewDecoder(req.Body).Decode(&sent); err != nil || sent.N != 2 {
					t.Errorf("upstream image count = %d, error = %v", sent.N, err)
				}
			},
		},
		{
			name: "Zhipu accepts one and rejects unsupported batches", path: "/v1/images/generations", modelName: "cogview-alias", upstreamModel: "cogview-3-plus",
			request: `{"model":"cogview-alias","prompt":"test image"}`, rejectedRequest: `{"model":"cogview-alias","prompt":"test image","n":2}`,
			reply: `{"created":1,"data":[{"b64_json":"YQ=="}]}`, contentType: "application/json", channelType: channeltype.Zhipu,
			rateField: "image_price", unitPrice: 0.000007, mode: "images", unit: "image", quantity: 1, amount: 1_400,
		},
		{
			name: "speech Unicode code points", path: "/v1/audio/speech", modelName: "speech-alias", upstreamModel: "tts-1",
			request: `{"model":"speech-alias","input":"` + unicodeInput + `","voice":"alloy"}`,
			reply:   audio, contentType: "audio/mpeg",
			rateField: "speech_price", unitPrice: 3, mode: "characters", unit: "million_characters", quantity: 3, amount: 1_800,
			checkUpstream: func(t *testing.T, req *http.Request) {
				var body struct{ Model, Input string }
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Model != "tts-1" || body.Input != unicodeInput {
					t.Errorf("upstream speech request = %+v, error = %v", body, err)
				}
			},
		},
		{
			name: "transcription successful request", path: transcription, modelName: "audio-alias", upstreamModel: "whisper-1",
			reply: `{"text":"long transcription result"}`, contentType: "application/json", checkUpstream: checkAudio,
			rateField: "transcription_price", unitPrice: 0.000011, mode: "request", unit: "request", quantity: 1, amount: 2_200,
		},
		{
			name: "audio translation successful request", path: audioTranslation, modelName: "audio-alias", upstreamModel: "whisper-1",
			reply: `{"text":"short translation"}`, contentType: "application/json", checkUpstream: checkAudio,
			rateField: "transcription_price", unitPrice: 0.000011, mode: "request", unit: "request", quantity: 1, amount: 2_200,
		},
		{
			name: "DeepL submitted text", path: "/v1/chat/completions", modelName: "translation-alias", upstreamModel: "deepl-en",
			request: `{"model":"translation-alias","messages":[{"role":"system","content":"instruction"},{"role":"user","content":"` + unicodeInput + `"}]}`,
			reply:   `{"translations":[{"text":"translated"}]}`, contentType: "application/json", channelType: channeltype.DeepL,
			rateField: "translation_price", unitPrice: 2, mode: "characters", unit: "million_characters", quantity: 3, amount: 1_200,
			checkUpstream: func(t *testing.T, req *http.Request) {
				var body struct {
					Text       []string `json:"text"`
					TargetLang string   `json:"target_lang"`
				}
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Text) != 1 || body.Text[0] != unicodeInput || !strings.EqualFold(body.TargetLang, "en") {
					t.Errorf("upstream DeepL request = %+v, error = %v", body, err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, logDB := setupRelayPricingTestDBs(t)
			if err := model.UpdateOption("GroupRatio", `{"media":2}`); err != nil {
				t.Fatal(err)
			}
			user := model.User{Username: "media-customer", Group: "media", Balance: 1_000_000_000, SpentAmount: 17_000_000, RequestCount: 2}
			if err := db.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			allowed := tc.modelName
			token := model.Token{UserId: user.Id, Key: "localmediafixture", Models: &allowed, RemainingAmount: 800_000_000, SpentAmount: 31_000_000}
			if err := token.Insert(); err != nil {
				t.Fatal(err)
			}
			provider := tc.channelType
			if provider == 0 {
				provider = channeltype.OpenAI
			}
			url, mapping := base, fmt.Sprintf(`{%q:%q}`, tc.modelName, tc.upstreamModel)
			channel := model.Channel{Type: provider, Name: tc.name, Group: user.Group, Models: tc.modelName, BaseURL: &url, ModelMapping: &mapping, SpentAmount: 7_000_000}
			if err := channel.Insert(); err != nil {
				t.Fatal(err)
			}
			assertBalances := func(debit, settled money.Amount, requests int) {
				t.Helper()
				savedUser, err := model.GetUserById(user.Id, true)
				if err != nil || savedUser.Balance != user.Balance-debit || savedUser.SpentAmount != user.SpentAmount+settled || savedUser.RequestCount != user.RequestCount+requests {
					t.Errorf("unexpected user after debit %s, settlement %s and %d requests: %+v (error: %v)", debit, settled, requests, savedUser, err)
				}
				savedToken, err := model.GetTokenById(token.Id)
				if err != nil || savedToken.RemainingAmount != token.RemainingAmount-debit || savedToken.SpentAmount != token.SpentAmount+settled {
					t.Errorf("unexpected token after debit %s and settlement %s: %+v (error: %v)", debit, settled, savedToken, err)
				}
				savedChannel, err := model.GetChannelById(channel.Id, false)
				if err != nil || savedChannel.SpentAmount != channel.SpentAmount+settled {
					t.Errorf("unexpected channel after settlement %s: %+v (error: %v)", settled, savedChannel, err)
				}
			}
			priceBody := fmt.Sprintf(`{"model_name":%q,"channel_type":%d,`, tc.upstreamModel, provider)
			if provider != channeltype.DeepL {
				putMoneyTestPrice(t, priceBody+`"input_price":0,"output_price":0}`, http.StatusOK)
			}

			engine := gin.New()
			engine.Use(moneyTestRequestIDs("media"))
			engine.POST(tc.path, middleware.RelayLog(), middleware.TokenAuth(), middleware.Distribute(), Relay)
			request := func(body string) *httptest.ResponseRecorder {
				t.Helper()
				contentType := "application/json"
				if tc.path == transcription || tc.path == audioTranslation {
					body, contentType = moneyTestAudioBody(t, tc.modelName, audio)
				}
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
				req.Header.Set("Content-Type", contentType)
				req.Header.Set("Authorization", "Bearer sk-"+token.Key)
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				return w
			}
			var calls, replyStatus int
			var replyBody, replyContentType string
			client.HTTPClient = &http.Client{Transport: moneyTestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				defer req.Body.Close()
				if replyStatus == 0 {
					t.Error("unpriced request reached the mock upstream")
					return nil, errors.New("unexpected upstream request")
				}
				assertBalances(tc.amount, 0, 0)
				assertRelayDispatch(t, db, req, channel.Id, tc.upstreamModel, tc.amount)
				wantPath := tc.path
				switch provider {
				case channeltype.DeepL:
					wantPath = "/v2/translate"
				case channeltype.Zhipu:
					wantPath = "/api/paas/v4/images/generations"
				}
				if req.Method != http.MethodPost || req.URL.String() != base+wantPath {
					t.Errorf("upstream request = %s %s, want POST %s%s", req.Method, req.URL, base, wantPath)
				}
				if tc.checkUpstream != nil {
					tc.checkUpstream(t, req)
				}
				return &http.Response{
					StatusCode: replyStatus,
					Header:     http.Header{"Content-Type": {replyContentType}},
					Body:       io.NopCloser(strings.NewReader(replyBody)),
				}, nil
			})}

			w := request(tc.request)
			if w.Code != http.StatusServiceUnavailable || calls != 0 {
				t.Fatalf("unpriced request returned HTTP %d with %d upstream attempts: %s", w.Code, calls, w.Body)
			}
			assertRelayTestError(t, w.Body.String(), "model_price_not_configured")
			assertUnpricedRelayLog(t, logDB, w, channel.Id)
			assertBalances(0, 0, 0)

			row := putMoneyTestPrice(t, priceBody+fmt.Sprintf(`%q:%g}`, tc.rateField, tc.unitPrice), http.StatusOK)
			if tc.rejectedRequest != "" {
				w := request(tc.rejectedRequest)
				if w.Code != http.StatusBadRequest || calls != 0 {
					t.Fatalf("unsupported batch returned HTTP %d with %d upstream attempts: %s", w.Code, calls, w.Body)
				}
				assertRelayTestError(t, w.Body.String(), "n_not_within_range")
				var holds int64
				if err := db.Model(&model.RelayCharge{}).Count(&holds).Error; err != nil || holds != 0 {
					t.Fatalf("unsupported batch left %d reservations, error: %v", holds, err)
				}
				assertBalances(0, 0, 0)
			}
			replyStatus, replyBody, replyContentType = http.StatusBadRequest, `{"error":{"message":"fixture failure"}}`, "application/json"
			if tc.rateField == "image_price" {
				replyStatus, replyBody = http.StatusOK, `{"data":[]}`
			}
			w = request(tc.request)
			if w.Code < http.StatusBadRequest || calls != 1 {
				t.Fatalf("failed upstream returned HTTP %d with %d attempts: %s", w.Code, calls, w.Body)
			}
			if tc.rateField == "image_price" {
				if w.Code != http.StatusBadGateway {
					t.Fatalf("empty image response returned HTTP %d: %s", w.Code, w.Body)
				}
				assertRelayTestError(t, w.Body.String(), "empty_image_response")
			}
			assertBalances(0, 0, 0)

			replyStatus, replyBody, replyContentType = http.StatusOK, tc.reply, tc.contentType
			w = request(tc.request)
			if w.Code != http.StatusOK || calls != 2 {
				t.Fatalf("priced request returned HTTP %d with %d attempts: %s", w.Code, calls, w.Body)
			}
			if provider == channeltype.DeepL {
				if !strings.Contains(w.Body.String(), `"content":"translated"`) {
					t.Errorf("translated content was not returned: %s", w.Body)
				}
			} else if w.Body.String() != tc.reply {
				t.Errorf("relay body = %q, want %q", w.Body.String(), tc.reply)
			}
			waitForMoneyTestSettlements(t)
			assertBalances(tc.amount, tc.amount, 1)
			var logs []model.Log
			if err := logDB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error; err != nil || len(logs) != 1 {
				t.Fatalf("expected one consumption entry, got %+v (error: %v)", logs, err)
			}
			entry := logs[0]
			billing := entry.Billing
			if entry.ModelName != tc.upstreamModel || entry.RequestedModel != tc.modelName || entry.Amount != tc.amount ||
				billing == nil || billing.Status != "settled" || billing.Mode != tc.mode || billing.Quantity == nil || *billing.Quantity != tc.quantity ||
				billing.ReservedAmount != tc.amount || billing.SettledAmount != tc.amount || billing.Prices == nil || billing.Prices.Version != row.Version ||
				billing.Prices.Unit != tc.unit || billing.Prices.UnitPrice == nil || *billing.Prices.UnitPrice != tc.unitPrice {
				t.Errorf("unexpected media settlement: %+v, billing = %+v", entry, billing)
			}
		})
	}
}

func moneyTestAudioBody(t *testing.T, modelName, audio string) (body, contentType string) {
	t.Helper()
	var data strings.Builder
	writer := multipart.NewWriter(&data)
	if err := writer.WriteField("model", modelName); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("response_format", "json"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("prompt", "fixture hint"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "fixture.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, audio); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.String(), writer.FormDataContentType()
}

const moneyTestPricesPath = "/api/option/model_prices"

func putMoneyTestPrice(t *testing.T, body string, wantStatus int) model.ModelPrice {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, moneyTestPricesPath, strings.NewReader(body))
	c.Set(ctxkey.Role, model.RoleRootUser)
	UpdateModelPrice(c)
	if w.Code != wantStatus {
		t.Fatalf("price update returned %d, want %d: %s", w.Code, wantStatus, w.Body)
	}
	var reply struct {
		Success bool             `json:"success"`
		Data    model.ModelPrice `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Success != (wantStatus == http.StatusOK) || (reply.Success && reply.Data.Version == "") {
		t.Fatalf("unexpected price update response: %s (error: %v)", w.Body, err)
	}
	return reply.Data
}

func moneyTestRequestIDs(prefix string) gin.HandlerFunc {
	var requestNumber int
	return func(c *gin.Context) {
		requestNumber++
		id := fmt.Sprintf("%s-%d", prefix, requestNumber)
		c.Set(helper.RequestIdKey, id)
		c.Request = c.Request.WithContext(helper.SetRequestID(c.Request.Context(), id))
		c.Header(helper.RequestIdKey, id)
		c.Next()
	}
}

func assertUnpricedRelayLog(t *testing.T, db *gorm.DB, w *httptest.ResponseRecorder, channelID int) {
	t.Helper()
	requestID := w.Header().Get(helper.RequestIdKey)
	if requestID == "" {
		t.Fatal("relay response did not include a request ID")
	}
	var entries []model.Log
	if err := db.Where("request_id = ?", requestID).Find(&entries).Error; err != nil || len(entries) != 1 {
		t.Fatalf("expected one call result for %s, got %+v (error: %v)", requestID, entries, err)
	}
	entry := entries[0]
	if entry.Type != model.LogTypeCallResult || entry.ErrorCode != "model_price_not_configured" ||
		entry.HTTPStatus != http.StatusServiceUnavailable || entry.ChannelId != channelID || entry.Amount != 0 || len(entry.Attempts) != 1 {
		t.Fatalf("unexpected unpriced call result: %+v", entry)
	}
	attempt := entry.Attempts[0]
	if attempt.ReservedAmount != 0 || attempt.RefundedAmount != 0 || attempt.RefundFailed {
		t.Errorf("unpriced call reserved or refunded money: %+v", attempt)
	}
}

func waitForMoneyTestSettlements(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := model.WaitForRelaySettlements(ctx); err != nil {
		t.Fatalf("wait for relay settlement: %v", err)
	}
}

func setupRelayPricingTestDBs(t *testing.T) (db, logDB *gorm.DB) {
	t.Helper()
	db, logDB = setupMoneyTestDBs(t)
	if err := db.AutoMigrate(&model.Token{}, &model.Channel{}, &model.Ability{}); err != nil {
		t.Fatal(err)
	}
	oldClient := client.HTTPClient
	oldRedis, oldSQLite, oldPostgreSQL := common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL
	oldCache, oldApprox := config.MemoryCacheEnabled, config.ApproximateTokenEnabled
	oldLog, oldRetries, oldBuffer := config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer
	common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL = false, true, false
	config.MemoryCacheEnabled, config.ApproximateTokenEnabled = false, true
	config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer = true, 0, 500
	t.Cleanup(func() {
		client.HTTPClient = oldClient
		common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL = oldRedis, oldSQLite, oldPostgreSQL
		config.MemoryCacheEnabled, config.ApproximateTokenEnabled = oldCache, oldApprox
		config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer = oldLog, oldRetries, oldBuffer
	})
	initMoneyTestOptions(t, db)
	return db, logDB
}

func initMoneyTestOptions(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&model.Option{}); err != nil {
		t.Fatal(err)
	}
	oldOptions, oldGroups := config.OptionMap, billingratio.GroupRatio2JSONString()
	model.InitOptionMap()
	t.Cleanup(func() {
		if err := db.Exec("DELETE FROM options").Error; err != nil {
			t.Error(err)
		}
		model.InitOptionMap()
		config.OptionMap = oldOptions
		if err := billingratio.UpdateGroupRatioByJSONString(oldGroups); err != nil {
			t.Error(err)
		}
	})
}

func setupMoneyTestDBs(t *testing.T) (db, logDB *gorm.DB) {
	t.Helper()
	open := func(tables ...any) *gorm.DB {
		t.Helper()
		database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		if err != nil && strings.Contains(err.Error(), "go-sqlite3 requires cgo") {
			t.Skip("SQLite tests require CGO")
		}
		if err != nil {
			t.Fatal(err)
		}
		conn, err := database.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		})
		conn.SetMaxOpenConns(1)
		if err := database.AutoMigrate(tables...); err != nil {
			t.Fatal(err)
		}
		return database
	}
	db = open(&model.User{}, &model.RelayCharge{})
	logDB = open(&model.Log{})
	oldDB, oldLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, logDB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	return db, logDB
}

type moneyTestResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Amount string `json:"amount"`
	} `json:"data"`
}

type logListTestResponse struct {
	Success bool        `json:"success"`
	Message string      `json:"message"`
	Data    []model.Log `json:"data"`
}

func callMoneyTestHandler[T any](t *testing.T, handler gin.HandlerFunc, req *http.Request, caller model.User) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = req
	c.Set(ctxkey.Id, caller.Id)
	c.Set(ctxkey.Role, caller.Role)
	c.Set(ctxkey.Username, caller.Username)
	handler(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want %d (body: %s)", recorder.Code, http.StatusOK, recorder.Body)
	}
	var response T
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}
