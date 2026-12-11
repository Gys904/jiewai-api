package gemini

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func TestNativeChatToolRoundTrip(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	upstream := `{"candidates":[{"content":{"parts":[{"text":"First "},{"functionCall":{"id":"native-id","name":"lookup","args":{"number":9007199254740993}}},{"text":"second"},{"functionCall":{"name":"verify"}}]},"finishReason":"STOP"},{"index":1,"content":{"parts":[{"text":"A"},{"text":"B"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":10,"thoughtsTokenCount":4,"totalTokenCount":37}}`
	respErr, usage := Handler(c, nativeTestResponse(strings.NewReader(upstream)), 99, "gemini-test")
	if respErr != nil || usage == nil || usage.PromptTokens != 23 || usage.CompletionTokens != 14 || usage.TotalTokens != 37 || usage.CompletionTokensDetails == nil || usage.CompletionTokensDetails.ReasoningTokens != 4 {
		t.Fatalf("response error = %+v, usage = %+v", respErr, usage)
	}
	var response openai.TextResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Choices) != 2 || response.Choices[1].StringContent() != "AB" || response.Choices[1].Index != 1 || response.Choices[1].FinishReason != "length" {
		t.Fatalf("unexpected choices: %+v", response.Choices)
	}
	first := response.Choices[0]
	calls := first.ToolCalls
	if first.Role != "assistant" || first.StringContent() != "First second" || first.FinishReason != "tool_calls" || len(calls) != 2 {
		t.Fatalf("unexpected assistant response: %+v", first)
	}
	if calls[0].Id != "native-id" || calls[0].Function.Arguments != `{"number":9007199254740993}` || calls[1].Id == "" || calls[1].Id == calls[0].Id || calls[1].Function.Arguments != "{}" {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}

	request := ConvertRequest(model.GeneralOpenAIRequest{Messages: []model.Message{
		{Role: "user", Content: "Check this"}, first.Message,
		{Role: "tool", ToolCallId: calls[1].Id, Content: "verified"},
		{Role: "tool", ToolCallId: calls[0].Id, Content: `{"ok":true}`},
	}})
	if len(request.Contents) != 3 || request.Contents[1].Role != "model" || request.Contents[2].Role != "user" || len(request.Contents[2].Parts) != 2 {
		t.Fatalf("invalid native conversation: %+v", request.Contents)
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"functionCall":{"id":"native-id","name":"lookup","args":{"number":9007199254740993}}`,
		`"functionResponse":{"id":"native-id","name":"lookup","response":{"ok":true}}},{"functionResponse":{"id":"` + calls[1].Id + `","name":"verify","response":{"result":"verified"}}}`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("converted request missing %s: %s", want, data)
		}
	}
}

func TestNativeStreamPreservesChunksAndUsage(t *testing.T) {
	text := strings.Repeat("a", 70<<10)
	upstream := ": heartbeat\r\n\r\n" +
		`data:{"candidates":[{"content":{"parts":[{"text":"` + text + `"},{"text":" b"},{"functionCall":{"id":"a","name":"first","args":{"x":1}}}]}}],"usageMetadata":{"promptTokenCount":12}}` + "\r\n\r\n" +
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"id":"b","name":"second"}},{"text":" c"}]},"finishReason":"STOP"}]}` + "\n\n" +
		`data: {"usageMetadata":{"candidatesTokenCount":5,"totalTokenCount":17}}` + "\n\n"
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.KeyRequestBody, []byte(`{"stream":true,"stream_options":{"include_usage":true}}`))
	usage, respErr := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(upstream)), &meta.Meta{IsStream: true, ActualModelName: "gemini-test", PromptTokens: 99})
	if respErr != nil || usage == nil || usage.ContextInput == nil || *usage.ContextInput != (model.InputContext{Tokens: 12}) {
		t.Fatalf("response error = %+v, usage = %+v", respErr, usage)
	}
	wantUsage := model.Usage{PromptTokens: 12, CompletionTokens: 5, TotalTokens: 17, ContextInput: usage.ContextInput}
	if *usage != wantUsage {
		t.Fatalf("usage = %+v, want %+v", usage, wantUsage)
	}
	wantUsage.ContextInput = nil
	frames := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n")
	if len(frames) != 5 || frames[4] != "data: [DONE]" {
		t.Fatalf("unexpected stream framing, got %d frames", len(frames))
	}
	chunks := make([]openai.ChatCompletionsStreamResponse, 4)
	for i := range chunks {
		if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[i], "data: ")), &chunks[i]); err != nil {
			t.Fatal(err)
		}
		if chunks[i].Id == "" || chunks[i].Id != chunks[0].Id || chunks[i].Created != chunks[0].Created || chunks[i].Model != "gemini-test" {
			t.Fatalf("chunk %d changed stream identity", i)
		}
	}
	for i, want := range []string{text + " b", " c"} {
		choice := chunks[i].Choices[0]
		calls := choice.Delta.ToolCalls
		if choice.Delta.StringContent() != want || len(calls) != 1 || calls[0].Id != []string{"a", "b"}[i] || calls[0].Index == nil || *calls[0].Index != i || choice.FinishReason != nil {
			t.Fatalf("chunk %d did not preserve its text and tool call", i)
		}
	}
	if chunks[0].Choices[0].Delta.Role != "assistant" || chunks[1].Choices[0].Delta.Role != "" {
		t.Fatal("assistant role should be sent once per choice")
	}
	finish := chunks[2].Choices[0].FinishReason
	if finish == nil || *finish != "tool_calls" || len(chunks[3].Choices) != 0 || !strings.Contains(frames[3], `"choices":[]`) || chunks[3].Usage == nil || *chunks[3].Usage != wantUsage {
		t.Fatal("stream is missing the tool-call finish or usage chunk")
	}
}

