package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/client"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func TestChannelModelEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		channelType            int
		baseURL, version, want string
		wantErr                error
	}{
		{name: "OpenAI default", channelType: 1, want: "https://api.openai.com/v1/models"},
		{name: "OpenAI version prefix", channelType: 1, baseURL: "http://upstream.local/gateway/v1/", want: "http://upstream.local/gateway/v1/models"},
		{name: "OpenAI Cloudflare gateway", channelType: 1, baseURL: "https://gateway.ai.cloudflare.com/v1/account/gateway/openai/", want: "https://gateway.ai.cloudflare.com/v1/account/gateway/openai/models"},
		{name: "OpenAI appends the API path", channelType: 1, baseURL: "http://upstream.local/gateway", want: "http://upstream.local/gateway/v1/models"},
		{name: "retired channel type", channelType: 8, baseURL: "http://upstream.local/gateway", wantErr: model.ErrInvalidChannelType},
		{name: "OpenAI compatible uses exact prefix", channelType: 50, baseURL: "http://upstream.local/compat/", want: "http://upstream.local/compat/models"},
		{name: "Gemini compatible default", channelType: 51, want: "https://generativelanguage.googleapis.com/v1beta/openai/models"},
		{name: "Gemini compatible override", channelType: 51, baseURL: "http://upstream.local/compat/", want: "http://upstream.local/compat/models"},
		{name: "Anthropic default", channelType: 14, want: "https://api.anthropic.com/v1/models"},
		{name: "Gemini native default", channelType: 24, want: "https://generativelanguage.googleapis.com/v1beta/models"},
		{name: "Gemini native version", channelType: 24, baseURL: "http://upstream.local/gateway", version: "v1alpha", want: "http://upstream.local/gateway/v1alpha/models"},
		{name: "OpenRouter default", channelType: 20, want: "https://openrouter.ai/api/v1/models"},
		{name: "DeepSeek default", channelType: 36, want: "https://api.deepseek.com/models"},
		{name: "Mistral default", channelType: 28, want: "https://api.mistral.ai/v1/models"},
		{name: "Groq default", channelType: 29, want: "https://api.groq.com/openai/v1/models"},
		{name: "Ollama default", channelType: 30, want: "http://localhost:11434/api/tags"},
		{name: "SiliconFlow default", channelType: 44, want: "https://api.siliconflow.cn/v1/models"},
		{name: "xAI default", channelType: 45, want: "https://api.x.ai/v1/models"},
		{name: "missing custom base", channelType: 50, wantErr: model.ErrInvalidChannelBaseURL},
		{name: "userinfo", channelType: 1, baseURL: "https://name:password@upstream.local", wantErr: model.ErrInvalidChannelBaseURL},
		{name: "query", channelType: 1, baseURL: "https://upstream.local?credential=secret", wantErr: model.ErrInvalidChannelBaseURL},
		{name: "empty query", channelType: 1, baseURL: "https://upstream.local?", wantErr: model.ErrInvalidChannelBaseURL},
		{name: "empty fragment", channelType: 1, baseURL: "https://upstream.local#", wantErr: model.ErrInvalidChannelBaseURL},
		{name: "invalid scheme", channelType: 1, baseURL: "file:///models", wantErr: model.ErrInvalidChannelBaseURL},
		{name: "invalid version path", channelType: 24, version: "v1beta/models/../other", wantErr: errChannelModelVersion},
		{name: "Azure manual", channelType: 3, wantErr: errChannelModelUnsupported},
		{name: "Bedrock manual", channelType: 33, wantErr: errChannelModelUnsupported},
		{name: "Vertex manual", channelType: 42, wantErr: errChannelModelUnsupported},
		{name: "invalid type", channelType: channeltype.Dummy, wantErr: model.ErrInvalidChannelType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, err := channelModelEndpoint(tc.channelType, tc.baseURL, tc.version)
			if err != tc.wantErr {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if err == nil && endpoint.String() != tc.want {
				t.Errorf("endpoint = %s, want %s", endpoint, tc.want)
			}
		})
	}
}

