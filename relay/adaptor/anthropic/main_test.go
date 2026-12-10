package anthropic

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gin-gonic/gin"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func TestNativeFastRequest(t *testing.T) {
	const baseBeta = "messages-2023-12-15"
	for _, tt := range []struct {
		name, model, version, beta string
		outbound                   bool
	}{
		{name: "blocked preview", model: "claude-opus-5", beta: baseBeta},
		{name: "enabled preview", model: "claude-opus-5", beta: baseBeta + ",fast-mode-2026-02-01", outbound: true},
		{name: "enabled native", model: "claude-opus-5-5", version: "2026-10-21", beta: baseBeta, outbound: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := &meta.Meta{ActualModelName: tt.model, OutboundFast: tt.outbound}
			a := &Adaptor{}
			a.Init(m)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set("anthropic-version", tt.version)
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			if err := a.SetupRequestHeader(c, req, m); err != nil {
				t.Fatal(err)
			}
			version := tt.version
			if version == "" {
				version = "2023-06-01"
			}
			if req.Header.Get("anthropic-version") != version || req.Header.Get("anthropic-beta") != tt.beta {
				t.Fatalf("headers = %v", req.Header)
			}
			result, err := a.ConvertRequest(c, relaymode.ChatCompletions, &model.GeneralOpenAIRequest{Model: tt.model, MaxTokens: 128})
			if err != nil {
				t.Fatal(err)
			}
			converted := result.(*Request)
			if (converted.Speed == "fast") != tt.outbound || converted.MaxTokens != 128 {
				t.Fatalf("converted = %+v", converted)
			}
		})
	}
}

func TestConvertRequestToolHistory(t *testing.T) {
	var request model.GeneralOpenAIRequest
	if err := json.Unmarshal([]byte(`{"messages":[
		{"role":"user","content":"Check both services"},
		{"role":"assistant","content":null,"tool_calls":[
			{"id":"tool_1","type":"function","function":{"name":"check","arguments":"{\"id\":9007199254740993}"}},
			{"id":"tool_2","type":"function","function":{"name":"check_other","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"tool_1","content":""},
		{"role":"tool","tool_call_id":"tool_2","content":[{"type":"text","text":"Ready"}]},
		{"role":"assistant","content":[{"type":"text","text":"Checking again"}],"tool_calls":[
			{"id":"tool_3","type":"function","function":{"name":"check","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"tool_3","content":"Ready"}
	]}`), &request); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(ConvertRequest(request).Messages)
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, []byte(`[
		{"role":"user","content":[{"type":"text","text":"Check both services"}]},
		{"role":"assistant","content":[
			{"type":"tool_use","id":"tool_1","name":"check","input":{"id":9007199254740993}},
			{"type":"tool_use","id":"tool_2","name":"check_other","input":{}}]},
		{"role":"user","content":[
			{"type":"tool_result","content":"","tool_use_id":"tool_1"},
			{"type":"tool_result","content":[{"type":"text","text":"Ready"}],"tool_use_id":"tool_2"}]},
		{"role":"assistant","content":[{"type":"text","text":"Checking again"},
			{"type":"tool_use","id":"tool_3","name":"check","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","content":"Ready","tool_use_id":"tool_3"}]}
	]`)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("converted history = %s\nwant %s", got, &want)
	}
}

const streamStart = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","model":"claude","usage":{"input_tokens":10,"output_tokens":1}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Checking"}}
data: {"type":"content_block_stop","index":0}
`

func TestStreamHandlerToolIndexesAndUsage(t *testing.T) {
	stream := streamStart + `data: {"type":"ping"}
data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_1","name":"check","input":{}}}
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"id\":"}}
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"42}"}}
data: {"type":"content_block_stop","index":1}
data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":"Also checking"}}
data: {"type":"content_block_stop","index":2}
data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"tool_2","name":"check_other","input":{}}}
data: {"type":"content_block_stop","index":3}
data: {"type":"message_delta","delta":{},"usage":{"output_tokens":3}}
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":10,"output_tokens":7}}