func TestNativeStreamErrorsDoNotEmitSuccess(t *testing.T) {
	const partial = `data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}` + "\n\n"
	const finished = `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"
	for _, tc := range []struct {
		name   string
		reader io.Reader
		code   any
		status int
	}{
		{"missing finish", strings.NewReader(partial + "data: [DONE]\n\n"), "incomplete_gemini_stream", 502},
		{"read failure after finish", io.MultiReader(strings.NewReader(partial+finished), iotest.ErrReader(io.ErrUnexpectedEOF)), "read_gemini_stream_failed", 502},
		{"malformed event", strings.NewReader(partial + `data: {"candidates":[`), "invalid_gemini_stream_data", 502},
		{"native error event", strings.NewReader(partial + `data: {"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`), 429, 429},
		{"invalid tool finish", strings.NewReader(partial + `data: {"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`), "MALFORMED_FUNCTION_CALL", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			respErr, usage := StreamHandler(c, nativeTestResponse(tc.reader), 99, "gemini-test", true)
			if respErr == nil || respErr.StatusCode != tc.status || respErr.Code != tc.code || usage != nil {
				t.Fatalf("response error = %+v, usage = %+v", respErr, usage)
			}
			body := recorder.Body.String()
			if !c.Writer.Written() || !strings.Contains(body, "partial") || strings.Contains(body, "finish_reason") || strings.Contains(body, "[DONE]") {
				t.Fatalf("invalid response on failure: %s", body)
			}
		})
	}
}

func TestNativeUsageFallback(t *testing.T) {
	saved := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = saved })
	const output = "a response with multiple tokens"
	estimated := (ChatUsageMetadata{}).toOpenAI(9, "gemini-test", output)
	if estimated.PromptTokens != 9 || estimated.CompletionTokens != openai.CountTokenText(output, "gemini-test") || estimated.TotalTokens != 9+estimated.CompletionTokens ||
		estimated.ContextInput == nil || *estimated.ContextInput != (model.InputContext{Tokens: 9, Estimated: true, MissingPrompt: true}) {
		t.Fatalf("unexpected fallback usage: %+v", estimated)
	}
	zero := 0
	actual := (ChatUsageMetadata{PromptTokenCount: &zero, CandidatesTokenCount: &zero, TotalTokenCount: &zero}).toOpenAI(9, "gemini-test", output)
	if actual != (model.Usage{ContextInput: actual.ContextInput}) || actual.ContextInput == nil || *actual.ContextInput != (model.InputContext{}) {
		t.Fatalf("explicit zero counts were replaced by estimates: %+v", actual)
	}
	actual = (ChatUsageMetadata{PromptTokenCount: &zero}).toOpenAI(9, "gemini-test", output)
	if !actual.Estimated || actual.ContextInput == nil || *actual.ContextInput != (model.InputContext{}) {
		t.Fatalf("output estimate affected reported context: %+v", actual)
	}
}

