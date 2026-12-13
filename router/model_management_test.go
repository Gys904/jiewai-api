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
	bindingPath := fmt.Sprintf("/api/admin/model/channels/%d/models", channel.Id)
	lookup := func(wantEnabled, wantPriced bool) model.ManagedModel {
		t.Helper()
		var catalog model.ModelManagement
		data := call(http.MethodGet, "/api/admin/model/", "", false, http.StatusOK, true)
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
	call(http.MethodPut, "/api/admin/option/model_prices", price, false, http.StatusOK, false)
	call(http.MethodPut, "/api/admin/option/model_prices", price, true, http.StatusOK, true)
	publish(lookup(false, true), true, http.StatusOK, true)
	assertRoute(true)
	publish(draft, true, http.StatusConflict, false)

	call(http.MethodPut, "/api/admin/channel/", fmt.Sprintf(`{"id":%d,"key":"fixture-rotated-key"}`, channel.Id), false, http.StatusOK, true)
	published := lookup(true, true)
	assertRoute(true)
	data := call(http.MethodPost, "/api/admin/model/groups", fmt.Sprintf(`{"name":"Fixture group","model_names":[%q]}`, name), false, http.StatusOK, true)
	var group model.ModelGroup
	if err := json.Unmarshal(data, &group); err != nil || group.Id <= 0 || len(group.ModelNames) != 1 || group.ModelNames[0] != name {
		t.Fatalf("unexpected model group: %s", data)
	}
	call(http.MethodDelete, fmt.Sprintf("/api/admin/model/groups/%d", group.Id), fmt.Sprintf(`{"expected_version":%d}`, group.Version), false, http.StatusOK, true)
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
	probePath := fmt.Sprintf("/api/admin/model/channels/%d/test", channel.Id)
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

	plainURL, priority := "https://plain.native.relay.test", int64(30)
	plain := model.Channel{Type: channeltype.Gemini, Group: f.user.Group, Models: target.alias, ModelMapping: &mapping,
		Name: "Gemini without translation", Key: "fixture-plain-key", BaseURL: &plainURL, Priority: &priority, Config: `{"api_version":"v1beta"}`}
	if err := plain.Insert(); err != nil {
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
			{"omitted", "", "plain.native.relay.test", "", plain.Id},
			{"null", `,"reasoning_effort":null`, "plain.native.relay.test", "", plain.Id},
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
	if err := f.db.Model(&plain).Update("priority", 15).Error; err != nil {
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

	// After the translating channel fails, the higher-priority Gemini channel
	// without translation must still be excluded. OpenAI can forward the literal effort.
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

	current := getModel(nativeClaudeAlias)
	if !current.AllowFast || current.SystemPrompt != "" {
		t.Fatalf("unexpected starting settings: %+v", current)
	}
	const draftName = "new-unpublished-alias"
	if err := model.ImportManagedModels(ctx, channelID, []model.ManagedModelInput{{Name: draftName, Upstream: nativeClaudeModel}}); err != nil {
		t.Fatal(err)
	}
	if draft := getModel(draftName); draft.AllowFast || draft.SystemPrompt != "" {
		t.Fatalf("new model inherited another model's settings: %+v", draft)
	}

	allowFast, prompt := false, "Only the public alias uses this prompt"
	update := model.ManagedModelUpdate{
		ManagedModelInput: model.ManagedModelInput{Name: current.Name, Upstream: current.Upstream},
		OriginalName:      current.Name, Enabled: true, ExpectedVersion: current.Version,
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
	call(nativeClaudeModel, clientPrompt, "fast", 60_000)
	clear := ""
	update.ExpectedVersion = getModel(nativeClaudeAlias).Version
	update.SystemPrompt = &clear
	if err := model.UpdateManagedModel(ctx, channelID, update); err != nil {
		t.Fatal(err)
	}
	call(nativeClaudeAlias, clientPrompt, "", 56_000)
}

func TestPublicModelCatalog(t *testing.T) {
	f := newLogAccessFixture(t)
	if err := f.db.AutoMigrate(&model.ModelGroup{}, &model.Channel{}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/model-catalog"
	const mainAlias = "文本/Chat"
	const upstream = "private-target-fixture"

	_, empty := f.call(t, logAccessAuth{}, http.MethodGet, path, "", http.StatusOK, true)
	if !strings.Contains(string(empty), `"groups":[]`) {
		t.Fatalf("empty catalog must return a list: %s", empty)
	}

	groups := []model.ModelGroup{
		{Name: "First", NameKey: []byte("first"), Version: 1, ModelNames: []string{"Translate", "Draft-only", mainAlias, "Disabled-only", "Proxy-only", "Stale-capabilities", "case-mismatch"}},
		{Name: "Second", NameKey: []byte("second"), Version: 1, ModelNames: []string{mainAlias}},
		{Name: "Empty", NameKey: []byte("empty"), Version: 1, ModelNames: []string{}},
	}
	if err := f.db.Create(&groups).Error; err != nil {
		t.Fatal(err)
	}

	mapping := fmt.Sprintf(`{%q:%q}`, mainAlias, upstream)
	baseURL := "https://private-catalog.example.test"
	makeVariant := func(input, prompt string) model.Channel {
		return model.Channel{
			Type: channeltype.OpenAI, Status: model.ChannelStatusEnabled, Models: mainAlias,
			Name: "private-channel-fixture", Group: "private-group-fixture", Key: "private-key-fixture", BaseURL: &baseURL, ModelMapping: &mapping,
			ModelSettingsJSON: fmt.Sprintf(`{%q:{"system_prompt":%q,"allow_fast":true,"capabilities":{"channel_type":%d,"upstream":%q,"input_modalities":[%q],"output_modalities":["text"],"reasoning_efforts":[]}}}`,
				mainAlias, prompt, channeltype.OpenAI, upstream, input),
		}
	}
	channels := []model.Channel{
		makeVariant("text", "private-prompt-fixture"),
		makeVariant("text", "private-other-prompt-fixture"), // Private prompt differences do not create public variants.
		makeVariant("image", "private-prompt-fixture"),
		{Type: channeltype.DeepL, Status: model.ChannelStatusEnabled, Models: "Translate"},
		{Type: channeltype.OpenAI, Status: model.ChannelStatusEnabled, Models: "Ungrouped,Case-Mismatch,Stale-capabilities",
			DraftModels:       `{"Draft-only":"draft-target"}`,
			ModelSettingsJSON: fmt.Sprintf(`{"Stale-capabilities":{"capabilities":{"channel_type":%d,"upstream":"old-target","input_modalities":["audio"]}}}`, channeltype.OpenAI)},
		{Type: channeltype.OpenAI, Status: model.ChannelStatusManuallyDisabled, Models: "Disabled-only"},
		{Type: channeltype.Proxy, Status: model.ChannelStatusEnabled, Models: "Proxy-only"},
	}
	if err := f.db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	option := model.Option{Key: "ModelPrices", Value: fmt.Sprintf(`{%q:{"input_price":0,"output_price":2,"cache":{"read_price":0},"fast":{"output_price":4},"context_tiers":[{"min_input_tokens":4096,"output_price":3,"fast":{"output_price":5}}]},%q:{"translation_price":1.5}}`,
		fmt.Sprintf("%d:%s", channeltype.OpenAI, upstream), fmt.Sprintf("%d:Translate", channeltype.DeepL))}
	if err := f.db.Create(&option).Error; err != nil {
		t.Fatal(err)
	}
	config.OptionMapRWMutex.Lock()
	config.OptionMap[config.DisplayCurrencyOption] = "CUSTOM:积分"
	config.OptionMapRWMutex.Unlock()

	guest, data := f.call(t, logAccessAuth{}, http.MethodGet, path, "", http.StatusOK, true)
	_, signedIn := f.call(t, f.login(t, f.user(t, "catalogviewer", model.RoleCommonUser)), http.MethodGet, path, "", http.StatusOK, true)
	_, tokenRequest := f.call(t, logAccessAuth{token: "ignored-catalog-credential"}, http.MethodGet, path, "", http.StatusOK, true)
	if guest.Header().Get("Cache-Control") != "no-store" || string(data) != string(signedIn) || string(data) != string(tokenRequest) {
		t.Fatal("public catalog must be uncached and independent of authentication")
	}
	for _, hidden := range []string{
		"private-channel-fixture", "private-group-fixture", "private-key-fixture", "private-catalog.example.test", "private-prompt-fixture", "private-other-prompt-fixture", upstream,
		"Ungrouped", "Case-Mismatch", "case-mismatch", "Draft-only", "Disabled-only", "Proxy-only",
		`"channel_id"`, `"model_names"`, `"name_key"`, `"system_prompt"`, `"group"`, `"version"`,
	} {
		if strings.Contains(string(data), hidden) {
			t.Errorf("public response exposed %q", hidden)
		}
	}

	catalog := decodeLogAccessData[struct {
		Currency string                    `json:"currency"`
		Groups   []model.ModelCatalogGroup `json:"groups"`
	}](t, data)
	if catalog.Currency != "积分" || len(catalog.Groups) != 3 ||
		catalog.Groups[0].Name != "First" || catalog.Groups[1].Name != "Second" ||
		catalog.Groups[2].Name != "Empty" || catalog.Groups[2].Models == nil || len(catalog.Groups[2].Models) != 0 {
		t.Fatalf("unexpected group list: %s", data)
	}
	members, repeated := catalog.Groups[0].Models, catalog.Groups[1].Models
	if len(members) != 3 || members[0].Name != "Translate" || members[1].Name != mainAlias || members[2].Name != "Stale-capabilities" ||
		len(repeated) != 1 || repeated[0].Name != mainAlias || len(repeated[0].Variants) != 2 {
		t.Fatalf("group membership or order changed: %s", data)
	}
	if rates := members[0].Variants[0].Prices; rates == nil || rates.TranslationPrice == nil || *rates.TranslationPrice != 1.5 {
		t.Fatal("missing per-million-character translation rate")
	}
	variants := members[1].Variants
	if len(variants) != 2 || strings.Join(variants[0].InputModalities, ",") != "text" || strings.Join(variants[1].InputModalities, ",") != "image" ||
		strings.Join(variants[0].OutputModalities, ",") != "text" || variants[0].ReasoningEfforts == nil || len(variants[0].ReasoningEfforts) != 0 {
		t.Fatalf("duplicate or distinct variants were not projected correctly: %s", data)
	}
	if rates := variants[0].Prices; rates == nil || rates.InputPrice == nil || *rates.InputPrice != 0 || rates.OutputPrice == nil || *rates.OutputPrice != 2 ||
		rates.Cache == nil || rates.Cache.ReadPrice == nil || *rates.Cache.ReadPrice != 0 || rates.Cache.WritePrice != nil || rates.Fast == nil || rates.Fast.OutputPrice == nil || *rates.Fast.OutputPrice != 4 ||
		len(rates.ContextTiers) != 1 || rates.ContextTiers[0].MinInputTokens != 4096 || rates.ContextTiers[0].OutputPrice == nil || *rates.ContextTiers[0].OutputPrice != 3 ||
		rates.ContextTiers[0].Fast == nil || rates.ContextTiers[0].Fast.OutputPrice == nil || *rates.ContextTiers[0].Fast.OutputPrice != 5 {
		t.Fatalf("reference rates or explicit zero were lost: %s", data)
	}
	if stale := members[2].Variants[0]; stale.InputModalities != nil || stale.OutputModalities != nil || stale.ReasoningEfforts != nil || stale.Prices != nil {
		t.Fatal("stale capabilities or missing prices must not become declared values")
	}

	if err := f.db.Model(&option).Update("value", "invalid-fixture-pricing").Error; err != nil {
		t.Fatal(err)
	}
	out, _ := f.call(t, logAccessAuth{}, http.MethodGet, path, "", http.StatusServiceUnavailable, false)
	if strings.Contains(out.Body.String(), "invalid-fixture-pricing") {
		t.Fatal("catalog failure exposed stored details")
	}
}
