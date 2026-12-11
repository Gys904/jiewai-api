package openai

import (
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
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

func TestChatStreamContextInput(t *testing.T) {
	saved := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = saved })
	const finish = `data: {"choices":[{"delta":{"content":"a test response"},"finish_reason":"stop"}]}` + "\n\n"
	const done = "data: [DONE]\n\n"
	const estimate = 40

	for _, tt := range []struct {
		name, frames string
		prompt       int
		context      model.InputContext
	}{
		{
			name: "earlier inclusive prompt survives output-only usage",
			frames: `data: {"usage":{"prompt_tokens":20,"prompt_tokens_details":{"cached_tokens":12}}}` + "\n\n" +
				`data: {"usage":{"completion_tokens":5}}` + "\n\n",
			context: model.InputContext{Tokens: 20},
		},
		{
			name: "zero survives empty usage and local estimation",
			frames: `data: {"usage":{"prompt_tokens":0}}` + "\n\n" +
				`data: {"usage":{}}` + "\n\n",
			prompt: estimate,
		},
		{
			name: "input inferred from total and output in separate frames",
			frames: `data: {"usage":{"total_tokens":36}}` + "\n\n" +
				`data: {"usage":{"completion_tokens":8}}` + "\n\n",
			context: model.InputContext{Tokens: 28},
		},
		{
			name: "paired counters take precedence over later partial usage",
			frames: `data: {"usage":{"total_tokens":36,"completion_tokens":5}}` + "\n\n" +
				`data: {"usage":{"completion_tokens":8}}` + "\n\n",
			context: model.InputContext{Tokens: 31},
		},
		{name: "missing usage uses local estimate", prompt: estimate, context: model.InputContext{Tokens: estimate, Estimated: true, MissingPrompt: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			resp := &http.Response{Body: io.NopCloser(strings.NewReader(finish + tt.frames + done))}
			usage, err := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.ChatCompletions, IsStream: true, PromptTokens: estimate})
			if err != nil || usage == nil || usage.PromptTokens != tt.prompt || usage.ContextInput == nil || *usage.ContextInput != tt.context {
				t.Fatalf("usage = %+v, error = %v, want legacy prompt %d and context %+v", usage, err, tt.prompt, tt.context)
			}
		})
	}
}