func TestGeminiContextToolInput(t *testing.T) {
	estimate, tools, candidate, thought, total, smallTotal, large, invalid := 9, 3, 5, 2, 29, 6, math.MaxInt, -1
	for _, tt := range []struct {
		name  string
		usage ChatUsageMetadata
		want  model.InputContext
	}{
		{"observed input already includes tools", ChatUsageMetadata{ToolUsePromptTokenCount: &tools, CandidatesTokenCount: &candidate, ThoughtsTokenCount: &thought, TotalTokenCount: &total}, model.InputContext{Tokens: 22}},
		{"only tool input reported", ChatUsageMetadata{ToolUsePromptTokenCount: &tools, CandidatesTokenCount: &candidate}, model.InputContext{Tokens: 12, Estimated: true, MissingPrompt: true}},
		{"remainder below known tool input needs estimate", ChatUsageMetadata{ToolUsePromptTokenCount: &tools, CandidatesTokenCount: &candidate, TotalTokenCount: &smallTotal}, model.InputContext{Tokens: 12, Estimated: true, MissingPrompt: true}},
		{"negative tools cannot cancel prompt", ChatUsageMetadata{PromptTokenCount: &estimate, ToolUsePromptTokenCount: &invalid}, model.InputContext{Tokens: -1}},
		{"prompt and tool overflow", ChatUsageMetadata{PromptTokenCount: &large, ToolUsePromptTokenCount: &tools}, model.InputContext{Tokens: -1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			usage := tt.usage.toOpenAI(estimate, "gemini-test", "")
			if usage.ContextInput == nil || *usage.ContextInput != tt.want {
				t.Fatalf("context = %+v, want %+v", usage.ContextInput, tt.want)
			}
		})
	}
}

func TestGenerateContentNativeURLAndHeaders(t *testing.T) {
	a := &Adaptor{}
	m := &meta.Meta{
		Mode:            relaymode.GeminiGenerateContent,
		BaseURL:         "https://example.test/gemini/",
		ActualModelName: "mapped/model:action?#%",
		APIKey:          "channel-key",
	}
	base := "https://example.test/gemini/"
	path := "/models/mapped%2Fmodel%3Aaction%3F%23%25"
	if got, err := a.GetRequestURL(m); err != nil || got != base+"v1beta"+path+":generateContent" {
		t.Fatalf("default native URL = %q, err = %v", got, err)
	}
	m.Config.APIVersion = "v1"
	m.IsStream = true
	target, err := a.GetRequestURL(m)
	if err != nil || target != base+"v1"+path+":streamGenerateContent?alt=sse" {
		t.Fatalf("configured native stream URL = %q, err = %v", target, err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Request.Header.Set("X-Goog-Api-Key", "client-key")
	c.Request.Header.Set("Authorization", "Bearer client-key")
	c.Request.Header.Set("Accept", "application/json")
	outbound := httptest.NewRequest(http.MethodPost, target, nil)
	if err := a.SetupRequestHeader(c, outbound, m); err != nil {
		t.Fatal(err)
	}
	if outbound.Header.Get("X-Goog-Api-Key") != m.APIKey || outbound.Header.Get("Authorization") != "" ||
		outbound.Header.Get("Content-Type") != "application/json" || outbound.Header.Get("Accept") != "text/event-stream" {
		t.Fatalf("unexpected upstream headers: %v", outbound.Header)
	}
}

func TestGenerateContentNativeJSON(t *testing.T) {
	const body = "\n" + `{"modelVersion":"gemini-test","candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"number":9007199254740993}},"thoughtSignature":"c2ln"}]},"finishReason":"SAFETY","groundingMetadata":{"custom":true}}],"usageMetadata":{"promptTokenCount":23,"toolUsePromptTokenCount":2,"cachedContentTokenCount":11,"candidatesTokenCount":10,"thoughtsTokenCount":4,"totalTokenCount":39}}` + "\n"
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	m := &meta.Meta{Mode: relaymode.GeminiGenerateContent, PromptTokens: 99}
	usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(body)), m)
	if failure != nil || usage == nil || usage.Estimated || usage.RequestIncomplete || usage.PromptTokens != 25 ||
		usage.CompletionTokens != 14 || usage.TotalTokens != 39 || usage.CompletionTokensDetails == nil ||
		usage.CompletionTokensDetails.ReasoningTokens != 4 || usage.Cache == nil || usage.Cache.ReadTokens == nil || *usage.Cache.ReadTokens != 11 ||
		usage.ContextInput == nil || *usage.ContextInput != (model.InputContext{Tokens: 25}) {
		t.Fatalf("response error = %+v, usage = %+v", failure, usage)
	}
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/json" || recorder.Body.String() != body {
		t.Fatalf("unexpected native result: %d %v %q", recorder.Code, recorder.Header(), recorder.Body.String())
	}
}

