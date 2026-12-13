package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func TestFetchChannelModelsRequiresAdminAndJSON(t *testing.T) {
	var upstreamCalls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamCalls, 1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
	}))
	t.Cleanup(upstream.Close)
	oldClient, oldRedis := client.HTTPClient, common.RedisEnabled
	client.HTTPClient, common.RedisEnabled = upstream.Client(), false
	t.Cleanup(func() { client.HTTPClient, common.RedisEnabled = oldClient, oldRedis })

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-session-secret"))))
	engine.Use(func(c *gin.Context) {
		username := c.Request.Header.Get("X-Test-User")
		if username == "" {
			return
		}
		role := model.RoleCommonUser
		if username == "admin" {
			role = model.RoleAdminUser
		}
		session := sessions.Default(c)
		session.Set("username", username)
		session.Set("role", role)
		session.Set("id", 50981)
		session.Set("status", model.UserStatusEnabled)
	})
	SetApiRouter(engine)

	jsonType := []string{"application/json"}
	body := fmt.Sprintf(`{"type":1,"base_url":%q,"key":"fixture-key"}`, upstream.URL)
	for _, tc := range []struct {
		name, user   string
		contentTypes []string
		status       int
		success      bool
	}{
		{name: "unauthenticated", contentTypes: jsonType, status: http.StatusUnauthorized},
		{name: "member", user: "member", contentTypes: jsonType, status: http.StatusOK},
		{name: "missing type", user: "admin", status: http.StatusUnsupportedMediaType},
		{name: "plain text", user: "admin", contentTypes: []string{"text/plain; charset=UTF-8"}, status: http.StatusUnsupportedMediaType},
		{name: "urlencoded form", user: "admin", contentTypes: []string{"application/x-www-form-urlencoded"}, status: http.StatusUnsupportedMediaType},
		{name: "multipart form", user: "admin", contentTypes: []string{"multipart/form-data; boundary=fixture"}, status: http.StatusUnsupportedMediaType},
		{name: "malformed type", user: "admin", contentTypes: []string{"application/json; charset"}, status: http.StatusUnsupportedMediaType},
		{name: "ambiguous types", user: "admin", contentTypes: []string{"application/json", "text/plain"}, status: http.StatusUnsupportedMediaType},
		{name: "admin JSON", user: "admin", contentTypes: jsonType, status: http.StatusOK, success: true},
		{name: "admin JSON with charset", user: "admin", contentTypes: []string{"application/json; charset=utf-8"}, status: http.StatusOK, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCalls := atomic.LoadInt32(&upstreamCalls)
			if tc.success {
				wantCalls++
			}
			req := httptest.NewRequest(http.MethodPost, "/api/admin/channel/fetch_models", strings.NewReader(body))
			req.Header.Set("X-Test-User", tc.user)
			for _, contentType := range tc.contentTypes {
				req.Header.Add("Content-Type", contentType)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)

			var result struct {
				Success bool     `json:"success"`
				Message string   `json:"message"`
				Data    []string `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != tc.status || result.Success != tc.success {
				t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body)
			}
			if tc.status == http.StatusUnsupportedMediaType && result.Message != "请求参数无效。" {
				t.Fatalf("unexpected media-type error %q", result.Message)
			}
			if tc.success && (len(result.Data) != 1 || result.Data[0] != "fixture-model") {
				t.Fatalf("unexpected model list %v", result.Data)
			}
			if got := atomic.LoadInt32(&upstreamCalls); got != wantCalls {
				t.Fatalf("mock server received %d requests, want %d", got, wantCalls)
			}
		})
	}
}

func TestChannelMetadataRequests(t *testing.T) {
	f := newNativeRelayFixture(t)
	if err := f.db.AutoMigrate(&model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("channel-metadata-test"))))
	engine.Use(func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("username", f.user.Username)
		session.Set("role", model.RoleAdminUser)
		session.Set("id", f.user.Id)
		session.Set("status", model.UserStatusEnabled)
	})
	SetApiRouter(engine)
	call := func(t *testing.T, method string, fields map[string]any, wantError string) {
		t.Helper()
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/admin/channel/", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		var result struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK ||
			result.Success != (wantError == "") || !strings.Contains(result.Message, wantError) {
			t.Fatalf("%s /api/admin/channel/ returned HTTP %d, %s", method, w.Code, w.Body)
		}
	}

	original, err := model.GetChannelById(f.gemini.channel.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	const rejectedName = "rejected metadata fixture"
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		for _, tc := range []struct {
			name, field string
			value       any
			wantError   string
		}{
			{"model allowlist", "models", "fixture-model", `unknown field "models"`},
			{"empty model allowlist", "models", "", `unknown field "models"`},
			{"model mapping", "model_mapping", nil, `unknown field "model_mapping"`},
			{"old provider value", "other", "v1", `unknown field "other"`},
			{"channel system prompt", "system_prompt", "fixture prompt", `unknown field "system_prompt"`},
			{"upstream balance", "balance", 10, `unknown field "balance"`},
			{"retired type", "type", 8, model.ErrInvalidChannelType.Error()},
			{"unknown type", "type", 0, model.ErrInvalidChannelType.Error()},
			{"type out of range", "type", channeltype.Dummy, model.ErrInvalidChannelType.Error()},
			{"null type", "type", nil, model.ErrInvalidChannelType.Error()},
			{"noncanonical API version", "config", `{"API_VERSION":"v1","api_version":"v1beta"}`, `"api_version"`},
			{"noncanonical credential", "config", `{"Region":"fixture-region"}`, `"region"`},
			{"channel Fast option", "config", `{"allow_fast":true}`, "Fast"},
			{"config is not an object", "config", `[]`, "JSON"},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				fields := map[string]any{"name": rejectedName, "key": "fixture-key"}
				if method == http.MethodPost {
					fields["type"] = channeltype.Gemini
				} else {
					fields["id"] = original.Id
				}
				fields[tc.field] = tc.value
				call(t, method, fields, tc.wantError)
			})
		}
	}
	var rejected int64
	if err := f.db.Model(&model.Channel{}).Where("name = ?", rejectedName).Count(&rejected).Error; err != nil || rejected != 0 {
		t.Fatalf("rejected metadata changed %d channels: %v", rejected, err)
	}
	if saved, err := model.GetChannelById(original.Id, true); err != nil || !reflect.DeepEqual(saved, original) {
		t.Fatalf("rejected metadata did not leave the channel unchanged: %v", err)
	}

	const batchName = "exact prefix fixture"
	const prefix = "https://upstream.test/gateway/compat"
	const opaqueConfig = `{"extra":{"API_VERSION":"opaque","options":[1,true,null]}}`
	call(t, http.MethodPost, map[string]any{
		"type": 50, "name": batchName, "key": "first-fixture-key\nsecond-fixture-key",
		"base_url": prefix, "group": f.user.Group, "weight": 3, "priority": 4,
		"status": model.ChannelStatusManuallyDisabled, "config": opaqueConfig,
	}, "")
	var batch []model.Channel
	if err := f.db.Where("name = ?", batchName).Order("id").Find(&batch).Error; err != nil || len(batch) != 2 {
		t.Fatalf("batch create returned %d channels: %v", len(batch), err)
	}
	for i, key := range []string{"first-fixture-key", "second-fixture-key"} {
		ch := batch[i]
		if ch.Type != channeltype.OpenAICompatible || ch.Key != key || ch.GetBaseURL() != prefix || ch.Group != f.user.Group ||
			ch.Weight == nil || *ch.Weight != 3 || ch.GetPriority() != 4 || ch.Status != model.ChannelStatusManuallyDisabled ||
			ch.Config != opaqueConfig || ch.Models != "" || len(ch.GetModelMapping()) != 0 {
			t.Fatal("batch channel metadata did not round trip")
		}
	}

	for _, tc := range []struct {
		channelType int
		config      string
		want        model.ChannelConfig
	}{
		{channeltype.AwsClaude, `{"region":"us-west-2","ak":"fixture-access","sk":"fixture-secret"}`,
			model.ChannelConfig{Region: "us-west-2", AK: "fixture-access", SK: "fixture-secret"}},
		{channeltype.VertextAI, `{"region":"global","vertex_ai_project_id":"fixture-project","vertex_ai_adc":"{\"client_email\":\"fixture@example.test\"}"}`,
			model.ChannelConfig{Region: "global", VertexAIProjectID: "fixture-project", VertexAIADC: `{"client_email":"fixture@example.test"}`}},
	} {
		id := batch[0].Id
		call(t, http.MethodPut, map[string]any{"id": id, "type": tc.channelType, "base_url": "", "config": tc.config}, "")
		saved, err := model.GetChannelById(id, true)
		if err != nil || saved.Type != tc.channelType || saved.Config != tc.config || saved.GetBaseURL() != "" {
			t.Fatalf("provider switch did not save its metadata: %v", err)
		}
		if cfg, err := saved.LoadConfig(); err != nil || cfg != tc.want {
			t.Fatalf("provider credentials did not round trip: %v", err)
		}
	}

	call(t, http.MethodPut, map[string]any{"id": original.Id, "status": model.ChannelStatusManuallyDisabled, "weight": 0, "priority": 6}, "")
	saved, err := model.GetChannelById(original.Id, true)
	if err != nil || saved.Status != model.ChannelStatusManuallyDisabled || saved.GetPriority() != 6 || saved.Weight == nil || *saved.Weight != 0 ||
		saved.Models != original.Models || !reflect.DeepEqual(saved.ModelMapping, original.ModelMapping) {
		t.Fatalf("metadata update changed managed models or failed to save status/priority: %v", err)
	}
	var abilities []model.Ability
	if err := f.db.Where("channel_id = ?", original.Id).Find(&abilities).Error; err != nil || len(abilities) != 2 {
		t.Fatalf("metadata update left %d abilities: %v", len(abilities), err)
	}
	for _, ability := range abilities {
		if ability.Enabled || ability.Priority == nil || *ability.Priority != 6 {
			t.Fatal("metadata update did not refresh ability status/priority")
		}
	}
}