event: message_stop
data: {"type":"message_stop"}
`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	respErr, usage := StreamHandler(c, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})
	if respErr != nil {
		t.Fatalf("unexpected stream error: %+v", respErr)
	}
	if usage == nil || usage.PromptTokens != 10 || usage.CompletionTokens != 7 || usage.TotalTokens != 17 {
		t.Fatalf("unexpected stream usage: %+v", usage)
	}

	var ids, args [2]string
	var finishReason string
	var doneCount int
	body := recorder.Body.String()
	for _, line := range strings.Split(body, "\n") {
		if line == "" {
			continue
		}
		if line == "data: [DONE]" {
			doneCount++
			continue
		}
		var chunk openai.ChatCompletionsStreamResponse
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk); err != nil {
			t.Fatal(err)
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil {
				finishReason = *choice.FinishReason
			}
			for _, call := range choice.Delta.ToolCalls {
				if call.Index == nil || *call.Index < 0 || *call.Index >= len(ids) {
					t.Fatalf("invalid tool index in %s", line)
				}
				i := *call.Index
				if call.Id != "" {
					if ids[i] != "" {
						t.Fatalf("repeated tool id at index %d in %s", i, line)
					}
					ids[i] = call.Id
				}
				fragment, ok := call.Function.Arguments.(string)
				if !ok {
					t.Fatalf("missing tool arguments in %s", line)
				}
				args[i] += fragment
			}
		}
	}
	if ids != [2]string{"tool_1", "tool_2"} || args != [2]string{`{"id":42}`, `{}`} {
		t.Fatalf("unexpected tool calls: ids %q, args %q", ids, args)
	}
	if finishReason != "tool_calls" || doneCount != 1 || !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Fatalf("unexpected tool stream ending: %s", body)
	}
}

func TestClaudeServiceTier(t *testing.T) {
	const start = `data: {"type":"message_start","message":{"id":"msg_fixture","usage":{"input_tokens":10,"cache_read_input_tokens":5,"speed":"fast"}}}` + "\n\n"
	const stop = "data: {\"type\":\"message_stop\"}\n\n"
	for _, tt := range []struct {
		name, later, tier string
	}{
		{name: "start tier retained", tier: "fast"},
		{name: "later speed wins", later: `,"speed":"standard"`, tier: "standard"},
		{name: "malformed speed ignored", later: `,"speed":false`, tier: "fast"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			delta := `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2` + tt.later + `}}` + "\n\n"
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			resp := &http.Response{Body: io.NopCloser(strings.NewReader(start + delta + stop))}
			err, usage := StreamHandler(c, resp)
			if err != nil || usage == nil || usage.ServiceTier != tt.tier || usage.Cache == nil || usage.Cache.ReadTokens == nil || *usage.Cache.ReadTokens != 5 {
				t.Fatalf("usage = %+v, error = %v", usage, err)
			}
			if strings.Contains(w.Body.String(), `"service_tier"`) || strings.Contains(w.Body.String(), `"speed"`) {
				t.Fatalf("internal tier was forwarded: %s", w.Body)
			}
		})
	}
}

func TestNativeStreamPreservesMultilineFrames(t *testing.T) {
	const body = ": heartbeat\r\n\r\n" +
		"event: message_start\r\nid: 1\r\ndata: {\"type\":\"message_start\",\r\n" +
		"data: \"message\":{\"id\":\"msg_native\",\"usage\":{\"input_tokens\":0,\"speed\":\"fast\"}}}\r\n\r\n" +
		"event: future_event\r\n" + `data:{"type":"future_event","index":"new shape","usage":false,"future":9007199254740993}` + "\r\n\r\n" +
		"event: message_delta\r\n" + `data:{"type":"message_delta","usage":{"output_tokens":7,"speed":"standard"}}` + "\r\n\r\n" +
		"event: message_stop\r\ndata: {\"type\":\"message_stop\"}\r\n\r\n"

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
	usage, respErr := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.AnthropicMessages, IsStream: true, PromptTokens: 99})
	if respErr != nil || usage == nil || usage.PromptTokens != 0 || usage.CompletionTokens != 7 || usage.Estimated || usage.ServiceTier != "standard" {
		t.Fatalf("usage = %+v, error = %+v", usage, respErr)
	}
	if w.Body.String() != body || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("native stream changed: %q", w.Body.String())
	}
}

func TestNativeStreamWithholdsFailedTerminalFrame(t *testing.T) {
	const start = "event: message_start\n" + `data: {"type":"message_start","message":{"id":"msg_native"}}` + "\n\n"
	const block = "event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool_1","name":"look_up","input":{}}}` + "\n\n"
	const stop = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	const prelude = ": heartbeat\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"
	const upstreamErr = "event: error\n" + `data: {"error":{"type":"overloaded_error","message":"Overloaded"}}` + "\n\n"
	for _, tc := range []struct {
		name, body, code, wantBody string
		readErr, closeErr          error
	}{
		{name: "error after leading keepalives", body: prelude + upstreamErr, code: "overloaded_error"},
		{name: "error after message_start", body: start + upstreamErr, code: "overloaded_error", wantBody: start},
		{name: "terminal event without a start", body: stop, code: "incomplete_stream"},
		{name: "unclosed tool block", body: start + block + stop, code: "incomplete_stream", wantBody: start + block},
		{name: "terminal event without frame delimiter", body: start + strings.TrimSuffix(stop, "\n"), code: "read_stream_failed", wantBody: start},
		{name: "upstream read error", body: start, code: "read_stream_failed", wantBody: start, readErr: errors.New("connection interrupted")},
		{name: "upstream close error", body: start + stop, code: "close_response_body_failed", wantBody: start, closeErr: errors.New("close failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			var input io.Reader = strings.NewReader(tc.body)
			if tc.readErr != nil {
				input = io.MultiReader(input, iotest.ErrReader(tc.readErr))
			}
			body := &nativeTestBody{Reader: input, closeErr: tc.closeErr}
			resp := &http.Response{StatusCode: http.StatusOK, Body: body}
			usage, respErr := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.AnthropicMessages, IsStream: true})
			if usage != nil || respErr == nil || respErr.Code != tc.code || respErr.StreamErrorWritten || !body.closed {
				t.Fatalf("usage = %+v, error = %+v, closed = %t", usage, respErr, body.closed)
			}
			if w.Body.String() != tc.wantBody || c.Writer.Written() != (tc.wantBody != "") {
				t.Fatalf("unexpected committed response %q", w.Body.String())
			}
			if tc.wantBody == "" && w.Header().Get("Content-Type") != "" {
				t.Fatalf("stream headers set before a usable message: %v", w.Header())
			}
		})
	}
}

