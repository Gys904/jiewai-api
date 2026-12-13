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
)

const (
	turnstileFixtureSite   = "fixture-site"
	turnstileFixtureSecret = "fixture+secret"
)

type turnstileFixtureTransport func(*http.Request) (*http.Response, error)

func (f turnstileFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	return f(r)
}

func turnstileFixtureOptions() (bool, string, string) {
	return true, turnstileFixtureSite, turnstileFixtureSecret
}

func turnstileFixtureRouter(check gin.HandlerFunc) *gin.Engine {
	router := gin.New()
	router.GET("/protected", check, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return router
}

func assertTurnstileFailure(t *testing.T, rec *httptest.ResponseRecorder, wantMessage string) {
	t.Helper()
	if cache := rec.Header().Get("Cache-Control"); cache != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cache)
	}
	var body struct {
		Success *bool  `json:"success"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil ||
		body.Success == nil || *body.Success || body.Code != "turnstile_error" || body.Message != wantMessage {
		t.Fatalf("got HTTP %d body %s, want turnstile_error with message %q", rec.Code, rec.Body, wantMessage)
	}
}

func TestTurnstileVerifiesEachRequest(t *testing.T) {
	tokens := []string{"fixture+challenge", "another&challenge"}
	var calls int
	transport := turnstileFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://challenges.cloudflare.com/turnstile/v0/siteverify" {
			t.Fatalf("unexpected Siteverify target: %s %s", r.Method, r.URL)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if calls >= len(tokens) || len(r.PostForm) != 3 || r.PostForm.Get("secret") != turnstileFixtureSecret ||
			r.PostForm.Get("response") != tokens[calls] || r.PostForm.Get("remoteip") != "192.0.2.45" {
			t.Fatal("unexpected Siteverify form")
		}
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"success":true,"error-codes":[]}`))}, nil
	})
	router := turnstileFixtureRouter(turnstileCheck(turnstileFixtureOptions, transport, time.Second))
	for _, token := range tokens {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("X-Turnstile-Token", token)
		req.RemoteAddr = "192.0.2.45:4321"
		router.ServeHTTP(rec, req)
		if req.Header.Get("X-Turnstile-Token") != "" {
			t.Fatal("the consumed token was left on the request")
		}
		if rec.Code != http.StatusNoContent || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("got HTTP %d with headers %v, want uncached handler response without a session write", rec.Code, rec.Header())
		}
	}
	if calls != len(tokens) {
		t.Fatalf("got %d Siteverify calls, want %d", calls, len(tokens))
	}
}

func TestTurnstileLocalDecisions(t *testing.T) {
	for _, test := range []struct {
		name, target, token, siteKey, secretKey, wantMessage string
		enabled                                              bool
	}{
		{name: "disabled", target: "/protected"},
		{name: "no token", target: "/protected", enabled: true, siteKey: turnstileFixtureSite, secretKey: turnstileFixtureSecret, wantMessage: "请先完成人机验证。"},
		{name: "legacy query only", target: "/protected?turnstile=ignored", enabled: true, siteKey: turnstileFixtureSite, secretKey: turnstileFixtureSecret, wantMessage: "请先完成人机验证。"},
		{name: "blank header", target: "/protected", enabled: true, token: " ", siteKey: turnstileFixtureSite, secretKey: turnstileFixtureSecret, wantMessage: "请先完成人机验证。"},
		{name: "oversized token", target: "/protected", enabled: true, token: strings.Repeat("x", turnstileTokenLimit+1), siteKey: turnstileFixtureSite, secretKey: turnstileFixtureSecret, wantMessage: "人机验证失败，请重新验证。"},
		{name: "blank site key", target: "/protected", enabled: true, token: "fixture-token", siteKey: " ", secretKey: turnstileFixtureSecret, wantMessage: "站点人机验证未正确配置，请联系管理员。"},
		{name: "blank secret key", target: "/protected", enabled: true, token: "fixture-token", siteKey: turnstileFixtureSite, secretKey: " ", wantMessage: "站点人机验证未正确配置，请联系管理员。"},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := turnstileFixtureTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("Siteverify should not be called")
				return nil, nil
			})
			options := func() (bool, string, string) { return test.enabled, test.siteKey, test.secretKey }
			router := turnstileFixtureRouter(turnstileCheck(options, transport, time.Second))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, test.target, nil)
			if test.token != "" {
				req.Header.Set("X-Turnstile-Token", test.token)
			}
			router.ServeHTTP(rec, req)
			if test.wantMessage == "" {
				if rec.Code != http.StatusNoContent || rec.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("got HTTP %d with headers %v, want uncached handler response", rec.Code, rec.Header())
				}
				return
			}
			assertTurnstileFailure(t, rec, test.wantMessage)
		})
	}
}