func TestFetchChannelModelsCredentials(t *testing.T) {
	const savedKey = "fixture-saved-secret"
	const draftKey = "fixture-draft-secret"
	const channelID = 35
	gateway := "http://upstream.local/gateway"
	saved := &model.Channel{Id: channelID, Type: 1, Key: savedKey}
	savedGateway := &model.Channel{Id: channelID, Type: 1, Key: savedKey, BaseURL: &gateway}
	savedGemini := &model.Channel{Id: channelID, Type: 24, Key: savedKey, Config: `{"api_version":"v1"}`}
	savedGeminiDefault := &model.Channel{Id: channelID, Type: 24, Key: savedKey}
	for _, tc := range []struct {
		name              string
		input             string
		saved             *model.Channel
		endpoint, authKey string
		gemini            bool
		wantErr           error
	}{
		{name: "draft uses first nonempty batch key", input: `{"type":1,"base_url":"","key":"\r\n ` + draftKey + ` \r\nother-key"}`, endpoint: "https://api.openai.com/v1/models", authKey: draftKey},
		{name: "stored default", input: `{"id":35,"type":1,"base_url":""}`, saved: saved, endpoint: "https://api.openai.com/v1/models", authKey: savedKey},
		{name: "same resolved default endpoint", input: `{"id":35,"type":1,"base_url":"https://api.openai.com/v1/"}`, saved: saved, endpoint: "https://api.openai.com/v1/models", authKey: savedKey},
		{name: "replaced key with edited address", input: `{"id":35,"type":1,"base_url":"http://upstream.local/gateway","key":"` + draftKey + `"}`, endpoint: gateway + "/v1/models", authKey: draftKey},
		{name: "edited address with saved key", input: `{"id":35,"type":1,"base_url":"http://upstream.local/another-path"}`, saved: savedGateway, wantErr: errChannelModelChanged},
		{name: "edited scheme with saved key", input: `{"id":35,"type":1,"base_url":"https://upstream.local/gateway"}`, saved: savedGateway, wantErr: errChannelModelChanged},
		{name: "cleared address with saved key", input: `{"id":35,"type":1,"base_url":""}`, saved: savedGateway, wantErr: errChannelModelChanged},
		{name: "edited type with saved key", input: `{"id":35,"type":50,"base_url":"https://api.openai.com/v1"}`, saved: saved, wantErr: errChannelModelChanged},
		{name: "saved Gemini config", input: `{"id":35,"type":24,"base_url":""}`, saved: savedGemini, endpoint: "https://generativelanguage.googleapis.com/v1/models", authKey: savedKey, gemini: true},
		{name: "saved Gemini default version", input: `{"id":35,"type":24,"base_url":""}`, saved: savedGeminiDefault, endpoint: "https://generativelanguage.googleapis.com/v1beta/models", authKey: savedKey, gemini: true},
		{name: "edited Gemini version with saved key", input: `{"id":35,"type":24,"base_url":"","api_version":""}`, saved: savedGemini, wantErr: errChannelModelChanged},
		{name: "unsupported type", input: `{"id":35,"type":3,"base_url":"http://upstream.local/"}`, wantErr: errChannelModelUnsupported},
		{name: "invalid type", input: `{"id":35,"type":-1,"base_url":"http://upstream.local/"}`, wantErr: model.ErrInvalidChannelType},
		{name: "invalid base", input: `{"id":35,"type":1,"base_url":"http://upstream.local/?credential=secret"}`, wantErr: model.ErrInvalidChannelBaseURL},
		{name: "missing draft key", input: `{"type":1,"base_url":""}`, wantErr: errChannelModelKey},
		{name: "trailing JSON", input: `{"type":1,"key":"` + draftKey + `"} {}`, wantErr: errChannelModelInput},
		{name: "oversized request", input: `{"type":1,"key":"` + draftKey + `"}` + strings.Repeat(" ", channelModelRequestLimit), wantErr: errChannelModelInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, dbReads := 0, 0
			setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.URL.String() != tc.endpoint || req.Header.Get("Cookie") != "" {
					t.Fatalf("unexpected upstream request %s %s", req.Method, req.URL)
				}
				if _, ok := req.Context().Deadline(); !ok {
					t.Fatal("expected an upstream deadline")
				}
				if tc.gemini {
					if req.Header.Get("x-goog-api-key") != tc.authKey || req.Header.Get("Authorization") != "" {
						t.Fatal("incorrect Gemini authentication")
					}
					return channelModelTestReply(200, `{"models":[{"name":"models/model-a"}]}`), nil
				}
				if req.Header.Get("Authorization") != "Bearer "+tc.authKey {
					t.Fatal("incorrect upstream authentication")
				}
				body := `{"data":[{"id":"model-a"},{"id":"model-a"},{"id":" "},{"id":"Bearer ` + tc.authKey + `"}],"ignored":"never-return-this"}`
				return channelModelTestReply(200, body), nil
			})
			response, raw := callChannelModelDiscovery(t, tc.input, func(id int) (*model.Channel, error) {
				dbReads++
				if tc.saved == nil || id != channelID {
					t.Fatalf("unexpected saved channel lookup for ID %d", id)
				}
				return tc.saved, nil
			})
			if (tc.saved != nil && dbReads != 1) || (tc.saved == nil && dbReads != 0) {
				t.Errorf("queried saved channels %d times", dbReads)
			}
			if strings.Contains(raw, savedKey) || strings.Contains(raw, draftKey) || strings.Contains(raw, "never-return-this") {
				t.Error("response contains upstream credentials or metadata")
			}
			if tc.wantErr != nil {
				if calls != 0 || response.Success || response.Message != tc.wantErr.Error() {
					t.Fatalf("calls = %d, response = %+v, want %v", calls, response, tc.wantErr)
				}
			} else if calls != 1 || !response.Success || !reflect.DeepEqual(response.Data, []string{"model-a"}) {
				t.Fatalf("calls = %d, response = %+v, want one unique model", calls, response)
			}
		})
	}
}