func TestChatStreamContextUsageRetainsMissingSplits(t *testing.T) {
	saved := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = saved })
	const start = `data: {"usage":{"prompt_tokens":20,"completion_tokens":6,"prompt_tokens_details":{"cached_tokens":12}}}` + "\n\n"
	const finish = `data: {"choices":[{"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	completion, cached := 6, model.CacheTokenCount(12)
	cacheDetails := &model.PromptTokensDetails{CachedTokens: &cached}
	for _, tt := range []struct {
		name, lastUsage    string
		prompt, completion int
		contextUsage       *model.ContextUsage
	}{
		{
			name: "inherit both splits for a matching prompt", lastUsage: `{"prompt_tokens":20}`, prompt: 20,
			contextUsage: &model.ContextUsage{CompletionTokens: &completion, PromptTokensDetails: cacheDetails},
		},
		{
			name: "inherit only completion tokens for a changed prompt", lastUsage: `{"prompt_tokens":25}`, prompt: 25,
			contextUsage: &model.ContextUsage{CompletionTokens: &completion},
		},
		{
			name: "explicit zero completion takes priority", lastUsage: `{"prompt_tokens":20,"completion_tokens":0}`, prompt: 20,
			contextUsage: &model.ContextUsage{PromptTokensDetails: cacheDetails},
		},
		{
			name: "output-only frame retains its output", lastUsage: `{"completion_tokens":8}`, completion: 8,
			contextUsage: &model.ContextUsage{PromptTokensDetails: cacheDetails},
		},
		{
			name: "empty final usage retains both splits through legacy estimation", lastUsage: `{}`,
			contextUsage: &model.ContextUsage{CompletionTokens: &completion, PromptTokensDetails: cacheDetails},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			body := start + `data: {"usage":` + tt.lastUsage + "}\n\n" + finish
			resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
			usage, err := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.ChatCompletions, IsStream: true})
			if err != nil || usage == nil || usage.PromptTokens != tt.prompt || usage.CompletionTokens != tt.completion || usage.PromptTokensDetails != nil ||
				!reflect.DeepEqual(usage.ContextUsage, tt.contextUsage) {
				t.Fatalf("usage = %+v, error = %v, want legacy splits %d/%d and context splits %+v", usage, err, tt.prompt, tt.completion, tt.contextUsage)
			}
		})
	}
}

func TestNonStreamUsage(t *testing.T) {
	approximate := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = approximate })

	const fixtureModel = "nonstream-fixture"
	const promptEstimate = 30
	const messageText = "message fallback"
	const legacyText = "legacy completion"
	const choices = `"choices":[{"finish_reason":"stop","message":{"content":"` + messageText + `"}}]`
	messageTokens := CountTokenText(messageText, fixtureModel)
	legacyTokens := CountTokenText(legacyText, fixtureModel)
	cacheRead, cacheWrite, shortWrite := model.CacheTokenCount(8), model.CacheTokenCount(3), model.CacheTokenCount(2)
	inputDetails := &model.PromptTokensDetails{
		CachedTokens: &cacheRead, CacheWriteTokens: &cacheWrite,
		CacheWriteTokensDetails: &model.CacheWriteTokensDetails{Tokens30m: &shortWrite},
	}
	outputDetails := &model.CompletionTokensDetails{ReasoningTokens: 3}

	for _, tt := range []struct {
		name, body  string
		want        model.Usage
		wantContext model.InputContext
		noTokenizer bool
	}{
		{
			name:        "derive omitted total and preserve reported details",
			body:        ` {"extra":true,"service_tier":"priority","usage":{"prompt_tokens":24,"completion_tokens":9,"prompt_tokens_details":{"cached_tokens":8,"cache_write_tokens":3,"cache_write_tokens_details":{"ttl_30m_tokens":2}},"completion_tokens_details":{"reasoning_tokens":3}}}` + "\n",
			want:        model.Usage{PromptTokens: 24, CompletionTokens: 9, TotalTokens: 33, PromptTokensDetails: inputDetails, CompletionTokensDetails: outputDetails, ServiceTier: "priority"},
			wantContext: model.InputContext{Tokens: 24},
		},
		{
			name:        "all explicit zero counts override local estimates",
			body:        `{` + choices + `,"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`,
			noTokenizer: true,
		},
		{
			name:        "preserve explicit zero total even with positive splits",
			body:        `{"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":0}}`,
			want:        model.Usage{PromptTokens: 12, CompletionTokens: 3},
			wantContext: model.InputContext{Tokens: 12},
		},
		{
			name:        "estimate only null input and discard its orphaned cache details",
			body:        `{` + choices + `,"usage":{"prompt_tokens":null,"completion_tokens":0,"total_tokens":null,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":0}}}`,
			want:        model.Usage{PromptTokens: promptEstimate, TotalTokens: promptEstimate, CompletionTokensDetails: &model.CompletionTokensDetails{}, Estimated: true},
			wantContext: model.InputContext{Tokens: promptEstimate, Estimated: true, MissingPrompt: true},
		},
		{
			name:        "estimate only null output and retain known input cache",
			body:        `{` + choices + `,"usage":{"prompt_tokens":14,"completion_tokens":null,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":3}}}`,
			want:        model.Usage{PromptTokens: 14, CompletionTokens: messageTokens, TotalTokens: 14 + messageTokens, PromptTokensDetails: &model.PromptTokensDetails{CachedTokens: &cacheRead}, Estimated: true},
			wantContext: model.InputContext{Tokens: 14},
		},
		{
			name: "explicit zero prompt survives output estimation",
			body: `{` + choices + `,"usage":{"prompt_tokens":0}}`,
			want: model.Usage{CompletionTokens: messageTokens, TotalTokens: messageTokens, Estimated: true},
		},
		{
			name:        "input-only prompt usage needs no estimate",
			body:        `{"data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":14}}`,
			want:        model.Usage{PromptTokens: 14, TotalTokens: 14},
			wantContext: model.InputContext{Tokens: 14},
		},
		{
			name:        "total-only usage retains the total and estimates billing splits",
			body:        `{` + choices + `,"usage":{"total_tokens":41,"prompt_tokens_details":{"cached_tokens":8}}}`,
			want:        model.Usage{PromptTokens: promptEstimate, CompletionTokens: messageTokens, TotalTokens: 41, Estimated: true},
			wantContext: model.InputContext{Tokens: promptEstimate, Estimated: true, MissingPrompt: true},
		},
		{
			name:        "reported total minus output gives the observed input context",
			body:        `{"usage":{"completion_tokens":9,"total_tokens":41}}`,
			want:        model.Usage{PromptTokens: promptEstimate, CompletionTokens: 9, TotalTokens: 41, Estimated: true},
			wantContext: model.InputContext{Tokens: 32},
		},
		{
			name:        "legacy text is counted once, with message fallback per choice",
			body:        `{"choices":[{"text":"` + legacyText + `","message":{"content":"ignored duplicate"},"finish_reason":"stop"},{"text":null,"message":{"content":"` + messageText + `"}}],"usage":null,"service_tier":"default"}`,
			want:        model.Usage{PromptTokens: promptEstimate, CompletionTokens: legacyTokens + messageTokens, TotalTokens: promptEstimate + legacyTokens + messageTokens, Estimated: true, RequestIncomplete: true, ServiceTier: "default"},
			wantContext: model.InputContext{Tokens: promptEstimate, Estimated: true, MissingPrompt: true},
		},
		{
			name:        "empty choice needs no tokenizer",
			body:        `{"usage":{"prompt_tokens":14},"choices":[{"text":"","message":{"content":null},"finish_reason":"stop"}]}`,
			want:        model.Usage{PromptTokens: 14, TotalTokens: 14, Estimated: true},
			wantContext: model.InputContext{Tokens: 14},
			noTokenizer: true,
		},
		{
			name:        "negative split remains invalid even without a total",
			body:        `{"usage":{"prompt_tokens":-1,"completion_tokens":9}}`,
			want:        model.Usage{PromptTokens: -1, CompletionTokens: 9, RequestIncomplete: true},
			wantContext: model.InputContext{Tokens: -1},
		},
		{
			name:        "unrepresentable total does not wrap or replace the splits",
			body:        `{"usage":{"prompt_tokens":` + strconv.Itoa(math.MaxInt) + `,"completion_tokens":2}}`,
			want:        model.Usage{PromptTokens: math.MaxInt, CompletionTokens: 2},
			wantContext: model.InputContext{Tokens: math.MaxInt},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The fixture model has no initialized encoder in exact mode.
			config.ApproximateTokenEnabled = !tt.noTokenizer
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tt.body))}
			failure, usage := Handler(c, resp, promptEstimate, fixtureModel)
			tt.want.ContextInput = &tt.wantContext
			if failure != nil || !reflect.DeepEqual(usage, &tt.want) {
				t.Fatalf("usage = %+v, want %+v; error = %v", usage, tt.want, failure)
			}
			if w.Code != http.StatusOK || w.Body.String() != tt.body {
				t.Fatalf("passthrough: got status %d and body %q, want status 200 and body %q", w.Code, w.Body.String(), tt.body)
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
			if err != nil || usage == nil || usage.PromptTokens != 17 || usage.CompletionTokens != 7 || usage.ServiceTier != tc.tier ||
				usage.ContextInput == nil || *usage.ContextInput != (model.InputContext{Tokens: 17}) || w.Body.String() != tc.body {
				t.Fatalf("native response: usage=%+v err=%+v body=%q", usage, err, w.Body.String())
			}
		})
	}
}