func TestGenerateContentNativePromptBlock(t *testing.T) {
	const blocked = `{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"blocked","safetyRatings":[{"blocked":true}]},"usageMetadata":{"promptTokenCount":12,"totalTokenCount":12}}`
	for _, tc := range []struct {
		name   string
		stream bool
		body   string
	}{
		{"JSON", false, blocked},
		{"SSE", true, "data: " + blocked + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			m := &meta.Meta{Mode: relaymode.GeminiGenerateContent, IsStream: tc.stream, PromptTokens: 99}
			usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(tc.body)), m)
			if failure != nil || usage == nil || !usage.RequestIncomplete || usage.Estimated || usage.PromptTokens != 12 || usage.CompletionTokens != 0 {
				t.Fatalf("response error = %+v, usage = %+v", failure, usage)
			}
			if recorder.Body.String() != tc.body {
				t.Fatalf("unexpected native result: %q", recorder.Body.String())
			}
		})
	}
}

func TestGenerateContentNativeStream(t *testing.T) {
	const prelude = "data: {\"modelVersion\":\"gemini-test\"}\r\n\r\n"
	const partial = "event: message\r\nid: 5\r\ndata: {\"candidates\":[\r\n" +
		`data: {"index":0,"content":{"parts":[{"text":"hello"},{"functionCall":{"name":"check","args":{"value":9007199254740993}},"thoughtSignature":"c2ln"}]}},` + "\r\n" +
		`data: {"index":1,"content":{"parts":[{"text":"second"}]}}],"usageMetadata":{"promptTokenCount":12,"cachedContentTokenCount":3}}` + "\r\n\r\n"
	const finish = `data: {"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"MALFORMED_FUNCTION_CALL"}],"futureField":true}` + "\n\n"
	const metrics = `data:{"usageMetadata":{"candidatesTokenCount":5,"thoughtsTokenCount":4,"totalTokenCount":21}}` + "\n\n"
	const passthrough = ": keepalive\r\n\r\n" + prelude + partial + finish + metrics
	const upstream = passthrough + "data: [DONE]\n\n"
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	m := &meta.Meta{Mode: relaymode.GeminiGenerateContent, IsStream: true, PromptTokens: 99}
	usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(upstream)), m)
	if failure != nil || usage == nil || usage.Estimated || usage.RequestIncomplete || usage.PromptTokens != 12 ||
		usage.CompletionTokens != 9 || usage.TotalTokens != 21 || usage.CompletionTokensDetails == nil ||
		usage.CompletionTokensDetails.ReasoningTokens != 4 || usage.Cache == nil || usage.Cache.ReadTokens == nil || *usage.Cache.ReadTokens != 3 ||
		usage.ContextInput == nil || *usage.ContextInput != (model.InputContext{Tokens: 12}) {
		t.Fatalf("response error = %+v, usage = %+v", failure, usage)
	}
	if recorder.Body.String() != passthrough || recorder.Header().Get("Content-Type") != "text/event-stream" || !recorder.Flushed {
		t.Fatalf("invalid native stream: %q", recorder.Body.String())
	}
}