func TestFetchChannelModelsNativePagination(t *testing.T) {
	for _, tc := range []struct {
		name, path, authHeader, cursorParam string
		firstPage, secondPage               string
		channelType                         int
	}{
		{"Anthropic", "/gateway/v1/models", "x-api-key", "after_id", `{"data":[{"id":"model-a"}],"has_more":true,"last_id":"cursor+&="}`, `{"data":[{"id":"model-a"},{"id":"model-b"}],"has_more":false}`, 14},
		{"Gemini", "/gateway/v1beta/models", "x-goog-api-key", "pageToken", `{"models":[{"name":"models/model-a"}],"nextPageToken":"cursor+&="}`, `{"models":[{"name":"models/model-a"},{"name":"models/model-b"}]}`, 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path != tc.path || req.Header.Get(tc.authHeader) != "fixture-native-key" || req.Header.Get("Authorization") != "" {
					t.Fatal("incorrect native model request")
				}
				if tc.channelType == 14 && req.Header.Get("anthropic-version") != "2023-06-01" {
					t.Fatal("missing Anthropic version header")
				}
				query := req.URL.Query()
				if calls == 1 && len(query) == 0 {
					return channelModelTestReply(200, tc.firstPage), nil
				}
				if calls == 2 && len(query) == 1 && query.Get(tc.cursorParam) == "cursor+&=" {
					return channelModelTestReply(200, tc.secondPage), nil
				}
				t.Fatalf("unexpected request %d query %s", calls, req.URL.RawQuery)
				return nil, nil
			})
			input := fmt.Sprintf(`{"type":%d,"base_url":"http://upstream.local/gateway","key":"fixture-native-key"}`, tc.channelType)
			response, _ := callChannelModelDiscovery(t, input, nil)
			if !response.Success || !reflect.DeepEqual(response.Data, []string{"model-a", "model-b"}) || calls != 2 {
				t.Fatalf("calls = %d, response = %+v, want both pages deduplicated", calls, response)
			}
		})
	}
}

func TestFetchChannelModelsOllama(t *testing.T) {
	setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "http://localhost:11434/api/tags" || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected unauthenticated Ollama request to %s", req.URL)
		}
		return channelModelTestReply(200, `{"models":[{"name":"team/llama:latest"}]}`), nil
	})
	response, _ := callChannelModelDiscovery(t, `{"type":30,"base_url":""}`, nil)
	if !response.Success || !reflect.DeepEqual(response.Data, []string{"team/llama:latest"}) {
		t.Fatalf("unexpected response %+v", response)
	}
}

