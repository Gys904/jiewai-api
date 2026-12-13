package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/ctxkey"
	"jiewai-api/relay/relaymode"
)

const webChatTestInput = `{"model":"fixture","messages":[{"role":"user","content":"hello"}]}`

func TestWebChatRequestRebuildsRelayBodyAndHeaders(t *testing.T) {
	model := strings.Repeat("模", 191)
	message := "Hello <test> 😄\n"
	input, err := json.Marshal(map[string]any{
		"model": model, "messages": []webChatMessage{{Role: "assistant", Content: "previous"}, {Role: "user", Content: message}},
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := webChatRequestTestEngine(func(c *gin.Context) {
		r := c.Request
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) <= 0 || time.Until(deadline) > webChatTimeout {
			t.Errorf("request context has incorrect deadline: %v", deadline)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Version") != "" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("untrusted headers reached relay: %v", r.Header)
		}
		if c.GetString(ctxkey.RequestModel) != model || c.GetInt(ctxkey.TokenId) != 0 {
			t.Errorf("unexpected context model or token")
		}
		raw, err := io.ReadAll(r.Body)
		cached, cacheErr := common.GetRequestBody(c)
		if err != nil || cacheErr != nil || !bytes.Equal(raw, cached) || r.ContentLength != int64(len(raw)) {
			t.Errorf("raw body and reusable body differ")
		}
		var fields map[string]json.RawMessage
		if err := common.UnmarshalBodyReusable(c, &fields); err != nil || len(fields) != 4 {
			t.Errorf("unexpected rebuilt body shape: %v", err)
		}
		var payload webChatRelayRequest
		if err := json.Unmarshal(raw, &payload); err != nil || payload.Model != model ||
			!payload.Stream || payload.MaxTokens != webChatMaxOutputTokens || len(payload.Messages) != 2 || payload.Messages[1].Content != message {
			t.Errorf("rebuilt body did not preserve the request with server-owned limits: %v", err)
		}
		c.Status(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, relaymode.WebChatCompletionsPath, bytes.NewReader(input))
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("Cookie", "session=fixture")
	req.Header.Set("Authorization", "fixture-untrusted-value")
	req.Header.Set("Anthropic-Version", "fixture-untrusted-version")
	req.Header.Set("Accept", "application/json")
	w := &webChatDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
	if len(w.read) != 2 || w.read[0].IsZero() || time.Until(w.read[0]) > webChatReadTimeout || !w.read[1].IsZero() ||
		len(w.write) != 1 || time.Until(w.write[0]) < webChatReadTimeout {
		t.Errorf("transport deadlines did not clear the body read limit before streaming: read=%v write=%v", w.read, w.write)
	}
}

type webChatDeadlineRecorder struct {
	*httptest.ResponseRecorder
	read, write []time.Time
}

func (w *webChatDeadlineRecorder) SetReadDeadline(d time.Time) error {
	w.read = append(w.read, d)
	return nil
}

func (w *webChatDeadlineRecorder) SetWriteDeadline(d time.Time) error {
	w.write = append(w.write, d)
	return nil
}

func TestWebChatRequestRejectsNonTextAndUntrustedFields(t *testing.T) {
	message := `{"role":"user","content":"hello"}`
	for _, body := range []string{
		`null`, `{}`, `[]`,
		`{"model":"fixture","messages":[]}`,
		`{"model":" ","messages":[` + message + `]}`,
		`{"model":" fixture","messages":[` + message + `]}`,
		`{"model":true,"messages":[` + message + `]}`,
		`{"model":"f","model":"fixture","messages":[` + message + `]}`,
		`{"Model":"fixture","messages":[` + message + `]}`,
		`{"model":"fixture","messages":[` + message + `],"stream":false}`,
		`{"model":"fixture","messages":[` + message + `],"max_tokens":4096}`,
		`{"model":"fixture","messages":[` + message + `],"user":1,"channel":2,"group":"fixture","base_url":"https://untrusted.example.test"}`,
		`{"model":"fixture","messages":[{"role":"assistant","content":"last"}]}`,
		`{"model":"fixture","messages":[{"role":"system","content":"prompt"},` + message + `]}`,
		`{"model":"fixture","messages":[{"role":"user","content":null}]}`,
		`{"model":"fixture","messages":[{"role":"user","content":"  "}]}`,
		`{"model":"fixture","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`,
		`{"model":"fixture","messages":[{"role":"user","content":"first","content":"second"}]}`,
		`{"model":"fixture","messages":[{"role":"user","content":"hello","name":"fixture"}]}`,
		`{"model":"fixture","messages":[` + strings.Repeat(message+`,`, webChatMaxMessages) + message + `]}`,
		`{"model":"fixture","messages":[{"role":"user","content":"` + strings.Repeat("模", webChatMaxMessageBytes/3+1) + `"}]}`,
		`{"model":"fixture","messages":[{"role":"user","content":"` + string([]byte{0xff}) + `"}]}`,
		webChatTestInput + ` {}`,
	} {
		if _, ok := decodeWebChatRequest([]byte(body)); ok {
			t.Errorf("accepted invalid body starting with %.100q", body)
		}
	}
}

func TestWebChatRequestEnforcesTransportAndSize(t *testing.T) {
	engine := webChatRequestTestEngine(func(c *gin.Context) {
		t.Error("invalid request reached the relay")
	})
	for _, tc := range []struct {
		name, body, contentType, encoding string
		chunked                           bool
		status                            int
	}{
		{"wrong Content-Type", webChatTestInput, "text/plain", "", false, http.StatusUnsupportedMediaType},
		{"wrong charset", webChatTestInput, "application/json; charset=latin1", "", false, http.StatusUnsupportedMediaType},
		{"gzip", webChatTestInput, "application/json", "gzip", false, http.StatusUnsupportedMediaType},
		{"body length", strings.Repeat(" ", webChatMaxBodyBytes+1), "application/json", "", false, http.StatusRequestEntityTooLarge},
		{"chunked length", strings.Repeat(" ", webChatMaxBodyBytes+1), "application/json", "", true, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, relaymode.WebChatCompletionsPath, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			if tc.chunked {
				req.ContentLength = -1
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Errorf("HTTP %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}

func TestWebChatRequestAllowsOneGenerationPerUserAndReleasesAfterCancel(t *testing.T) {
	started := make(chan struct{})
	engine := webChatRequestTestEngine(func(c *gin.Context) {
		if c.GetString(ctxkey.RequestModel) == "blocking" {
			close(started)
			<-c.Request.Context().Done()
		}
		c.Status(http.StatusNoContent)
	})
	call := func(body string, ctx context.Context, anotherAccount bool) int {
		req := httptest.NewRequest(http.MethodPost, relaymode.WebChatCompletionsPath, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if anotherAccount {
			req.Header.Set("X-Fixture-Another-Account", "1")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w.Code
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan int, 1)
	go func() {
		finished <- call(strings.Replace(webChatTestInput, `"fixture"`, `"blocking"`, 1), ctx, false)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first generation did not start")
	}
	if got := call(webChatTestInput, context.Background(), false); got != http.StatusTooManyRequests {
		t.Errorf("second generation for same user got HTTP %d", got)
	}
	if got := call(webChatTestInput, context.Background(), true); got != http.StatusNoContent {
		t.Errorf("generation for different user got HTTP %d", got)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled generation did not return")
	}
	if got := call(webChatTestInput, context.Background(), false); got != http.StatusNoContent {
		t.Errorf("generation slot was not released: HTTP %d", got)
	}
}

func webChatRequestTestEngine(relay gin.HandlerFunc) *gin.Engine {
	engine := gin.New()
	engine.POST(relaymode.WebChatCompletionsPath, WebChatDeadline, func(c *gin.Context) {
		id := 62834
		if c.GetHeader("X-Fixture-Another-Account") == "1" {
			id++
		}
		c.Set(ctxkey.Id, id)
		c.Set(ctxkey.WebChat, true)
	}, WebChatRequest, relay)
	return engine
}