func TestTurnstileSiteverifyFailures(t *testing.T) {
	const unavailable = "人机验证服务暂不可用，请稍后重试。"
	for _, test := range []struct {
		name, body, wantMessage string
		status                  int
		transportErr            error
	}{
		{name: "rejected", body: `{"success":false,"error-codes":["invalid-input-response"]}`, wantMessage: "人机验证失败，请重新验证。"},
		{name: "invalid secret", body: `{"success":false,"error-codes":["invalid-input-secret"]}`, wantMessage: "站点人机验证未正确配置，请联系管理员。"},
		{name: "provider failure", body: `{"success":false,"error-codes":["internal-error"]}`, wantMessage: unavailable},
		{name: "transport failure", transportErr: io.ErrUnexpectedEOF, wantMessage: unavailable},
		{name: "HTTP failure", status: http.StatusServiceUnavailable, body: `{"success":true}`, wantMessage: unavailable},
		{name: "redirect", status: http.StatusTemporaryRedirect, body: "Redirect", wantMessage: unavailable},
		{name: "malformed response", body: `{"success":`, wantMessage: unavailable},
		{name: "missing result", body: `{}`, wantMessage: unavailable},
		{name: "oversized response", body: `{"success":true}` + strings.Repeat(" ", turnstileResponseLimit), wantMessage: unavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			transport := turnstileFixtureTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if calls != 1 {
					t.Fatal("Siteverify should not retry or follow redirects")
				}
				if test.transportErr != nil {
					return nil, test.transportErr
				}
				status := test.status
				if status == 0 {
					status = http.StatusOK
				}
				reply := &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(test.body))}
				if status == http.StatusTemporaryRedirect {
					reply.Header = http.Header{"Location": {"https://redirect.invalid/"}}
				}
				return reply, nil
			})
			router := turnstileFixtureRouter(turnstileCheck(turnstileFixtureOptions, transport, time.Second))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req.Header.Set("X-Turnstile-Token", "fixture-token")
			router.ServeHTTP(rec, req)
			assertTurnstileFailure(t, rec, test.wantMessage)
			if calls != 1 {
				t.Fatalf("got %d Siteverify calls, want 1", calls)
			}
		})
	}
}

type turnstileFixtureReader func([]byte) (int, error)

func (f turnstileFixtureReader) Read(p []byte) (int, error) { return f(p) }

func TestTurnstileRequestCancellation(t *testing.T) {
	for _, test := range []struct {
		name    string
		timeout time.Duration
		wantErr error
	}{
		{name: "client canceled", timeout: time.Second, wantErr: context.Canceled},
		{name: "Siteverify timeout", timeout: 50 * time.Millisecond, wantErr: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var readBody bool
			transport := turnstileFixtureTransport(func(r *http.Request) (*http.Response, error) {
				body := turnstileFixtureReader(func([]byte) (int, error) {
					readBody = true
					if test.wantErr == context.Canceled {
						cancel()
					}
					select {
					case <-r.Context().Done():
						if err := r.Context().Err(); err != test.wantErr {
							t.Errorf("Siteverify context error = %v, want %v", err, test.wantErr)
						}
						return 0, r.Context().Err()
					case <-time.After(2 * time.Second):
						t.Fatal("Siteverify response body did not observe cancellation")
						return 0, io.ErrUnexpectedEOF
					}
				})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
			})
			router := turnstileFixtureRouter(turnstileCheck(turnstileFixtureOptions, transport, test.timeout))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/protected", nil).WithContext(ctx)
			req.Header.Set("X-Turnstile-Token", "fixture-token")
			router.ServeHTTP(rec, req)
			if !readBody {
				t.Fatal("expected cancellation while reading the response")
			}
			assertTurnstileFailure(t, rec, "人机验证服务暂不可用，请稍后重试。")
		})
	}
}

func TestTurnstileAccessLogRedaction(t *testing.T) {
	var output bytes.Buffer
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })
	router := gin.New()
	SetUpLogger(router)
	router.GET("/protected", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, test := range []struct{ query, wantPath string }{
		{query: "email=fixture%40example.test&turnstile=legacy-fixture&%54urnstile=encoded-fixture&x-turnstile-token=header-fixture&tag=a+b", wantPath: "/protected?email=fixture%40example.test&tag=a+b"},
		{query: "turnstile=only-fixture", wantPath: "/protected"},
		{query: "tag=a+b&tag=%7E", wantPath: "/protected?tag=a+b&tag=%7E"},
	} {
		output.Reset()
		req := httptest.NewRequest(http.MethodGet, "/protected?"+test.query, nil)
		router.ServeHTTP(httptest.NewRecorder(), req)
		if !strings.HasSuffix(output.String(), "GET "+test.wantPath+"\n") || req.URL.RawQuery != test.query {
			t.Fatalf("unexpected log or request modification: log %q, query %q", output.String(), req.URL.RawQuery)
		}
	}
}