func TestFetchChannelModelsUpstreamErrorsAndLimits(t *testing.T) {
	const upstreamSecret = "fixture-upstream-detail"
	for _, tc := range []struct {
		name                string
		channelType, status int
		body                func(int) string
		location            string
		transportErr        error
		wantCalls           int
		wantErr             error
	}{
		{name: "redirect", channelType: 14, status: 302, location: "http://other.local/catalog", wantCalls: 1, wantErr: errChannelModelUpstream},
		{name: "upstream auth", channelType: 1, status: 403, wantCalls: 1, wantErr: errChannelModelAuth},
		{name: "upstream lacks catalog", channelType: 1, status: 404, wantCalls: 1, wantErr: errChannelModelUnavailable},
		{name: "transport", channelType: 1, transportErr: errors.New(upstreamSecret), wantCalls: 1, wantErr: errChannelModelUpstream},
		{name: "JSON without catalog", channelType: 1, status: 200, body: func(int) string { return `{"error":"` + upstreamSecret + `"}` }, wantCalls: 1, wantErr: errChannelModelUnavailable},
		{name: "invalid JSON", channelType: 1, status: 200, wantCalls: 1, wantErr: errChannelModelUpstream},
		{name: "bounded response body", channelType: 1, status: 200, body: func(int) string { return `{"data":[]}` + strings.Repeat(" ", channelModelResponseLimit) }, wantCalls: 1, wantErr: errChannelModelUpstream},
		{name: "cursor loop", channelType: 24, status: 200, body: func(int) string { return `{"models":[],"nextPageToken":"repeated"}` }, wantCalls: 2, wantErr: errChannelModelUpstream},
		{name: "page limit", channelType: 14, status: 200, body: func(call int) string {
			return fmt.Sprintf(`{"data":[{"id":"model-a"}],"has_more":true,"last_id":"cursor-%d"}`, call)
		}, wantCalls: channelModelPageLimit, wantErr: errChannelModelUpstream},
		{name: "empty catalog", channelType: 1, status: 200, body: func(int) string { return `{"data":[]}` }, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Host != "first.local" {
					t.Fatalf("followed redirect to %s", req.URL.Host)
				}
				if tc.transportErr != nil {
					return nil, tc.transportErr
				}
				body := upstreamSecret
				if tc.body != nil {
					body = tc.body(calls)
				}
				resp := channelModelTestReply(tc.status, body)
				if tc.location != "" {
					resp.Header.Set("Location", tc.location)
				}
				return resp, nil
			})
			input := fmt.Sprintf(`{"type":%d,"base_url":"http://first.local","key":"fixture-secret"}`, tc.channelType)
			response, raw := callChannelModelDiscovery(t, input, nil)
			if calls != tc.wantCalls || strings.Contains(raw, upstreamSecret) {
				t.Fatalf("calls = %d, response = %q, want %d calls and a sanitized response", calls, raw, tc.wantCalls)
			}
			if tc.wantErr != nil {
				if response.Success || response.Message != tc.wantErr.Error() {
					t.Fatalf("response = %+v, want %v", response, tc.wantErr)
				}
			} else if !response.Success || response.Data == nil || len(response.Data) != 0 {
				t.Fatalf("response = %+v, want an empty array", response)
			}
		})
	}
}

func TestRefreshChannelBalance(t *testing.T) {
	db := newAuditTestDB(t, &model.Channel{})
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	baseURL := "https://billing.example.test/gateway/v1/"
	channel := model.Channel{Type: channeltype.OpenAI, BaseURL: &baseURL, Key: "fixture-balance-key"}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}
	var paths []string
	setChannelModelTestTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Host != "billing.example.test" || req.Header.Get("Authorization") != "Bearer fixture-balance-key" {
			t.Fatalf("unexpected balance request: %s %s", req.Method, req.URL)
		}
		paths = append(paths, req.URL.Path)
		switch req.URL.Path {
		case "/gateway/v1/dashboard/billing/subscription":
			return channelModelTestReply(http.StatusOK, `{"has_payment_method":true,"hard_limit_usd":7.5}`), nil
		case "/gateway/v1/dashboard/billing/usage":
			return channelModelTestReply(http.StatusOK, `{"total_usage":125}`), nil
		default:
			t.Fatalf("unexpected balance endpoint: %s", req.URL.Path)
			return nil, nil
		}
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	id := fmt.Sprint(channel.Id)
	c.Params = gin.Params{{Key: "id", Value: id}}
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/channel/update_balance/"+id, nil)
	UpdateChannelBalance(c)
	var response struct {
		Success bool    `json:"success"`
		Balance float64 `json:"balance"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || !response.Success || response.Balance != 6.25 ||
		!reflect.DeepEqual(paths, []string{"/gateway/v1/dashboard/billing/subscription", "/gateway/v1/dashboard/billing/usage"}) {
		t.Fatalf("balance response = HTTP %d %s, paths = %v, err = %v", w.Code, w.Body, paths, err)
	}
	if saved, err := model.GetChannelById(channel.Id, false); err != nil || saved.Balance != response.Balance || saved.BalanceUpdatedTime == 0 {
		t.Fatalf("channel balance was not saved: %v", err)
	}
}

type channelModelTestTransport func(*http.Request) (*http.Response, error)

func (f channelModelTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func setChannelModelTestTransport(t *testing.T, transport channelModelTestTransport) {
	t.Helper()
	old := client.HTTPClient
	client.HTTPClient = &http.Client{Transport: transport}
	t.Cleanup(func() { client.HTTPClient = old })
}

func channelModelTestReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

type channelModelTestResponse struct {
	Success bool     `json:"success"`
	Message string   `json:"message"`
	Data    []string `json:"data"`
}

func callChannelModelDiscovery(t *testing.T, body string, load func(int) (*model.Channel, error)) (channelModelTestResponse, string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/channel/fetch_models", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.AddCookie(&http.Cookie{Name: "session", Value: "fixture-admin-session"})
	var response channelModelTestResponse
	fetchChannelModels(c, load)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected uncached HTTP 200 response, got %d", recorder.Code)
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response, recorder.Body.String()
}