type nativeTestBody struct {
	io.Reader
	closed   bool
	closeErr error
}

func (b *nativeTestBody) Close() error {
	b.closed = true
	return b.closeErr
}

func TestStreamHandlerFailures(t *testing.T) {
	const upstreamError = `data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
	for _, tt := range []struct {
		name      string
		body      io.Reader
		code      string
		committed bool
	}{
		{"missing message_stop", strings.NewReader(streamStart + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`), "incomplete_stream", true},
		{"upstream error before chunks", strings.NewReader(upstreamError), "overloaded_error", false},
		{"upstream error after chunks", strings.NewReader(streamStart + upstreamError), "overloaded_error", true},
		{"malformed event", strings.NewReader(streamStart + `data: {`), "invalid_stream_event", true},
		{"read failure", io.MultiReader(strings.NewReader(streamStart), iotest.ErrReader(errors.New("connection interrupted"))), "read_stream_failed", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			respErr, usage := StreamHandler(c, &http.Response{Body: io.NopCloser(tt.body)})
			if respErr == nil || respErr.StatusCode != http.StatusBadGateway || respErr.Code != tt.code || usage != nil {
				t.Fatalf("expected gateway error %q and nil usage, got %+v and %+v", tt.code, respErr, usage)
			}
			if c.Writer.Written() != tt.committed || strings.Contains(recorder.Body.String(), "[DONE]") {
				t.Fatalf("unexpected response on stream failure: %s", recorder.Body)
			}
		})
	}
}