func TestResponsesStreamContextSurvivesPartialTerminalUsage(t *testing.T) {
	const earlier = "event: response.in_progress\ndata: " +
		`{"type":"response.in_progress","response":{"status":"in_progress","usage":{"input_tokens":17,"output_tokens":3,"input_tokens_details":{"cached_tokens":7}}}}` + "\n\n"
	const terminal = "event: response.completed\ndata: " +
		`{"type":"response.completed","response":{"status":"completed","usage":{}}}` + "\n\n"
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(earlier + terminal))}
	usage, err := handleResponses(c, resp, &meta.Meta{IsStream: true, PromptTokens: 40})
	completion, cached := 3, model.CacheTokenCount(7)
	wantSplits := &model.ContextUsage{CompletionTokens: &completion, PromptTokensDetails: &model.PromptTokensDetails{CachedTokens: &cached}}
	if err != nil || usage == nil || usage.ContextInput == nil || *usage.ContextInput != (model.InputContext{Tokens: 17}) ||
		usage.PromptTokens != 0 || usage.CompletionTokens != 0 || usage.PromptTokensDetails != nil ||
		!reflect.DeepEqual(usage.ContextUsage, wantSplits) || w.Body.String() != earlier+terminal {
		t.Fatalf("usage = %+v, error = %v, body = %q", usage, err, w.Body.String())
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
