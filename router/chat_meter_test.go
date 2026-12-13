package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/relaymode"
)

const (
	webChatMeterOrigin   = "https://chat-meter.example.test"
	webChatMeterAlias    = "site-text"
	webChatMeterUpstream = "upstream-text"
	webChatMeterPrompt   = "private-prompt-fixture"
	webChatMeterAnswer   = "answer-fragment-fixture"
	webChatMeterHidden   = "private-upstream-fixture"
	webChatInitialFunds  = 5 * money.Amount(money.Scale)
)

const webChatMeterChunk = "data: " + `{"choices":[{"index":0,"delta":{"content":"` + webChatMeterAnswer + `"}}],"provider_metadata":"` + webChatMeterHidden + `"}` + "\n\n"
const webChatMeterFinish = "data: " + `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}` + "\n\ndata: [DONE]\n\n"

func TestWebChatStreamsAndSettlesTheAccountWithoutAKey(t *testing.T) {
	for _, test := range []struct {
		name, terminal string
		stopAt         string
		charged        bool
	}{
		{name: "client closes after final reply", terminal: webChatMeterFinish, stopAt: "[DONE]", charged: true},
		{name: "upstream error stays private", terminal: "data: " + `{"error":{"message":"` + webChatMeterHidden + `","code":"internal_fixture"}}` + "\n\n"},
		{name: "user stops during generation", stopAt: webChatMeterAnswer},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newLogAccessFixture(t)
			if err := f.db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Token{}, &model.RelayCharge{}); err != nil {
				t.Fatal(err)
			}
			user := f.user(t, "chat-customer", model.RoleCommonUser)
			if err := f.db.Model(&user).Updates(map[string]any{"group": "web-chat-fixture", "balance": webChatInitialFunds}).Error; err != nil {
				t.Fatal(err)
			}
			oldLog, oldApprox, oldRetry, oldClient := config.LogConsumeEnabled, config.ApproximateTokenEnabled, config.RetryTimes, client.HTTPClient
			oldGroups := billingratio.GroupRatio2JSONString()
			config.LogConsumeEnabled, config.ApproximateTokenEnabled, config.RetryTimes = true, true, 2
			t.Cleanup(func() {
				config.LogConsumeEnabled, config.ApproximateTokenEnabled, config.RetryTimes, client.HTTPClient = oldLog, oldApprox, oldRetry, oldClient
				if err := billingratio.UpdateGroupRatioByJSONString(oldGroups); err != nil {
					t.Error(err)
				}
			})
			if err := billingratio.UpdateGroupRatioByJSONString(`{"web-chat-fixture":1}`); err != nil {
				t.Fatal(err)
			}
			for _, option := range []model.Option{
				{Key: "ServerAddress", Value: webChatMeterOrigin},
				{Key: "ModelPrices", Value: fmt.Sprintf(`{%q:{"request_price":1}}`, fmt.Sprintf("%d:%s", channeltype.OpenAI, webChatMeterUpstream))},
			} {
				if err := f.db.Create(&option).Error; err != nil {
					t.Fatal(err)
				}
			}
			base, mapping := "https://chat-upstream.example.test/v1", fmt.Sprintf(`{%q:%q}`, webChatMeterAlias, webChatMeterUpstream)
			channel := model.Channel{
				Type: channeltype.OpenAI, Status: model.ChannelStatusEnabled, Group: user.Group, Models: webChatMeterAlias,
				Key: "fixture-channel-credential", BaseURL: &base, ModelMapping: &mapping,
				ModelSettingsJSON: fmt.Sprintf(`{%q:{"system_prompt":"server rule","capabilities":{"channel_type":%d,"upstream":%q,"input_modalities":["text"],"output_modalities":["text"]}}}`,
					webChatMeterAlias, channeltype.OpenAI, webChatMeterUpstream),
			}
			if err := channel.Insert(); err != nil {
				t.Fatal(err)
			}
			calls := 0
			client.HTTPClient = &http.Client{Transport: nativeRelayTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != "https://chat-upstream.example.test/v1/chat/completions" || req.Method != http.MethodPost ||
					req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "Bearer fixture-channel-credential" {
					t.Fatalf("unexpected upstream path or credentials: %s %s", req.Method, req.URL)
				}
				var request struct {
					Model     string                           `json:"model"`
					Stream    bool                             `json:"stream"`
					MaxTokens int                              `json:"max_tokens"`
					Messages  []struct{ Role, Content string } `json:"messages"`
				}
				if err := json.NewDecoder(req.Body).Decode(&request); err != nil || request.Model != webChatMeterUpstream || !request.Stream || request.MaxTokens <= 0 ||
					len(request.Messages) != 2 || request.Messages[0].Role != "system" || request.Messages[1].Content != webChatMeterPrompt {
					t.Fatal("web chat was not routed as a bounded, mapped conversation")
				}
				var body io.ReadCloser = io.NopCloser(strings.NewReader(webChatMeterChunk + test.terminal))
				if test.terminal == "" {
					body = io.NopCloser(waitingWebChatStream{Reader: strings.NewReader(webChatMeterChunk), ctx: req.Context()})
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body}, nil
			})}

			SetChatRouter(f.engine)
			SetRelayRouter(f.engine)
			session := f.login(t, user)
			_, available := f.call(t, session, http.MethodGet, relaymode.WebChatModelsPath, "", http.StatusOK, true)
			if string(available) != `["`+webChatMeterAlias+`"]` {
				t.Fatalf("expected only the eligible alias: %s", available)
			}
			payload := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}]}`, webChatMeterAlias, webChatMeterPrompt)
			public := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
			public.AddCookie(session.cookie)
			denied := httptest.NewRecorder()
			f.engine.ServeHTTP(denied, public)
			if denied.Code != http.StatusUnauthorized || calls != 0 {
				t.Fatalf("the public relay accepted a browser session (HTTP %d)", denied.Code)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodPost, relaymode.WebChatCompletionsPath, strings.NewReader(payload)).WithContext(ctx)
			req.Header.Set("Origin", webChatMeterOrigin)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept-Encoding", "gzip")
			req.AddCookie(session.cookie)
			out := &closingWebChatRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, stopAt: test.stopAt}
			f.engine.ServeHTTP(out, req)
			stream := out.Body.String()
			if calls != 1 || out.Code != http.StatusOK || !out.Flushed || out.Header().Get("Content-Encoding") != "" || out.Header().Get("Cache-Control") != "no-store" ||
				!strings.Contains(stream, webChatMeterAnswer) || strings.Contains(stream, webChatMeterHidden) || strings.Contains(stream, webChatMeterPrompt) {
				t.Fatalf("expected one uncompressed, private chat stream: HTTP %d, %d calls", out.Code, calls)
			}
			if strings.Contains(stream, "[DONE]") != test.charged || (test.stopAt != "" && !out.stopped) {
				t.Fatal("terminal response or cancellation did not match the expected stream outcome")
			}
			if test.terminal != "" && !test.charged && !strings.Contains(stream, `"error"`) {
				t.Fatal("upstream failure after output had no final SSE error")
			}
			settlement, release := context.WithTimeout(context.Background(), 3*time.Second)
			defer release()
			if err := model.WaitForRelaySettlements(settlement); err != nil {
				t.Fatal(err)
			}
			wantFunds, wantChargeStatus, wantLogType := webChatInitialFunds, "refunded", model.LogTypeCallResult
			if test.charged {
				wantFunds -= money.Amount(money.Scale)
				wantChargeStatus, wantLogType = "settled", model.LogTypeConsume
			}
			if err := f.db.First(&user, user.Id).Error; err != nil || user.Balance != wantFunds || user.SpentAmount != webChatInitialFunds-wantFunds {
				t.Fatalf("unexpected wallet outcome: balance=%s spent=%s err=%v", user.Balance, user.SpentAmount, err)
			}
			var charges []model.RelayCharge
			if err := f.db.Find(&charges).Error; err != nil || len(charges) != 1 || charges[0].TokenID != 0 || charges[0].Limited || charges[0].Status != wantChargeStatus {
				t.Fatalf("expected one terminal wallet-only hold (%s), got %d, err=%v", wantChargeStatus, len(charges), err)
			}
			var tokens int64
			if err := f.db.Model(&model.Token{}).Count(&tokens).Error; err != nil || tokens != 0 {
				t.Fatal("web chat created an API key")
			}
			var log model.Log
			if err := f.logDB.Where("type = ? AND source = ?", wantLogType, model.WebChatLogSource).Take(&log).Error; err != nil ||
				log.UserId != user.Id || log.TokenName != "" || log.Endpoint != relaymode.WebChatCompletionsPath {
				t.Fatalf("expected the user and source in the call log without fake key metadata: %v", err)
			}
			serialized, err := json.Marshal(log)
			if err != nil {
				t.Fatal(err)
			}
			for _, marker := range []string{webChatMeterPrompt, webChatMeterAnswer, webChatMeterHidden, "fixture-channel-credential"} {
				if strings.Contains(charges[0].Meter, marker) || strings.Contains(string(serialized), marker) {
					t.Fatal("private chat data was persisted in usage or the recovery record")
				}
			}
		})
	}
}

type closingWebChatRecorder struct {
	*httptest.ResponseRecorder
	cancel  context.CancelFunc
	stopAt  string
	stopped bool
}

func (r *closingWebChatRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(p)
	if !r.stopped && r.stopAt != "" && strings.Contains(r.Body.String(), r.stopAt) {
		r.stopped = true
		r.cancel()
	}
	return n, err
}

type waitingWebChatStream struct {
	io.Reader
	ctx context.Context
}

func (s waitingWebChatStream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if err == io.EOF {
		<-s.ctx.Done()
		return n, s.ctx.Err()
	}
	return n, err
}