func TestGenerateContentNativeFailures(t *testing.T) {
	const partial = `data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}},{"index":1,"finishReason":"FINISH_REASON_UNSPECIFIED"}]}` + "\n\n"
	const firstFinished = `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"
	const secondFinished = `data: {"candidates":[{"index":1,"finishReason":"STOP"}]}` + "\n\n"
	const providerError = `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`
	for _, tc := range []struct {
		name   string
		stream bool
		reader io.Reader
		status int
		code   any
		body   string
	}{
		{"invalid JSON result", false, strings.NewReader("null"), 502, "unmarshal_response_body_failed", ""},
		{"unfinished JSON candidate", false, strings.NewReader(`{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`), 502, "incomplete_gemini_response", ""},
		{"invalid usage", false, strings.NewReader(`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"thoughtsTokenCount":-1}}`), 502, "invalid_gemini_usage", ""},
		{"error before SSE headers", true, strings.NewReader(": keepalive\n\ndata: {}\n\ndata: " + providerError + "\n\n"), 429, 429, ""},
		{"upstream error after terminal frame", true, strings.NewReader(partial + firstFinished + secondFinished + "data: " + providerError + "\n\n"), 429, 429, partial + firstFinished},
		{"named SSE error", true, strings.NewReader(partial + firstFinished + secondFinished + "event: error\r\ndata: {}\r\n\r\n"), 502, "upstream_stream_error", partial + firstFinished},
		{"truncated frame", true, strings.NewReader(partial + firstFinished + strings.TrimSuffix(secondFinished, "\n")), 502, "read_gemini_stream_failed", partial + firstFinished},
		{"EOF before all candidates finish", true, strings.NewReader(partial + firstFinished), 502, "incomplete_gemini_stream", partial + firstFinished},
		{"early sentinel", true, strings.NewReader(partial + firstFinished + "data: [DONE]\n\n"), 502, "incomplete_gemini_stream", partial + firstFinished},
		{"failed read after sentinel", true, io.MultiReader(strings.NewReader(partial+firstFinished+secondFinished+"data: [DONE]\n\n"), iotest.ErrReader(io.ErrUnexpectedEOF)), 502, "read_gemini_stream_failed", partial + firstFinished},
		{"extra data after sentinel", true, strings.NewReader(partial + firstFinished + secondFinished + "data: [DONE]\n\ndata: {}\n\n"), 502, "invalid_gemini_stream_data", partial + firstFinished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			m := &meta.Meta{Mode: relaymode.GeminiGenerateContent, IsStream: tc.stream}
			usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(tc.reader), m)
			if failure == nil || failure.StatusCode != tc.status || failure.Code != tc.code || failure.StreamErrorWritten || usage != nil {
				t.Fatalf("response error = %+v, usage = %+v", failure, usage)
			}
			if recorder.Body.String() != tc.body || c.Writer.Written() != (tc.body != "") {
				t.Fatalf("unexpected output on failure: %q", recorder.Body.String())
			}
		})
	}
}

func TestGenerateContentNativeUsageFallback(t *testing.T) {
	saved := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = saved })
	const body = `{"candidates":[{"content":{"parts":[{"text":"some thought text","thought":true},{"text":"response text"},{"functionCall":{"name":"lookup","args":{"value":123}},"thoughtSignature":"ignored-for-token-estimation"}]},"finishReason":"MAX_TOKENS"}]}`
	m := &meta.Meta{Mode: relaymode.GeminiGenerateContent, PromptTokens: 17, ActualModelName: "gemini-test"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(body)), m)
	want := openai.CountTokenText(`response textlookup{"value":123}some thought text`, m.ActualModelName)
	if failure != nil || usage == nil || !usage.Estimated || usage.PromptTokens != 17 || usage.CompletionTokens != want || usage.TotalTokens != 17+want {
		t.Fatalf("response error = %+v, usage = %+v", failure, usage)
	}
}

func TestEmbeddingResponseUsage(t *testing.T) {
	const vector = `"embeddings":[{"values":[0.25,-0.5]}]`
	const estimate = 19
	estimated := model.Usage{PromptTokens: estimate, TotalTokens: estimate, Estimated: true}
	noVectors := model.Usage{RequestIncomplete: true}
	for _, tc := range []struct {
		name string
		body string
		want model.Usage
	}{
		{"reported count", `{` + vector + `,"usageMetadata":{"promptTokenCount":7}}`, model.Usage{PromptTokens: 7, TotalTokens: 7}},
		{"missing count", `{` + vector + `}`, estimated},
		{"null count", `{` + vector + `,"usageMetadata":{"promptTokenCount":null}}`, estimated},
		{"explicit zero", `{` + vector + `,"usageMetadata":{"promptTokenCount":0}}`, model.Usage{}},
		{"negative count", `{` + vector + `,"usageMetadata":{"promptTokenCount":-1}}`, estimated},
		{"malformed count", `{` + vector + `,"usageMetadata":{"promptTokenCount":"7"}}`, estimated},
		{"generation response", `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7}}`, noVectors},
		{"empty response", `{}`, noVectors},
		{"empty vector values", `{"embeddings":[{"values":[]},{}],"usageMetadata":{"promptTokenCount":7}}`, noVectors},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			m := &meta.Meta{Mode: relaymode.Embeddings, PromptTokens: estimate}
			usage, failure := (&Adaptor{}).DoResponse(c, nativeTestResponse(strings.NewReader(tc.body)), m)
			if failure != nil || usage == nil || *usage != tc.want {
				t.Fatalf("response error = %+v, usage = %+v, want %+v", failure, usage, tc.want)
			}
			if recorder.Code != http.StatusOK {
				t.Fatalf("response status = %d, want 200", recorder.Code)
			}
			var response openai.EmbeddingResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if want := (model.Usage{PromptTokens: tc.want.PromptTokens, TotalTokens: tc.want.TotalTokens}); response.Usage != want {
				t.Errorf("translated usage = %+v, want %+v", response.Usage, want)
			}
			if !tc.want.RequestIncomplete {
				if len(response.Data) != 1 || len(response.Data[0].Embedding) != 2 || response.Data[0].Embedding[0] != 0.25 || response.Data[0].Embedding[1] != -0.5 {
					t.Errorf("translated response lost the vector: %+v", response.Data)
				}
			}
		})
	}
}

func nativeTestResponse(body io.Reader) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}
}
