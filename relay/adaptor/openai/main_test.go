package openai

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/config"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

type brokenStream struct{}

func (brokenStream) Read([]byte) (int, error) { return 0, errors.New("upstream read failed") }

func TestChatStreamTermination(t *testing.T) {
	text := strings.Repeat("x", 100_000)
	chunk := `data:{"choices":[{"index":0,"delta":{"content":"` + text + `"}}]}` + "\n\n"
	final := `data: {"choices":[{"index":0,"finish_reason":"stop"}]}` + "\n\n"
	for _, tc := range []struct {
		name       string
		body       io.Reader
		wantErr    bool
		incomplete bool
	}{
		{name: "large event and done", body: strings.NewReader(chunk + "data: [DONE]\n\n"), incomplete: true},
		{name: "clean finish reason", body: strings.NewReader(chunk + final)},
		{name: "truncated before finish", body: strings.NewReader(chunk), wantErr: true},
		{name: "read error after final choice", body: io.MultiReader(strings.NewReader(chunk+final), brokenStream{}), wantErr: true},
		{name: "upstream error event", body: strings.NewReader(chunk + `data: {"error":{"message":"unavailable"}}` + "\n\n"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			resp := &http.Response{Body: io.NopCloser(tc.body)}
			err, output, usage := StreamHandler(c, resp, relaymode.ChatCompletions)
			if tc.wantErr {
				if err == nil || err.StatusCode != http.StatusBadGateway || strings.Contains(w.Body.String(), "[DONE]") {
					t.Fatalf("error = %v, emitted done = %v", err, strings.Contains(w.Body.String(), "[DONE]"))
				}
				return
			}
			if incomplete := usage != nil && usage.RequestIncomplete; incomplete != tc.incomplete {
				t.Fatalf("incomplete = %v, want %v", incomplete, tc.incomplete)
			}
			if err != nil || output != text || !strings.Contains(w.Body.String(), "data: [DONE]") {
				t.Fatalf("error = %v, output length = %d, emitted done = %v", err, len(output), strings.Contains(w.Body.String(), "[DONE]"))
			}
		})
	}
}

func TestChatServiceTier(t *testing.T) {
	approximate := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = approximate })
	const early = `data: {"service_tier":"priority"}` + "\n\n"
	const conflict = `data: {"service_tier":"default"}` + "\n\n"
	const final = `data: {"choices":[{"finish_reason":"stop"}]}` + "\n\n"
	const finalDefault = `data: {"choices":[{"finish_reason":"stop"}],"service_tier":"default"}` + "\n\n"
	const usageOnly = `data: {"choices":[],"usage":{"total_tokens":21},"service_tier":"priority"}` + "\n\n"
	const done = "data: [DONE]\n\n"

	for _, tt := range []struct {
		name, body, tier string
		incomplete       bool
	}{
		{name: "early tier survives estimation", body: early + final + done, tier: "priority"},
		{name: "finished choice resolves conflict", body: early + conflict + finalDefault + done, tier: "default"},
		{name: "conflict with no final tier", body: early + conflict + final + done},
		{name: "usage-only confirms tier", body: early + finalDefault + usageOnly + done, tier: "priority"},
		{name: "usage-only proves completion", body: usageOnly + done, tier: "priority"},
		{name: "malformed tier does not fail", body: early + strings.Replace(finalDefault, `"default"`, `{}`, 1) + done, tier: "priority"},
		{name: "tier alone does not prove completion", body: early + done, tier: "priority", incomplete: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			resp := &http.Response{Body: io.NopCloser(strings.NewReader(tt.body))}
			usage, err := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.ChatCompletions, IsStream: true, PromptTokens: 10})
			if err != nil || usage == nil || usage.ServiceTier != tt.tier || usage.RequestIncomplete != tt.incomplete {
				t.Fatalf("usage = %+v, error = %v", usage, err)
			}
		})
	}
}

func TestOpenAIBaseURL(t *testing.T) {
	for _, tc := range []struct {
		base, want  string
		channelType int
	}{
		{"https://example.com", "https://example.com/v1/responses", channeltype.OpenAI},
		{"http://v1", "http://v1/v1/responses", channeltype.OpenAI},
		{"https://example.com/gateway/v1/", "https://example.com/gateway/v1/responses", channeltype.OpenAI},
		{"https://example.com/compat/", "https://example.com/compat/responses", channeltype.OpenAICompatible},
		{"https://example.com/gateway", "https://example.com/gateway/v1/responses", channeltype.Custom},
	} {
		if got := GetFullRequestURL(tc.base, "/v1/responses", tc.channelType); got != tc.want {
			t.Errorf("base %q, type %d: got %q, want %q", tc.base, tc.channelType, got, tc.want)
		}
	}
}

func TestResponsesPassthrough(t *testing.T) {
	result := `{"id":"resp_local","object":"response","status":"completed","service_tier":"default","output":[],"usage":{"input_tokens":17,"output_tokens":7}}`
	progress := "event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"status\":\"in_progress\",\"service_tier\":\"priority\"}}\n\n"
	delta := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":3,\"delta\":\"abc\"}\n\n"
	terminal := "event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":" + result + "}\n\n"
	for _, tc := range []struct {
		name, body, tier string
		stream, wantErr  bool
	}{
		{name: "JSON", body: result, tier: "default"},
		{name: "native SSE", body: progress + delta + terminal, tier: "default", stream: true},
		{name: "ignore progress tier", body: progress + strings.Replace(terminal, `"service_tier":"default",`, "", 1), stream: true},
		{name: "nonterminal response in final event", body: progress + strings.Replace(terminal, `"status":"completed"`, `"status":"in_progress"`, 1), stream: true, wantErr: true},
		{name: "interrupted SSE", body: delta, stream: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}
			usage, err := handleResponses(c, resp, &meta.Meta{IsStream: tc.stream})
			if tc.wantErr {
				if err == nil || usage != nil || !err.StreamErrorWritten || !strings.Contains(w.Body.String(), "event: error\n") || strings.Contains(w.Body.String(), "[DONE]") {
					t.Fatalf("interrupted response: usage=%+v err=%+v body=%q", usage, err, w.Body.String())
				}
				return
			}
			if err != nil || usage == nil || usage.PromptTokens != 17 || usage.CompletionTokens != 7 || usage.ServiceTier != tc.tier || w.Body.String() != tc.body {
				t.Fatalf("native response: usage=%+v err=%+v body=%q", usage, err, w.Body.String())
			}
		})
	}
}

func TestConvertStreamUsageIsOptIn(t *testing.T) {
	original := config.EnforceIncludeUsage
	t.Cleanup(func() { config.EnforceIncludeUsage = original })
	a := &Adaptor{}
	for _, enforce := range []bool{false, true} {
		config.EnforceIncludeUsage = enforce
		request := &model.GeneralOpenAIRequest{Stream: true}
		_, err := a.ConvertRequest(nil, relaymode.ChatCompletions, request)
		if err != nil || (request.StreamOptions != nil && request.StreamOptions.IncludeUsage) != enforce {
			t.Fatalf("enforce = %v, options = %+v, err = %v", enforce, request.StreamOptions, err)
		}
	}
}
