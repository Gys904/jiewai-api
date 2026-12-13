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

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func TestRedemptionAmountAuditUsesPersistedBalance(t *testing.T) {
	db, logDB := setupMoneyTestDBs(t)
	if err := db.AutoMigrate(&model.Redemption{}); err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "credit-recipient", Password: "fixture", Balance: 100_000_000}
	redemption := model.Redemption{Key: "fixture-redemption-secret", Amount: 25_000_000}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&redemption).Error; err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TRIGGER normalize_redeem AFTER UPDATE OF balance ON users
		 WHEN NEW.balance = 125000000 BEGIN UPDATE users SET balance = 160000000 WHERE id = NEW.id; END`,
		`CREATE TRIGGER reject_redeem BEFORE UPDATE OF status ON redemptions
		 BEGIN SELECT RAISE(ABORT, 'fixture rejected redemption'); END`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}

	ctx := helper.SetRequestID(context.Background(), "redeem-fixture")
	if _, err := model.Redeem(ctx, redemption.Key, user.Id); err == nil {
		t.Fatal("expected failed redemption to roll back")
	}
	if balance, err := model.GetUserBalance(user.Id); err != nil || balance != user.Balance {
		t.Fatalf("balance after failed redemption = %s, want %s, error = %v", balance, user.Balance, err)
	}
	var count int64
	if err := logDB.Model(&model.Log{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("audit count after failed redemption = %d, error = %v", count, err)
	}
	if err := db.Exec("DROP TRIGGER reject_redeem").Error; err != nil {
		t.Fatal(err)
	}
	type redeemResponse struct {
		Success bool   `json:"success"`
		Data    string `json:"data"`
	}
	redeem := func() redeemResponse {
		req := httptest.NewRequest(http.MethodPost, "/api/user/topup", strings.NewReader(fmt.Sprintf(`{"key":%q}`, redemption.Key))).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		return callMoneyTestHandler[redeemResponse](t, TopUp, req, user)
	}
	if response := redeem(); !response.Success || response.Data != "0.25" {
		t.Fatalf("redeem response = %+v, want the code's amount as a decimal string", response)
	}
	if response := redeem(); response.Success {
		t.Fatal("a redeemed code was accepted again")
	}
	if balance, err := model.GetUserBalance(user.Id); err != nil || balance != 160_000_000 {
		t.Fatalf("balance after redemption and retry = %s, want 1.6, error = %v", balance, err)
	}

	var logs []model.Log
	if err := logDB.Find(&logs).Error; err != nil || len(logs) != 1 {
		t.Fatalf("expected one redemption log, got %+v, error = %v", logs, err)
	}
	log := logs[0]
	if log.Event != "redemption" || log.Type != model.LogTypeTopup || log.UserId != user.Id || log.RequestId != "redeem-fixture" ||
		log.Reference != strconv.Itoa(redemption.Id) || strings.Contains(log.Content, redemption.Key) {
		t.Errorf("invalid redemption metadata: %+v", log)
	}
	if log.AmountBefore == nil || *log.AmountBefore != user.Balance || log.AmountAfter == nil || *log.AmountAfter != 160_000_000 || log.Amount != 60_000_000 {
		t.Errorf("amount log does not reflect the committed credit: %+v", log)
	}
}

func TestManualChannelProbeWritesNativeHistory(t *testing.T) {
	const upstreamKey = "fixture-upstream-key"
	const upstreamText = "fixture-upstream-text"
	for _, tc := range []struct {
		name, protocol, mappedModel, path, header, requestField string
		body, outcome, code                                     string
		status, channelType                                     int
	}{
		{
			name: "Anthropic", protocol: "anthropic_messages", mappedModel: "claude-fixture", channelType: channeltype.Anthropic,
			path: "/v1/messages", header: "x-api-key", requestField: "messages", status: http.StatusOK, outcome: "succeeded",
			body: `{"id":"msg_fixture","type":"message","role":"assistant","content":[{"type":"text","text":"` + upstreamText + `"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`,
		},
		{
			name: "Gemini", protocol: "gemini", mappedModel: "gemini-fixture", channelType: channeltype.Gemini,
			path: "/v1/models/gemini-fixture:generateContent", header: "x-goog-api-key", requestField: "contents", status: http.StatusOK, outcome: "succeeded",
			body: `{"candidates":[{"index":0,"content":{"parts":[{"text":"` + upstreamText + `"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`,
		},
		{
			name: "Anthropic authentication error", protocol: "anthropic_messages", mappedModel: "claude-fixture", channelType: channeltype.Anthropic,
			path: "/v1/messages", header: "x-api-key", requestField: "messages", status: http.StatusUnauthorized, outcome: "failed", code: "authentication_error",
			body: `{"type":"error","error":{"type":"authentication_error","message":"` + upstreamKey + ` ` + upstreamText + `"}}`,
		},
		{
			name: "Gemini incomplete", protocol: "gemini", mappedModel: "gemini-fixture", channelType: channeltype.Gemini,
			path: "/v1/models/gemini-fixture:generateContent", header: "x-goog-api-key", requestField: "contents", status: http.StatusOK, outcome: "incomplete", code: "incomplete_gemini_response",
			body: `{"candidates":[{"index":0,"content":{"parts":[{"text":"` + upstreamText + `"}]}}]}`,
		},
		{
			name: "Invalid configuration", protocol: "anthropic_messages", mappedModel: "claude-fixture", channelType: channeltype.Anthropic,
			path: "/v1/messages", outcome: "failed", code: "invalid_channel_config",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, logDB := setupMoneyTestDBs(t)
			if err := db.AutoMigrate(&model.Channel{}); err != nil {
				t.Fatal(err)
			}
			account := model.User{Username: "probe-operator", Password: "fixture", Balance: 200_000_000, RequestCount: 3}
			if err := db.Create(&account).Error; err != nil {
				t.Fatal(err)
			}
			baseURL := "https://probe.invalid"
			mapping := fmt.Sprintf(`{"probe-alias":%q}`, tc.mappedModel)
			channel := model.Channel{
				Type: tc.channelType, Key: upstreamKey, Name: "Probe fixture", BaseURL: &baseURL,
				Models: "probe-alias", ModelMapping: &mapping, Config: `{"api_version":"v1"}`, SpentAmount: 7_000_000,
			}
			wantCalls := 1
			if tc.status == 0 {
				channel.Config = `{invalid configuration`
				wantCalls = 0
			}
			if err := db.Create(&channel).Error; err != nil {
				t.Fatal(err)
			}
			calls := 0
			setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodPost || req.URL.Path != tc.path || req.Header.Get(tc.header) != upstreamKey {
					t.Errorf("unexpected native probe request: %s %s", req.Method, req.URL.Path)
				}
				var body map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body[tc.requestField]) == 0 {
					t.Errorf("probe body lacks native %s, error = %v", tc.requestField, err)
				}
				return channelModelTestReply(tc.status, tc.body), nil
			})

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
			c.Set(ctxkey.Id, account.Id)
			request := httptest.NewRequest(http.MethodGet, "/api/admin/channel/test/"+strconv.Itoa(channel.Id)+"?model=probe-alias", nil)
			c.Request = request.WithContext(helper.SetRequestID(request.Context(), "probe-fixture"))
			TestChannel(c)
			var response struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Success != (tc.outcome == "succeeded") || calls != wantCalls {
				t.Fatalf("unexpected channel result: %s, upstream calls = %d, error = %v", w.Body.String(), calls, err)
			}
			if response.Success && response.Message != upstreamText {
				t.Errorf("success preview = %q", response.Message)
			}

			var logs []model.Log
			if err := logDB.Find(&logs).Error; err != nil || len(logs) != 1 {
				t.Fatalf("expected one probe log, got %+v, error = %v", logs, err)
			}
			log := logs[0]
			if log.Type != model.LogTypeTest || log.Event != "channel_test" || log.Source != "manual" || log.ChannelId != channel.Id || log.RequestId != "probe-fixture" ||
				log.ModelName != tc.mappedModel || log.Protocol != tc.protocol || log.Endpoint != tc.path || log.HTTPStatus != tc.status || log.Outcome != tc.outcome || log.ErrorCode != tc.code {
				t.Errorf("invalid probe metadata: %+v", log)
			}
			for _, secret := range []string{upstreamText, upstreamKey, baseURL} {
				if strings.Contains(log.Content+log.ErrorMessage+log.ErrorCode+log.Endpoint, secret) {
					t.Errorf("probe log leaked an upstream value: %+v", log)
				}
			}
			savedUser, err := model.GetUserById(account.Id, true)
			if err != nil || savedUser.Balance != account.Balance || savedUser.SpentAmount != account.SpentAmount || savedUser.RequestCount != account.RequestCount {
				t.Errorf("probe altered the wallet or request count: %+v, error = %v", savedUser, err)
			}
			savedChannel, err := model.GetChannelById(channel.Id, false)
			if err != nil || savedChannel.SpentAmount != channel.SpentAmount {
				t.Errorf("probe altered channel spend: %+v, error = %v", savedChannel, err)
			}
		})
	}
}
