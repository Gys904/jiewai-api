package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func TestTokenModelScopeLifecycle(t *testing.T) {
	f := newNativeRelayFixture(t)
	if err := f.db.AutoMigrate(&model.ModelGroup{}); err != nil {
		t.Fatal(err)
	}
	const outside = "scope-unavailable-model"
	otherChannel := model.Channel{Type: channeltype.OpenAI, Group: "another-account-group", Name: "scope fixture", Models: outside}
	if err := otherChannel.Insert(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	createGroup := func(name string, names ...string) model.ModelGroup {
		t.Helper()
		group, err := model.CreateModelGroup(ctx, name, names)
		if err != nil {
			t.Fatal(err)
		}
		return group
	}
	first := createGroup("First scope", nativeClaudeAlias, outside)
	second := createGroup("Second scope", nativeGeminiAlias, nativeClaudeAlias)
	createGroup("Hidden scope", outside)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("isolated-token-scope-test"))))
	engine.Use(func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", f.user.Id)
		session.Set("username", f.user.Username)
		session.Set("role", model.RoleCommonUser)
		session.Set("status", model.UserStatusEnabled)
	})
	SetApiRouter(engine)
	call := func(method, path string, fields map[string]any, wantSuccess bool) json.RawMessage {
		t.Helper()
		var payload []byte
		if fields != nil {
			var err error
			payload, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		if fields != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		var response struct {
			Success bool            `json:"success"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response.Success != wantSuccess {
			t.Fatalf("%s %s: status %d, success=%t, message=%q, decode=%v", method, path, w.Code, response.Success, response.Message, err)
		}
		return response.Data
	}

	options := call(http.MethodGet, "/api/token/model-options", nil, true)
	var available struct {
		Models []string `json:"models"`
		Groups []struct {
			ID         int      `json:"id"`
			ModelNames []string `json:"model_names"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(options, &available); err != nil || len(available.Models) != 4 || len(available.Groups) != 2 ||
		bytes.Contains(options, []byte(outside)) || bytes.Contains(options, []byte("Hidden scope")) {
		t.Fatalf("unexpected model options for ordinary account: %s; decode=%v", options, err)
	}
	if available.Groups[0].ID != first.Id || !reflect.DeepEqual(available.Groups[0].ModelNames, []string{nativeClaudeAlias}) {
		t.Fatalf("group members were not filtered by account: %+v", available.Groups[0])
	}

	create := func(fields map[string]any, success bool) model.Token {
		t.Helper()
		fields["name"], fields["expired_time"], fields["unlimited_quota"] = "scope fixture", -1, true
		data := call(http.MethodPost, "/api/token/", fields, success)
		var token model.Token
		if success {
			if err := json.Unmarshal(data, &token); err != nil || token.Id == 0 {
				t.Fatalf("create returned no token: %v", err)
			}
		}
		return token
	}
	for _, fields := range []map[string]any{
		{"model_scope": "all", "models": nil},
		{"model_scope": "models", "models": ""},
		{"model_scope": "models", "models": outside},
		{"model_scope": "groups", "model_group_ids": []int{}, "expected_models": []string{nativeClaudeAlias}},
		{"model_scope": "groups", "model_group_ids": []int{first.Id}, "expected_models": []string{nativeClaudeAlias}, "models": nativeClaudeAlias},
		{"model_scope": "groups", "model_group_ids": []int{first.Id}, "expected_models": []string{nativeClaudeAlias, outside}},
	} {
		create(fields, false)
	}
	legacy := create(map[string]any{"models": nativeGeminiAlias}, true)
	if legacy.Models == nil || *legacy.Models != nativeGeminiAlias || len(legacy.ModelGroupIDs) != 0 {
		t.Fatal("legacy token models were not preserved")
	}
	all := create(map[string]any{"model_scope": "all"}, true)
	if all.Models != nil || len(all.ModelGroupIDs) != 0 {
		t.Fatal("explicit all unexpectedly restricted the token")
	}
	token := create(map[string]any{
		"model_scope": "groups", "model_group_ids": []int{second.Id, first.Id}, "expected_models": []string{nativeGeminiAlias, nativeClaudeAlias},
	}, true)
	assertStored := func(wantModels string, groupIDs ...int) {
		t.Helper()
		stored, err := model.GetTokenByIds(token.Id, f.user.Id)
		if err != nil {
			t.Fatal(err)
		}
		models := ""
		if stored.Models != nil {
			models = *stored.Models
		}
		if models != wantModels || len(stored.ModelGroupIDs) != len(groupIDs) || len(groupIDs) > 0 && !reflect.DeepEqual(stored.ModelGroupIDs, groupIDs) {
			t.Fatalf("stored scope: models=%q, groups=%v; want models=%q, groups=%v", models, stored.ModelGroupIDs, wantModels, groupIDs)
		}
	}
	assertVisible := func(want ...string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		var response struct {
			Data []struct{ ID string } `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
			t.Fatalf("models list returned HTTP %d: %s", w.Code, w.Body)
		}
		var got []string
		for _, item := range response.Data {
			got = append(got, item.ID)
		}
		sort.Strings(got)
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("visible models=%v, want %v", got, want)
		}
	}
	update := func(fields map[string]any, success bool) {
		t.Helper()
		fields["id"], fields["name"], fields["expired_time"] = token.Id, "edited scope fixture", -1
		call(http.MethodPut, "/api/token/", fields, success)
	}

	initial := nativeClaudeAlias + "," + nativeGeminiAlias
	assertStored(initial, first.Id, second.Id)
	assertVisible(nativeClaudeAlias, nativeGeminiAlias)
	if _, err := model.UpdateModelGroup(ctx, first.Id, first.Version, first.Name, []string{nativeGeminiModel, outside}); err != nil {
		t.Fatal(err)
	}
	if err := model.DeleteModelGroup(ctx, second.Id, second.Version); err != nil {
		t.Fatal(err)
	}
	update(map[string]any{}, true) // Editing the name must not recalculate the scope.
	if renamed, err := model.GetTokenByIds(token.Id, f.user.Id); err != nil || renamed.Name != "edited scope fixture" {
		t.Fatal("new name was not saved")
	}
	assertStored(initial, first.Id, second.Id)
	update(map[string]any{"model_scope": "groups", "model_group_ids": []int{second.Id, first.Id},
		"expected_models": []string{nativeClaudeAlias, nativeGeminiAlias}}, true)
	assertStored(initial, first.Id, second.Id)
	assertVisible(nativeClaudeAlias, nativeGeminiAlias)
	w := f.post(t, "/v1/chat/completions", `{"model":"`+nativeGeminiModel+`","messages":[{"role":"user","content":"hello"}]}`,
		"Authorization", "Bearer sk-"+token.Key, 0, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("recent group addition was unexpectedly allowed: HTTP %d", w.Code)
	}

	update(map[string]any{"model_scope": "groups", "model_group_ids": []int{first.Id}, "expected_models": []string{nativeClaudeAlias}}, false)
	assertStored(initial, first.Id, second.Id)
	update(map[string]any{"model_scope": "groups", "model_group_ids": []int{first.Id}, "expected_models": []string{nativeGeminiModel}}, true)
	assertStored(nativeGeminiModel, first.Id)
	assertVisible(nativeGeminiModel)
	update(map[string]any{"model_scope": "models", "models": nativeGeminiModel}, true)
	assertStored(nativeGeminiModel) // Switching mode clears the group IDs even if the resulting whitelist is identical.
	update(map[string]any{"model_scope": "models", "models": nativeClaudeAlias}, true)
	assertStored(nativeClaudeAlias)
	assertVisible(nativeClaudeAlias)
	update(map[string]any{"model_scope": "all"}, true)
	assertStored("")
	assertVisible(nativeClaudeAlias, nativeClaudeModel, nativeGeminiAlias, nativeGeminiModel)
}
