package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/relaymode"
)

func TestManagedModelPublishLifecycle(t *testing.T) {
	f := newNativeRelayFixture(t)
	if err := f.db.AutoMigrate(&model.ModelGroup{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("isolated-model-management-test"))))
	engine.Use(func(c *gin.Context) {
		session := sessions.Default(c)
		role := model.RoleAdminUser
		if c.GetHeader("X-Fixture-Root") == "1" {
			role = model.RoleRootUser
		}
		session.Set("id", f.user.Id)
		session.Set("username", f.user.Username)
		session.Set("role", role)
		session.Set("status", model.UserStatusEnabled)
	})
	SetApiRouter(engine)
	call := func(method, path, body string, root bool, wantStatus int, wantSuccess bool) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if root {
			req.Header.Set("X-Fixture-Root", "1")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		var response struct {
			Success bool            `json:"success"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != wantStatus || response.Success != wantSuccess {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body)
		}
		return response.Data
	}

	const name, upstream = "managed-fixture-alias", "managed-fixture-upstream"
	channel := model.Channel{Type: channeltype.OpenAI, Name: "managed fixture", Group: f.user.Group, Key: "fixture-original-key"}
	if err := channel.Insert(); err != nil {
		t.Fatal(err)
	}
	var abilities int64
	if err := f.db.Model(&model.Ability{}).Where("channel_id = ?", channel.Id).Count(&abilities).Error; err != nil || abilities != 0 {
		t.Fatalf("empty channel created %d abilities: %v", abilities, err)
	}

	config.MemoryCacheEnabled = true
	model.InitChannelCache()
	bindingPath := fmt.Sprintf("/api/model/channels/%d/models", channel.Id)
	lookup := func(wantEnabled, wantPriced bool) model.ManagedModel {
		t.Helper()
		var catalog model.ModelManagement
		data := call(http.MethodGet, "/api/model/", "", false, http.StatusOK, true)
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatal(err)
		}
		for _, entry := range catalog.Models {
			if entry.ChannelID == channel.Id && entry.Name == name {
				if entry.Upstream != upstream || entry.Enabled != wantEnabled || entry.Priced != wantPriced || entry.Version == "" {
					t.Fatalf("unexpected managed model: %+v", entry)
				}
				return entry
			}
		}
		t.Fatal("model is missing from the management catalog")
		return model.ManagedModel{}
	}
	publish := func(entry model.ManagedModel, enabled bool, status int, success bool) {
		t.Helper()
		body := fmt.Sprintf(`{"original_name":%q,"name":%q,"upstream":%q,"enabled":%t,"expected_version":%q}`,
			entry.Name, entry.Name, entry.Upstream, enabled, entry.Version)
		call(http.MethodPut, bindingPath, body, false, status, success)
	}
	assertRoute := func(wantEnabled bool) {
		t.Helper()
		for _, cached := range []bool{false, true} {
			config.MemoryCacheEnabled = cached
			found, err := model.CacheGetRandomSatisfiedChannel(f.user.Group, name, relaymode.ChatCompletions, false, nil)
			if wantEnabled && (err != nil || found == nil || found.Id != channel.Id) ||
				!wantEnabled && (err == nil || found != nil) {
				t.Fatalf("cached=%t, enabled=%t: route=%v, err=%v", cached, wantEnabled, found != nil, err)
			}
		}
	}

	call(http.MethodPost, bindingPath, fmt.Sprintf(`{"models":[{"name":%q,"upstream":%q}]}`, name, upstream), false, http.StatusOK, true)
	draft := lookup(false, false)
	assertRoute(false)
	publish(draft, true, http.StatusBadRequest, false)

	price := fmt.Sprintf(`{"channel_id":%d,"channel_type":%d,"model_name":%q,"input_price":0,"output_price":0,"expected_version":""}`,
		channel.Id, channel.Type, upstream)
	call(http.MethodPut, "/api/option/model_prices", price, false, http.StatusOK, false)
	call(http.MethodPut, "/api/option/model_prices", price, true, http.StatusOK, true)
	publish(lookup(false, true), true, http.StatusOK, true)
	assertRoute(true)
	publish(draft, true, http.StatusConflict, false)

	call(http.MethodPut, "/api/channel/", fmt.Sprintf(`{"id":%d,"key":"fixture-rotated-key"}`, channel.Id), false, http.StatusOK, true)
	published := lookup(true, true)
	assertRoute(true)
	data := call(http.MethodPost, "/api/model/groups", fmt.Sprintf(`{"name":"Fixture group","model_names":[%q]}`, name), false, http.StatusOK, true)
	var group model.ModelGroup
	if err := json.Unmarshal(data, &group); err != nil || group.Id <= 0 || len(group.ModelNames) != 1 || group.ModelNames[0] != name {
		t.Fatalf("unexpected model group: %s", data)
	}
	call(http.MethodDelete, fmt.Sprintf("/api/model/groups/%d", group.Id), fmt.Sprintf(`{"expected_version":%d}`, group.Version), false, http.StatusOK, true)
	assertRoute(true)

	publish(published, false, http.StatusOK, true)
	unpublished := lookup(false, true)
	assertRoute(false)

	const prompt = "Use this model's own prompt."
	call(http.MethodPut, bindingPath, fmt.Sprintf(`{"original_name":%q,"name":%q,"upstream":%q,"enabled":false,"expected_version":%q,"allow_fast":true,"system_prompt":%q,"capabilities":{"input_modalities":["image","text"],"output_modalities":["text"],"reasoning_efforts":[]}}`,
		name, name, upstream, unpublished.Version, prompt), false, http.StatusOK, true)
	saved := lookup(false, true)
	if !saved.AllowFast || !saved.SupportsFast || saved.SystemPrompt != prompt || saved.Version == unpublished.Version {
		t.Fatalf("model settings were not saved: %+v", saved)
	}
	caps := saved.Capabilities
	if caps == nil || strings.Join(caps.InputModalities, ",") != "text,image" || strings.Join(caps.OutputModalities, ",") != "text" ||
		caps.ReasoningEfforts == nil || len(caps.ReasoningEfforts) != 0 || len(saved.ChatReasoningLevels) != 0 {
		t.Fatalf("unexpected saved model capabilities: %+v", caps)
	}
	publish(saved, false, http.StatusOK, true) // A client omitting capabilities must not erase them.
	if kept := lookup(false, true); kept.Version != saved.Version || kept.Capabilities == nil {
		t.Fatalf("ordinary model save changed the declaration: %+v", kept)
	}

	calls := 0
	client.HTTPClient = &http.Client{Transport: nativeRelayTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		defer req.Body.Close()
		var body struct {
			Model       string `json:"model"`
			ServiceTier string `json:"service_tier"`
			Messages    []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Model != upstream || body.ServiceTier != "" ||
			len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[0].Content != prompt ||
			req.Header.Get("Authorization") != "Bearer fixture-rotated-key" {
			t.Errorf("unexpected upstream model probe: %+v, %v", body, err)
		}
		reply := `{"choices":[{"message":{"role":"assistant","content":"fixture answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	before := f.ledger(t, channel.Id)
	probePath := fmt.Sprintf("/api/model/channels/%d/test", channel.Id)
	call(http.MethodPost, probePath, `{"name":"unknown-model"}`, false, http.StatusNotFound, false)
	data = call(http.MethodPost, probePath, fmt.Sprintf(`{"name":%q}`, name), false, http.StatusOK, true)
	var probe struct {
		Success   bool   `json:"success"`
		Message   string `json:"message"`
		ModelName string `json:"model_name"`
	}
	if err := json.Unmarshal(data, &probe); err != nil || !probe.Success || probe.Message != "fixture answer" || probe.ModelName != upstream || calls != 1 {
		t.Fatalf("unexpected exact probe result: %s, calls=%d, error=%v", data, calls, err)
	}
	var log model.Log
	if err := f.db.Where("type = ? AND channel_id = ?", model.LogTypeTest, channel.Id).Take(&log).Error; err != nil ||
		log.RequestedModel != name || log.ModelName != upstream || log.Outcome != "succeeded" {
		t.Fatalf("unexpected probe log: %+v, %v", log, err)
	}
	if got := f.ledger(t, channel.Id); got != before {
		t.Fatalf("probe changed the money ledger: got %+v, want %+v", got, before)
	}
	if saved, err := model.GetChannelById(channel.Id, false); err != nil || saved.TestTime != 0 || saved.ResponseTime != 0 {
		t.Fatalf("probe changed channel health metrics: %+v, %v", saved, err)
	}
}

func TestManagedGeminiChatReasoning(t *testing.T) {
	f := newNativeRelayFixture(t)
	target := f.gemini
	target.mapped = "gemini-3.1-pro-preview"
	input, output := 0.0, 8.0
	prices := model.TokenPrices{InputPrice: &input, OutputPrice: &output}
	mapping := fmt.Sprintf(`{%q:%q}`, target.alias, target.mapped)
	if err := f.db.Model(&target.channel).Updates(map[string]any{"config": `{"api_version":"v1beta"}`, "model_mapping": mapping, "priority": 20}).Error; err != nil {
		t.Fatal(err)
	}
	f.setPrice(t, target, prices)
	channel, err := model.GetChannelById(target.channel.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := channel.ManagedModels()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name != target.alias {
			continue
		}
		if err := model.UpdateManagedModel(context.Background(), channel.Id, model.ManagedModelUpdate{
			ManagedModelInput: model.ManagedModelInput{Name: target.alias, Upstream: target.mapped},
			OriginalName:      entry.Name, Enabled: true, ExpectedVersion: entry.Version,
			Capabilities: json.RawMessage(`{"input_modalities":["text","image"],"output_modalities":["text"],"reasoning_efforts":["high"],"translate_chat_reasoning":true}`),
		}); err != nil {
			t.Fatal(err)
		}
		break
	}

	legacyURL, priority := "https://legacy.native.relay.test", int64(30)
	legacy := model.Channel{Type: channeltype.Gemini, Group: f.user.Group, Models: target.alias, ModelMapping: &mapping,
		Name: "legacy Gemini", Key: "fixture-legacy-key", BaseURL: &legacyURL, Priority: &priority, Config: `{"api_version":"v1beta"}`}
	if err := legacy.Insert(); err != nil {
		t.Fatal(err)
	}

	const request = `{"model":"` + nativeGeminiAlias + `","max_tokens":40,"messages":[{"role":"user","content":"hello"}]`
	const charge = 16_000 // Ten output tokens, including two thinking tokens, at the usual output price.
	for _, cached := range []bool{false, true} {
		config.MemoryCacheEnabled = cached
		if cached {
			model.InitChannelCache()
		}
		for _, tc := range []struct {
			name, field, host, level string
			channelID                int
		}{
			{"high", `,"reasoning_effort":"high"`, "gemini.native.relay.test", "HIGH", target.channel.Id},
			{"omitted", "", "legacy.native.relay.test", "", legacy.Id},
			{"null", `,"reasoning_effort":null`, "legacy.native.relay.test", "", legacy.Id},
		} {
			t.Run(fmt.Sprintf("cached=%t/%s", cached, tc.name), func(t *testing.T) {
				before := f.ledger(t, tc.channelID)
				w := f.post(t, "/v1/chat/completions", request+tc.field+"}", "Authorization", "Bearer "+f.key(), 1, func(upstream *http.Request) (*http.Response, error) {
					var body struct {
						Generation struct {
							MaxOutputTokens int
							ThinkingConfig  *struct{ ThinkingLevel string }
						} `json:"generation_config"`
					}
					if err := json.NewDecoder(upstream.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					level := ""
					if body.Generation.ThinkingConfig != nil {
						level = body.Generation.ThinkingConfig.ThinkingLevel
					}
					if upstream.URL.Host != tc.host || upstream.URL.Path != "/v1beta/models/"+target.mapped+":generateContent" ||
						level != tc.level || (body.Generation.ThinkingConfig == nil) != (tc.level == "") || body.Generation.MaxOutputTokens != 40 {
						t.Errorf("unexpected upstream request: %s, level=%q, generation=%+v", upstream.URL, level, body.Generation)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
						Body: io.NopCloser(strings.NewReader(geminiJSON))}, nil
				})
				if w.Code != http.StatusOK {
					t.Fatalf("HTTP %d: %s", w.Code, w.Body)
				}
				f.waitForSettlement(t, tc.channelID, before, charge, w)
			})
		}
		for _, effort := range []string{"medium", "none"} {
			before := f.ledger(t, target.channel.Id)
			var drawsBefore, drawsAfter int64
			if err := f.db.Model(&model.RelayCharge{}).Count(&drawsBefore).Error; err != nil {
				t.Fatal(err)
			}
			w := f.post(t, "/v1/chat/completions", request+fmt.Sprintf(`,"reasoning_effort":%q}`, effort), "Authorization", "Bearer "+f.key(), 0, nil)
			if err := f.db.Model(&model.RelayCharge{}).Count(&drawsAfter).Error; err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"reasoning_effort_unsupported"`) ||
				drawsBefore != drawsAfter || f.ledger(t, target.channel.Id) != before {
				t.Fatalf("cached=%t, %s: unsupported effort was not rejected before reservation: HTTP %d: %s", cached, effort, w.Code, w.Body)
			}
		}
	}

	// Route native traffic to the opted-in channel: its native request still keeps its own level.
	if err := f.db.Model(&legacy).Update("priority", 15).Error; err != nil {
		t.Fatal(err)
	}
	model.InitChannelCache()
	before := f.ledger(t, target.channel.Id)
	w := f.post(t, nativeGeminiPath, nativeGeminiInput+`,"generationConfig":{"maxOutputTokens":40,"thinkingConfig":{"thinkingLevel":"LOW"}}}`, geminiKeyHeader, f.key(), 1, func(upstream *http.Request) (*http.Response, error) {
		var body struct {
			GenerationConfig struct {
				ThinkingConfig struct{ ThinkingLevel string }
			}
		}
		if err := json.NewDecoder(upstream.Body).Decode(&body); err != nil || body.GenerationConfig.ThinkingConfig.ThinkingLevel != "LOW" {
			t.Errorf("native thinking level was changed: %+v, %v", body, err)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(geminiJSON))}, nil
	})
	if w.Code != http.StatusOK {
		t.Fatalf("native Gemini returned HTTP %d: %s", w.Code, w.Body)
	}
	f.waitForSettlement(t, target.channel.Id, before, charge, w)

	// After the translating channel fails, the higher-priority legacy converter
	// must still be excluded. The OpenAI route can forward the literal effort.
	var fallback model.Channel
	if err := f.db.Where("name = ?", "incompatible").Take(&fallback).Error; err != nil {
		t.Fatal(err)
	}
	f.setPrice(t, nativeRelayTarget{channel: fallback, mapped: target.alias}, prices)
	config.RetryTimes = 1
	before = f.ledger(t, fallback.Id)
	w = f.post(t, "/v1/chat/completions", request+`,"reasoning_effort":"high"}`, "Authorization", "Bearer "+f.key(), 2, func(upstream *http.Request) (*http.Response, error) {
		if upstream.URL.Host == "gemini.native.relay.test" {
			if err := f.db.Model(&target.channel).Update("status", model.ChannelStatusManuallyDisabled).Error; err != nil {
				t.Fatal(err)
			}
			model.InitChannelCache()
			return nil, errors.New("fixture upstream unavailable")
		}
		var body struct {
			ReasoningEffort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(upstream.Body).Decode(&body); err != nil || upstream.URL.Host != "incompatible.native.relay.test" || body.ReasoningEffort != "high" {
			t.Errorf("unexpected fallback: %s, effort=%q, error=%v", upstream.URL, body.ReasoningEffort, err)
		}
		reply := `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":70,"completion_tokens":10,"total_tokens":80}}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	if w.Code != http.StatusOK {
		t.Fatalf("reasoning fallback returned HTTP %d: %s", w.Code, w.Body)
	}
	f.waitForSettlement(t, fallback.Id, before, charge, w)
}

func TestManagedModelSettingsIsolateAliases(t *testing.T) {
	f := newNativeRelayFixture(t)
	ctx := context.Background()
	const legacyPrompt = "Previous channel prompt"
	if err := f.db.Model(&f.claude.channel).Update("system_prompt", legacyPrompt).Error; err != nil {
		t.Fatal(err)
	}

	channelID := f.claude.channel.Id
	getModel := func(name string) model.ManagedModel {
		t.Helper()
		channel, err := model.GetChannelById(channelID, true)
		if err != nil {
			t.Fatal(err)
		}
		models, err := channel.ManagedModels()
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range models {
			if entry.Name == name {
				return entry
			}
		}
		t.Fatalf("missing model %q", name)
		return model.ManagedModel{}
	}

	legacy := getModel(nativeClaudeAlias)
	if !legacy.AllowFast || legacy.SystemPrompt != legacyPrompt {
		t.Fatalf("legacy settings were not retained: %+v", legacy)
	}
	const draftName = "new-unpublished-alias"
	if err := model.ImportManagedModels(ctx, channelID, []model.ManagedModelInput{{Name: draftName, Upstream: nativeClaudeModel}}); err != nil {
		t.Fatal(err)
	}
	if draft := getModel(draftName); draft.AllowFast || draft.SystemPrompt != "" {
		t.Fatalf("new model inherited channel settings: %+v", draft)
	}

	allowFast, prompt := false, "Only the public alias uses this prompt"
	update := model.ManagedModelUpdate{
		ManagedModelInput: model.ManagedModelInput{Name: legacy.Name, Upstream: legacy.Upstream},
		OriginalName:      legacy.Name, Enabled: true, ExpectedVersion: legacy.Version,
		AllowFast: &allowFast, SystemPrompt: &prompt,
	}
	if err := model.UpdateManagedModel(ctx, channelID, update); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateManagedModel(ctx, channelID, update); !errors.Is(err, model.ErrManagedModelConflict) {
		t.Fatalf("stale setting was not rejected: %v", err)
	}

	allowed := nativeClaudeAlias + "," + nativeClaudeModel
	if err := f.db.Model(&f.token).Update("models", allowed).Error; err != nil {
		t.Fatal(err)
	}
	input, output, fastOutput := 2.0, 8.0, 10.0
	f.setPrice(t, f.claude, model.TokenPrices{
		InputPrice: &input, OutputPrice: &output, Fast: &model.FastPrices{OutputPrice: &fastOutput},
	})
	config.MemoryCacheEnabled = true
	model.InitChannelCache()
	const clientPrompt = "Client prompt"
	call := func(name, wantPrompt, wantSpeed string, wantAmount money.Amount) {
		t.Helper()
		body := fmt.Sprintf(`{"model":%q,"system":%q,"speed":"fast","max_tokens":40,"messages":[{"role":"user","content":"hello"}]}`, name, clientPrompt)
		before := f.ledger(t, channelID)
		w := f.post(t, nativeClaudePath, body, claudeKeyHeader, f.key(), 1, func(req *http.Request) (*http.Response, error) {
			var sent struct{ Model, System, Speed string }
			if err := json.NewDecoder(req.Body).Decode(&sent); err != nil || sent.Model != nativeClaudeModel || sent.System != wantPrompt || sent.Speed != wantSpeed {
				t.Errorf("%s sent %+v, want %s / %s / %s, error=%v", name, sent, nativeClaudeModel, wantPrompt, wantSpeed, err)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(claudeJSON))}, nil
		})
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %s", name, w.Code, w.Body)
		}
		f.waitForSettlement(t, channelID, before, wantAmount, w)
	}

	// 100 input and 10 output tokens at the group ratio of 2.
	call(nativeClaudeAlias, prompt, "", 56_000)
	call(nativeClaudeModel, legacyPrompt, "fast", 60_000)
	clear := ""
	update.ExpectedVersion = getModel(nativeClaudeAlias).Version
	update.SystemPrompt = &clear
	if err := model.UpdateManagedModel(ctx, channelID, update); err != nil {
		t.Fatal(err)
	}
	call(nativeClaudeAlias, clientPrompt, "", 56_000)
}
