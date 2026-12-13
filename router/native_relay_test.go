package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/money"
	"jiewai-api/model"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
)

const (
	nativeClaudeAlias   = "claude-router-alias"
	nativeClaudeModel   = "claude-router-upstream"
	nativeClaudePath    = "/v1/messages"
	nativeGeminiAlias   = "gemini-router-alias"
	nativeGeminiModel   = "gemini-router-upstream"
	nativeGeminiPath    = "/v1beta/models/" + nativeGeminiAlias + ":generateContent"
	nativeGeminiSSE     = "/v1beta/models/" + nativeGeminiAlias + ":streamGenerateContent?alt=sse"
	claudeKeyHeader     = "X-Api-Key"
	geminiKeyHeader     = "X-Goog-Api-Key"
	nativeRequestFee    = 0.00006
	nativeRequestCharge = 12_000 // At group ratio 2, the charged amount is 0.00012.

	nativeClaudeInput = `{"model":"` + nativeClaudeAlias + `","max_tokens":40,"messages":[{"role":"user","content":"hello"}]`
	nativeGeminiInput = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]`

	claudeMessageFields = `"id":"msg_fixture","type":"message","role":"assistant","model":"` + nativeClaudeModel + `"`
	claudeInputUsage    = `"input_tokens":100,"cache_read_input_tokens":30,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":15}`
	claudeJSON          = `{` + claudeMessageFields + `,"content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{` + claudeInputUsage + `,"output_tokens":10,"speed":"fast"}}`
	claudePartial       = "event: message_start\ndata: " + `{"type":"message_start","message":{` + claudeMessageFields + `,"content":[],"stop_reason":null,"usage":{` + claudeInputUsage + `,"output_tokens":1,"speed":"fast"}}}` + "\n\n" +
		`event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}

`
	claudeSSE = claudePartial + `event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10,"speed":"standard"}}

event: message_stop
data: {"type":"message_stop"}

`
	geminiCandidate = `"index":0,"content":{"role":"model","parts":[{"text":"answer"}]}`
	geminiUsage     = `"toolUsePromptTokenCount":10,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":90`
	geminiComplete  = `{"candidates":[{` + geminiCandidate + `,"finishReason":"STOP"}]`
	geminiJSON      = geminiComplete + `,"usageMetadata":{"promptTokenCount":70,"cachedContentTokenCount":30,` + geminiUsage + `}}`
	geminiPartial   = "data: " + `{"candidates":[{` + geminiCandidate + `}],"usageMetadata":{"promptTokenCount":70,"cachedContentTokenCount":30}}` + "\n\n"
	geminiSSE       = geminiPartial + "data: " + `{"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{` + geminiUsage + `}}` + "\n\n"
)

func TestNativeRelayGeneration(t *testing.T) {
	f := newNativeRelayFixture(t)
	input, output := 2.0, 8.0
	read, shortWrite, longWrite, fastOutput, free := 0.5, 3.0, 6.0, 10.0, 0.0
	f.setPrice(t, f.claude, model.TokenPrices{
		InputPrice: &input, OutputPrice: &output,
		Cache: &model.CachePrices{ReadPrice: &read, WritePrice: &shortWrite, LongWritePrice: &longWrite},
		Fast:  &model.FastPrices{OutputPrice: &fastOutput, Cache: &model.CachePrices{LongWritePrice: &free}},
	})
	f.setPrice(t, f.gemini, model.TokenPrices{
		InputPrice: &input, OutputPrice: &output, Cache: &model.CachePrices{ReadPrice: &read},
	})

	// At group ratio 2, each unit of per-million price costs 200 atoms per
	// token. Claude bills 100 ordinary input, 30 reads, 5 short and
	// 15 long writes, plus 10 output tokens. Gemini bills (70 - 30 + 10) ordinary
	// input, 30 reads, and (8 + 2) output tokens.
	for _, tc := range []nativeRelayCase{
		{
			name: "Claude JSON bills Fast cache rates", target: f.claude, path: nativeClaudePath,
			request: nativeClaudeInput + `,"speed":"fast"}`, reply: claudeJSON,
			amount: 66_000, prompt: 100, ordinaryInput: 100, completion: 10, billedTier: "fast", note: "计费档位 Fast",
		},
		{
			name: "Claude SSE final speed downgrades billing", target: f.claude, path: nativeClaudePath,
			request: nativeClaudeInput + `,"stream":true,"speed":"fast"}`, reply: claudeSSE, stream: true,
			amount: 80_000, prompt: 100, ordinaryInput: 100, completion: 10, billedTier: "standard",
			note: "出站档位 Fast，回包档位 标准，计费档位 标准",
		},
		{
			name: "Gemini JSON accounts for cache, tools and thoughts", target: f.gemini, path: nativeGeminiPath,
			request: nativeGeminiInput + `,"generationConfig":{"maxOutputTokens":40}}`, reply: geminiJSON,
			amount: 39_000, prompt: 80, ordinaryInput: 50, completion: 10, billedTier: "standard",
		},
		{
			name: "Gemini SSE retains early cache usage", target: f.gemini, path: nativeGeminiSSE,
			request: nativeGeminiInput + `,"generation_config":{"maxOutputTokens":40}}`, reply: geminiSSE, stream: true,
			amount: 39_000, prompt: 80, ordinaryInput: 50, completion: 10, billedTier: "standard",
		},
	} {
		t.Run(tc.name, func(t *testing.T) { f.checkGeneration(t, tc) })
	}
}

func TestNativeRelayFlatChargeAndRefund(t *testing.T) {
	f := newNativeRelayFixture(t)
	fee := nativeRequestFee
	for _, target := range []nativeRelayTarget{f.claude, f.gemini} {
		f.setPrice(t, target, model.TokenPrices{RequestPrice: &fee})
	}
	const claudeRequest = nativeClaudeInput + `,"stream":true}`
	const geminiRequest = nativeGeminiInput + `}`
	for _, tc := range []nativeRelayCase{
		{name: "Claude completed stream", target: f.claude, path: nativeClaudePath, request: claudeRequest,
			reply: claudeSSE, stream: true, legacyAuth: true, hold: nativeRequestCharge, amount: nativeRequestCharge, note: "计费次数 1"},
		{name: "Claude interrupted stream", target: f.claude, path: nativeClaudePath, request: claudeRequest,
			reply: claudePartial, stream: true, interrupted: true, hold: nativeRequestCharge},
		{name: "Gemini completed stream without usage", target: f.gemini, path: nativeGeminiSSE, request: geminiRequest,
			reply: "data: " + geminiComplete + "}\n\n", stream: true, legacyAuth: true, hold: nativeRequestCharge, amount: nativeRequestCharge, note: "计费次数 1"},
		{name: "Gemini interrupted stream", target: f.gemini, path: nativeGeminiSSE, request: geminiRequest,
			reply: geminiPartial, stream: true, interrupted: true, hold: nativeRequestCharge},
	} {
		t.Run(tc.name, func(t *testing.T) { f.checkGeneration(t, tc) })
	}
}

func TestNativeRelayRetryRecordsOneCall(t *testing.T) {
	f := newNativeRelayFixture(t)
	fallback := f.enableClaudeRetry(t)
	tc := nativeRelayCase{
		name: "Claude retry", target: fallback, path: nativeClaudePath,
		request: nativeClaudeInput + `}`, reply: claudeJSON, hold: nativeRequestCharge, amount: nativeRequestCharge,
	}
	before := f.ledger(t, fallback.channel.Id)
	firstAttempt := true
	w := f.post(t, tc.path, tc.request, claudeKeyHeader, f.key(), 2, func(req *http.Request) (*http.Response, error) {
		if got, want := f.ledger(t, fallback.channel.Id), before.reserve(tc.hold); got != want {
			t.Errorf("ledger during attempt = %+v, want %+v", got, want)
		}
		if firstAttempt {
			firstAttempt = false
			primary := tc
			primary.target = f.claude
			assertNativeRelayUpstream(t, req, primary)
			return f.failPrimaryClaude(t)
		}
		assertNativeRelayUpstream(t, req, tc)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
	})
	f.waitForSettlement(t, fallback.channel.Id, before, tc.amount, w)
	if w.Code != http.StatusOK || w.Body.String() != tc.reply {
		t.Fatalf("retry returned HTTP %d: %s", w.Code, w.Body)
	}
	entry := f.callLog(t, w, tc)
	if entry.Type != model.LogTypeConsume || entry.Outcome != "succeeded" || entry.ErrorCode != "" || entry.Amount != tc.amount {
		t.Errorf("unexpected retry call result: %+v", entry)
	}
	if len(entry.Attempts) != 2 {
		t.Fatalf("logged %d attempts, want two: %+v", len(entry.Attempts), entry.Attempts)
	}
	first, second := entry.Attempts[0], entry.Attempts[1]
	if first.ChannelId != f.claude.channel.Id || first.Outcome != "failed" || first.HTTPStatus != http.StatusBadGateway ||
		first.ErrorCode != "upstream_request_failed" || first.RefundedAmount != tc.hold || first.ReservedAmount != tc.hold || first.RefundFailed {
		t.Errorf("unexpected failed retry attempt: %+v", first)
	}
	if second.ChannelId != fallback.channel.Id || second.Outcome != "succeeded" || second.HTTPStatus != http.StatusOK ||
		second.RefundedAmount != 0 || second.ReservedAmount != tc.hold || second.RefundFailed {
		t.Errorf("unexpected successful retry attempt: %+v", second)
	}
	assertNativeRelayBilling(t, entry, tc, 2*tc.hold)
	if logs := f.consumeLogs(t); len(logs) != 1 {
		t.Errorf("got %d consume rows after retry, want one", len(logs))
	}
}

func TestNativeRelayDoesNotRetryAfterFailedRefund(t *testing.T) {
	for _, logEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("logging=%t", logEnabled), func(t *testing.T) {
			f := newNativeRelayFixture(t)
			fallback := f.enableClaudeRetry(t)
			config.LogConsumeEnabled = logEnabled
			f.rejectRefunds(t)
			tc := nativeRelayCase{target: f.claude, path: nativeClaudePath, request: nativeClaudeInput + `}`}
			before := f.ledger(t, fallback.channel.Id)
			w := f.post(t, tc.path, tc.request, claudeKeyHeader, f.key(), 1, func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "claude.native.relay.test" {
					assertNativeRelayUpstream(t, req, tc)
					return f.failPrimaryClaude(t)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(claudeJSON))}, nil
			})
			waitForRelayTestSettlements(t)
			if got, want := f.ledger(t, fallback.channel.Id), before.reserve(nativeRequestCharge); got != want {
				t.Errorf("ledger after refund failure = %+v, want only the initial hold %+v", got, want)
			}
			if w.Code != http.StatusBadGateway {
				t.Fatalf("expected original upstream HTTP 502, got %d: %s", w.Code, w.Body)
			}
			if logEnabled {
				entry := f.callLog(t, w, tc)
				if entry.Type != model.LogTypeCallResult || len(entry.Attempts) != 1 || !entry.Attempts[0].RefundFailed ||
					entry.Billing == nil || entry.Billing.Status != "failed" || entry.Billing.ReservedAmount != nativeRequestCharge || entry.Billing.RefundedAmount != 0 {
					t.Errorf("call log did not retain the failed refund: %+v", entry)
				}
			}
			var charge model.RelayCharge
			if err := f.db.Take(&charge).Error; err != nil || charge.Status != "refund_pending" || !charge.Dispatched {
				t.Fatalf("refund intent was not saved: %+v (error: %v)", charge, err)
			}
			if err := f.db.Exec("DROP TRIGGER reject_refund").Error; err != nil {
				t.Fatal(err)
			}
			recoverNativeRelayCharges(t)
			if got := f.ledger(t, fallback.channel.Id); got != before {
				t.Errorf("recovery did not refund exactly once: got %+v, want %+v", got, before)
			}
			if logs := f.consumeLogs(t); len(logs) != 0 {
				t.Errorf("refund recovery recorded consumption: %+v", logs)
			}
		})
	}
}

func TestNativeRelaySettlementFailureRecoversSavedAmount(t *testing.T) {
	f := newNativeRelayFixture(t)
	fallback := f.enableClaudeRetry(t)
	fee, fastFee := nativeRequestFee, 2*nativeRequestFee
	f.setPrice(t, fallback, model.TokenPrices{RequestPrice: &fee, Fast: &model.FastPrices{RequestPrice: &fastFee}})
	// Hold the Fast rate but bill the standard rate explicitly observed upstream.
	const held = 2 * nativeRequestCharge
	tc := nativeRelayCase{target: fallback, path: nativeClaudePath, request: nativeClaudeInput + `,"speed":"fast"}`,
		reply: strings.Replace(claudeJSON, `"speed":"fast"`, `"speed":"standard"`, 1)}
	before := f.ledger(t, fallback.channel.Id)
	w := f.post(t, tc.path, tc.request, claudeKeyHeader, f.key(), 2, func(req *http.Request) (*http.Response, error) {
		if got, want := f.ledger(t, fallback.channel.Id), before.reserve(held); got != want {
			t.Errorf("ledger during dispatch = %+v, want %+v", got, want)
		}
		if req.URL.Host == "claude.native.relay.test" {
			return f.failPrimaryClaude(t)
		}
		// The first attempt has already been refunded; fail the final funds transaction.
		if err := f.db.Exec(`CREATE TRIGGER reject_spend BEFORE UPDATE OF spent_amount ON channels
			BEGIN SELECT RAISE(ABORT, 'fixture settlement error'); END`).Error; err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
	})
	waitForRelayTestSettlements(t)
	if got, want := f.ledger(t, fallback.channel.Id), before.reserve(held); got != want {
		t.Errorf("settlement failure must leave only the final hold: got %+v, want %+v", got, want)
	}
	if w.Code != http.StatusOK || w.Body.String() != tc.reply {
		t.Fatalf("settlement failure changed the upstream response: HTTP %d %s", w.Code, w.Body)
	}
	entry := f.callLog(t, w, tc)
	if entry.Type != model.LogTypeCallResult || entry.ErrorCode != "settlement_failed" || entry.Amount != 0 || len(entry.Attempts) != 2 ||
		entry.Billing == nil || entry.Billing.Status != "pending" || entry.Billing.ReservedAmount != 2*held || entry.Billing.RefundedAmount != held {
		t.Fatalf("unexpected pending settlement billing summary: %+v", entry)
	}
	first, last := entry.Attempts[0], entry.Attempts[1]
	if first.RefundFailed || first.RefundedAmount != held || last.ReservedAmount != held || last.RefundFailed || last.RefundedAmount != 0 {
		t.Errorf("wrong first or final attempt refund: %+v, %+v", first, last)
	}
	var charge model.RelayCharge
	if err := f.db.Take(&charge, "channel_id = ?", fallback.channel.Id).Error; err != nil || charge.Status != "settlement_pending" ||
		!charge.Dispatched || charge.HeldAmount != held || charge.ActualAmount != nativeRequestCharge {
		t.Fatalf("actual settlement intent was not saved: %+v (error: %v)", charge, err)
	}
	if logs := f.consumeLogs(t); len(logs) != 0 {
		t.Fatalf("uncommitted settlement recorded consumption: %+v", logs)
	}

	if err := f.db.Exec("DROP TRIGGER reject_spend").Error; err != nil {
		t.Fatal(err)
	}
	changedFee := 4 * fee
	f.setPrice(t, fallback, model.TokenPrices{RequestPrice: &changedFee})
	recoverNativeRelayCharges(t)
	f.waitForSettlement(t, fallback.channel.Id, before, nativeRequestCharge, w)
	if logs := f.consumeLogs(t); len(logs) != 1 || logs[0].Amount != nativeRequestCharge || logs[0].Billing == nil || logs[0].Billing.BilledTier != "standard" {
		t.Errorf("recovery did not record exactly one consume row at the saved rate: %+v", logs)
	}
}

func TestNativeRelayDoesNotRetryOnLocalChargeFailure(t *testing.T) {
	for _, tc := range []struct {
		name, trigger     string
		status, wantHolds int
	}{
		{"reserve", "BEFORE INSERT ON relay_charges WHEN NEW.held_amount = %d", http.StatusInternalServerError, 0},
		{"mark dispatch", "BEFORE UPDATE OF dispatched ON relay_charges WHEN NEW.channel_id = %d AND NEW.dispatched", http.StatusServiceUnavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNativeRelayFixture(t)
			fallback := f.enableClaudeRetry(t)
			// Leave a priced fallback that would reach upstream if the local error
			// went through the existing retry selection.
			config.RetryTimes = 2
			fallback.mapped = "claude-fallback-billing"
			mapping := fmt.Sprintf(`{%q:%q}`, fallback.alias, fallback.mapped)
			if err := f.db.Model(&fallback.channel).Update("model_mapping", mapping).Error; err != nil {
				t.Fatal(err)
			}
			fallbackFee := 3 * nativeRequestFee
			f.setPrice(t, fallback, model.TokenPrices{RequestPrice: &fallbackFee})
			match := nativeRequestCharge
			if tc.wantHolds != 0 {
				match = f.claude.channel.Id
			}
			if err := f.db.Exec("CREATE TRIGGER reject_charge " + fmt.Sprintf(tc.trigger, match) +
				" BEGIN SELECT RAISE(ABORT, 'fixture local billing failure'); END").Error; err != nil {
				t.Fatal(err)
			}
			before := f.ledger(t, f.claude.channel.Id)
			w := f.post(t, nativeClaudePath, nativeClaudeInput+`}`, claudeKeyHeader, f.key(), 0, nil)
			if w.Code != tc.status {
				t.Fatalf("local billing failure returned HTTP %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if got := f.ledger(t, f.claude.channel.Id); got != before {
				t.Errorf("local billing failure changed the ledger: got %+v, want %+v", got, before)
			}
			var charges []model.RelayCharge
			if err := f.db.Find(&charges).Error; err != nil || len(charges) != tc.wantHolds {
				t.Fatalf("local billing failure left %d charge records, want %d (error: %v)", len(charges), tc.wantHolds, err)
			}
			if tc.wantHolds == 1 && (charges[0].Dispatched || charges[0].Status != "refunded") {
				t.Errorf("blocked dispatch was not refunded as unsent: %+v", charges[0])
			}
		})
	}
}

func TestNativeRelayLateSuccessDoesNotOverrideExpiredHold(t *testing.T) {
	f := newNativeRelayFixture(t)
	fee := nativeRequestFee
	f.setPrice(t, f.claude, model.TokenPrices{RequestPrice: &fee})
	tc := nativeRelayCase{target: f.claude, path: nativeClaudePath, request: nativeClaudeInput + `}`, reply: claudeJSON}
	before := f.ledger(t, f.claude.channel.Id)
	w := f.post(t, tc.path, tc.request, claudeKeyHeader, f.key(), 1, func(*http.Request) (*http.Response, error) {
		result := f.db.Model(&model.RelayCharge{}).Where("dispatched = ?", true).UpdateColumn("lease_until", 0)
		if result.Error != nil || result.RowsAffected != 1 {
			t.Fatalf("expire dispatched hold: affected %d rows, error %v", result.RowsAffected, result.Error)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
	})
	waitForRelayTestSettlements(t)
	if w.Code != http.StatusOK || w.Body.String() != tc.reply {
		t.Fatalf("late upstream result was changed: HTTP %d %s", w.Code, w.Body)
	}
	held := before.reserve(nativeRequestCharge)
	if got := f.ledger(t, f.claude.channel.Id); got != held {
		t.Fatalf("late result captured or released the hold: got %+v, want %+v", got, held)
	}
	if entry := f.callLog(t, w, tc); entry.Type != model.LogTypeCallResult || entry.Billing == nil || entry.Billing.Status != "pending" {
		t.Errorf("missing diagnostic for unconfirmed late result: %+v", entry)
	}
	recoverNativeRelayCharges(t)
	held.userSpent += nativeRequestCharge
	held.tokenSpent += nativeRequestCharge
	held.channelSpent += nativeRequestCharge
	if got := f.ledger(t, f.claude.channel.Id); got != held {
		t.Errorf("recovered late result changed balance or success count: got %+v, want %+v", got, held)
	}
	if logs := f.consumeLogs(t); len(logs) != 1 || logs[0].Amount != nativeRequestCharge || logs[0].Billing == nil || logs[0].Billing.Status != "settled_unknown" ||
		logs[0].PromptTokens != 0 || logs[0].CompletionTokens != 0 {
		t.Errorf("late result was not recovered exactly once as unknown: %+v", logs)
	}
}

func recoverNativeRelayCharges(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		if err := model.RecoverRelayCharges(ctx); err != nil {
			t.Fatalf("recover relay charges: %v", err)
		}
	}
}

func (f *nativeRelayFixture) enableClaudeRetry(t *testing.T) nativeRelayTarget {
	t.Helper()
	config.RetryTimes = 1
	fallback := f.claude
	base, priority := "https://fallback.native.relay.test", int64(-1)
	fallback.channel.Id = 0
	fallback.channel.Name, fallback.channel.Key = "fallback", "fallback-channel-key"
	fallback.channel.BaseURL, fallback.channel.Priority = &base, &priority
	if err := fallback.channel.Insert(); err != nil {
		t.Fatal(err)
	}
	fee := nativeRequestFee
	f.setPrice(t, fallback, model.TokenPrices{RequestPrice: &fee})
	return fallback
}

func (f *nativeRelayFixture) failPrimaryClaude(t *testing.T) (*http.Response, error) {
	t.Helper()
	// Withdraw the primary fixture channel to make the retry selection deterministic.
	if err := f.db.Model(&model.Ability{}).Where("channel_id = ?", f.claude.channel.Id).UpdateColumn("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	return nil, errors.New("fixture upstream unavailable")
}

func (f *nativeRelayFixture) rejectRefunds(t *testing.T) {
	t.Helper()
	if err := f.db.Exec(`CREATE TRIGGER reject_refund BEFORE UPDATE OF balance ON users WHEN NEW.balance > OLD.balance
		BEGIN SELECT RAISE(ABORT, 'fixture refund error'); END`).Error; err != nil {
		t.Fatal(err)
	}
}

func TestNativeRelayRejectsInvalidRequests(t *testing.T) {
	f := newNativeRelayFixture(t)
	free := 0.0
	for _, target := range []nativeRelayTarget{f.claude, f.gemini} {
		f.setPrice(t, target, model.TokenPrices{InputPrice: &free, OutputPrice: &free})
	}
	const claudeRequest = nativeClaudeInput + `}`
	const geminiRequest = nativeGeminiInput + `}`
	before := f.ledger(t, f.claude.channel.Id)
	for _, tc := range []struct {
		name, path, body, header, errorKind string
		status                              int
	}{
		{"Claude wrong key", nativeClaudePath, claudeRequest, claudeKeyHeader, "authentication_error", http.StatusUnauthorized},
		{"Claude model outside token allowlist", nativeClaudePath, strings.Replace(claudeRequest, nativeClaudeAlias, nativeClaudeModel, 1), claudeKeyHeader, "permission_error", http.StatusForbidden},
		{"Claude shared file", nativeClaudePath, `{"model":"` + nativeClaudeAlias + `","max_tokens":40,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"file_fixture"}}]}]}`, claudeKeyHeader, "invalid_request_error", http.StatusBadRequest},
		{"Gemini wrong key", nativeGeminiPath, geminiRequest, geminiKeyHeader, "UNAUTHENTICATED", http.StatusUnauthorized},
		{"Gemini model outside token allowlist", strings.Replace(nativeGeminiPath, nativeGeminiAlias, nativeGeminiModel, 1), geminiRequest, geminiKeyHeader, "PERMISSION_DENIED", http.StatusForbidden},
		{"Gemini malformed action", nativeGeminiPath + ":extra", geminiRequest, geminiKeyHeader, "INVALID_ARGUMENT", http.StatusBadRequest},
		{"Gemini shared cache", nativeGeminiPath, nativeGeminiInput + `,"cachedContent":"cachedContents/fixture"}`, geminiKeyHeader, "INVALID_ARGUMENT", http.StatusBadRequest},
		{"Gemini shared file", nativeGeminiPath, `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://files.native.relay.test/v1beta/files/fixture"}}]}]}`, geminiKeyHeader, "INVALID_ARGUMENT", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := f.key()
			if tc.status == http.StatusUnauthorized {
				key = "sk-invalidfixture"
			}
			w := f.post(t, tc.path, tc.body, tc.header, key, 0, nil)
			if w.Code != tc.status || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("expected JSON HTTP %d, got HTTP %d with headers %v: %s", tc.status, w.Code, w.Header(), w.Body)
			}
			assertNativeRelayError(t, w.Body.String(), tc.header, tc.status, tc.errorKind)
		})
	}
	if got := f.ledger(t, f.claude.channel.Id); got != before {
		t.Errorf("rejected requests changed the ledger from %+v to %+v", before, got)
	}
	if logs := f.consumeLogs(t); len(logs) != 0 {
		t.Errorf("rejected requests recorded consumption: %+v", logs)
	}
}

func TestNativeRelayRequiresExplicitPrice(t *testing.T) {
	f := newNativeRelayFixture(t)
	for _, tc := range []struct {
		name, path, body, errorKind string
		target                      nativeRelayTarget
	}{
		{"Claude", nativeClaudePath, nativeClaudeInput + `}`, "overloaded_error", f.claude},
		{"Gemini", nativeGeminiPath, nativeGeminiInput + `}`, "UNAVAILABLE", f.gemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channelID := tc.target.channel.Id
			before := f.ledger(t, channelID)
			w := f.post(t, tc.path, tc.body, tc.target.keyHeader, f.key(), 0, nil)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("unpriced native request returned HTTP %d: %s", w.Code, w.Body)
			}
			assertNativeRelayError(t, w.Body.String(), tc.target.keyHeader, w.Code, tc.errorKind)
			if got := f.ledger(t, channelID); got != before {
				t.Errorf("unpriced request changed the ledger from %+v to %+v", before, got)
			}
			entry := f.callLog(t, w, nativeRelayCase{name: tc.name, target: tc.target})
			if entry.Type != model.LogTypeCallResult || entry.ErrorCode != "model_price_not_configured" ||
				entry.Amount != 0 || len(entry.Attempts) != 1 || entry.Attempts[0].ReservedAmount != 0 || entry.Attempts[0].RefundedAmount != 0 {
				t.Errorf("unexpected unpriced call result: %+v", entry)
			}
		})
	}
}

type nativeRelayTarget struct {
	channel                  model.Channel
	alias, mapped, keyHeader string
}

type nativeRelayCase struct {
	name, path, request, reply, note  string
	target                            nativeRelayTarget
	stream, legacyAuth, interrupted   bool
	hold, amount                      money.Amount
	prompt, completion, ordinaryInput int
	billedTier                        string
}

func (f *nativeRelayFixture) checkGeneration(t *testing.T, tc nativeRelayCase) {
	t.Helper()
	channelID := tc.target.channel.Id
	before := f.ledger(t, channelID)
	previousLogs := len(f.consumeLogs(t))
	keyHeader, key := tc.target.keyHeader, f.key()
	if tc.legacyAuth {
		keyHeader, key = "Authorization", "Bearer "+key
	}
	contentType := "application/json"
	if tc.stream {
		contentType = "text/event-stream"
	}
	var reserved money.Amount
	w := f.post(t, tc.path, tc.request, keyHeader, key, 1, func(req *http.Request) (*http.Response, error) {
		assertNativeRelayUpstream(t, req, tc)
		held := f.ledger(t, channelID)
		reserved = before.userBalance - held.userBalance
		if held != before.reserve(reserved) || reserved <= 0 || (tc.hold > 0 && reserved != tc.hold) {
			t.Errorf("ledger during reservation = %+v, started at %+v, fixed hold = %s", held, before, tc.hold)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}},
			Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
	})

	wantConsumeRows := previousLogs
	if tc.interrupted {
		if got := f.ledger(t, channelID); got != before {
			t.Errorf("interrupted stream did not restore the ledger: got %+v, want %+v", got, before)
		}
	} else {
		f.waitForSettlement(t, channelID, before, tc.amount, w)
		wantConsumeRows++
	}
	if logs := f.consumeLogs(t); len(logs) != wantConsumeRows {
		t.Errorf("got %d consume rows, want %d", len(logs), wantConsumeRows)
	}
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), contentType) {
		t.Fatalf("expected %s HTTP 200, got HTTP %d with headers %v: %s", contentType, w.Code, w.Header(), w.Body)
	}
	entry := f.callLog(t, w, tc)
	attemptStatus, outcome, code, rowType := http.StatusOK, "succeeded", "", model.LogTypeConsume
	if tc.interrupted {
		attemptStatus, outcome, code, rowType = http.StatusBadGateway, "failed", "stream_interrupted", model.LogTypeCallResult
	}
	if entry.Type != rowType || entry.Outcome != outcome || entry.ErrorCode != code ||
		entry.Amount != tc.amount || !strings.Contains(entry.Content, tc.note) {
		t.Errorf("unexpected call result for %q: %+v", tc.name, entry)
	}
	if len(entry.Attempts) != 1 {
		t.Errorf("logged attempts = %+v, want exactly one", entry.Attempts)
	} else {
		attempt := entry.Attempts[0]
		var refunded money.Amount
		if tc.interrupted {
			refunded = tc.hold
		}
		if attempt.ChannelId != channelID || attempt.ModelName != tc.target.mapped || attempt.Outcome != outcome ||
			attempt.HTTPStatus != attemptStatus || attempt.ErrorCode != code || attempt.ReservedAmount != reserved ||
			attempt.RefundedAmount != refunded || attempt.RefundFailed {
			t.Errorf("unexpected attempt for %q: %+v", tc.name, attempt)
		}
	}
	assertNativeRelayBilling(t, entry, tc, reserved)
	response := w.Body.String()
	if !tc.interrupted {
		// Exact bytes also rule out synthetic choices, usage frames and [DONE].
		if response != tc.reply {
			t.Errorf("native reply = %q, want %q", response, tc.reply)
		}
		return
	}
	prefix, kind := tc.reply+"data: ", "UNAVAILABLE"
	if tc.target.keyHeader == claudeKeyHeader {
		prefix, kind = tc.reply+"event: error\ndata: ", "api_error"
	}
	payload, ok := strings.CutPrefix(response, prefix)
	if !ok || !strings.HasSuffix(payload, "\n\n") {
		t.Fatalf("expected the partial native reply and a single error frame, got %q", response)
	}
	assertNativeRelayError(t, payload, tc.target.keyHeader, http.StatusBadGateway, kind)
}

func (f *nativeRelayFixture) callLog(t *testing.T, w *httptest.ResponseRecorder, tc nativeRelayCase) *model.Log {
	t.Helper()
	requestID := w.Header().Get(helper.RequestIdKey)
	if requestID == "" {
		t.Fatal("relay response did not include a request ID")
	}
	rows, err := model.ListLogs(model.LogFilter{Category: "call", RequestId: requestID}, nil, 0, 2)
	if err != nil || len(rows) != 1 {
		t.Fatalf("got %d call rows for request %q, want exactly one (error: %v)", len(rows), requestID, err)
	}
	entry := rows[0]
	protocol, endpoint := "anthropic_messages", nativeClaudePath
	if tc.target.keyHeader == geminiKeyHeader {
		protocol = "gemini"
		endpoint = "/v1beta/models/{model}:generateContent"
		if tc.stream {
			endpoint = "/v1beta/models/{model}:streamGenerateContent"
		}
	}
	if entry.HTTPStatus != w.Code || entry.UserId != f.user.Id || entry.TokenName != f.token.Name ||
		entry.ChannelId != tc.target.channel.Id || entry.ModelName != tc.target.mapped || entry.RequestedModel != tc.target.alias ||
		entry.IsStream != tc.stream || entry.Protocol != protocol || entry.Endpoint != endpoint {
		t.Errorf("unexpected call metadata for %q: %+v", tc.name, entry)
	}
	return entry
}

func assertNativeRelayBilling(t *testing.T, entry *model.Log, tc nativeRelayCase, reserved money.Amount) {
	t.Helper()
	bill := entry.Billing
	if bill == nil {
		t.Fatal("call log omitted the billing snapshot")
	}
	var additional, refunded money.Amount
	if delta := tc.amount - reserved; delta > 0 {
		additional = delta
	} else {
		refunded = -delta
	}
	status := "settled"
	if tc.interrupted {
		status = "refunded"
	}
	if bill.Status != status || bill.ReservedAmount != reserved || bill.RefundedAmount != refunded ||
		bill.SettledAmount != tc.amount || bill.AdditionalAmount != additional {
		t.Errorf("billing = %+v, want %s with %s reserved, %s refunded, %s additional, and %s settled",
			bill, status, reserved, refunded, additional, tc.amount)
	}
	if tc.interrupted {
		return
	}
	if tc.hold > 0 {
		if bill.Mode != "request" || bill.Prices == nil || bill.Prices.RequestPrice == nil || *bill.Prices.RequestPrice != nativeRequestFee {
			t.Errorf("call log omitted the flat request price: %+v", bill)
		}
		return
	}
	if entry.PromptTokens != tc.prompt || entry.CompletionTokens != tc.completion {
		t.Errorf("logged input/output = %d/%d, want %d/%d", entry.PromptTokens, entry.CompletionTokens, tc.prompt, tc.completion)
	}
	if bill.Mode != "tokens" || bill.UsageSource != "upstream" || bill.InputTokens != tc.ordinaryInput ||
		bill.OutputTokens != tc.completion || bill.CacheReadTokens == nil || *bill.CacheReadTokens != 30 || bill.BilledTier != tc.billedTier {
		encoded, _ := json.Marshal(bill)
		t.Errorf("unexpected token billing for %q: %s", tc.name, encoded)
	}
	if tc.target.keyHeader == claudeKeyHeader && (bill.CacheWriteTokens == nil || *bill.CacheWriteTokens != 5 ||
		bill.CacheLongWriteTokens == nil || *bill.CacheLongWriteTokens != 15 || bill.CacheLongWriteTTL != "1h" ||
		bill.OutboundTier != "fast" || bill.UpstreamTier != tc.billedTier) {
		encoded, _ := json.Marshal(bill)
		t.Errorf("unexpected Claude cache or tier snapshot for %q: %s", tc.name, encoded)
	}
}

func assertNativeRelayUpstream(t *testing.T, req *http.Request, tc nativeRelayCase) {
	t.Helper()
	wantPath, wantBody := tc.path, tc.request
	if tc.target.keyHeader == claudeKeyHeader {
		wantBody = strings.Replace(wantBody, tc.target.alias, tc.target.mapped, 1)
	} else {
		wantPath = strings.Replace(wantPath, tc.target.alias, tc.target.mapped, 1)
	}
	if wantURL := tc.target.channel.GetBaseURL() + wantPath; req.Method != http.MethodPost || req.URL.String() != wantURL {
		t.Errorf("upstream request = %s %s, want POST %s", req.Method, req.URL, wantURL)
	}
	for _, header := range []string{claudeKeyHeader, geminiKeyHeader, "Authorization"} {
		var want []string
		if header == tc.target.keyHeader {
			want = []string{tc.target.channel.Key}
		}
		if got := req.Header.Values(header); !reflect.DeepEqual(got, want) {
			t.Errorf("upstream %s = %v, want %v", header, got, want)
		}
	}
	var got, want any
	if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
		t.Fatalf("decode upstream request: %v", err)
	}
	if err := json.Unmarshal([]byte(wantBody), &want); err != nil {
		t.Fatalf("decode expected request: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("upstream request body = %+v, want %+v", got, want)
	}
}

func assertNativeRelayError(t *testing.T, body, keyHeader string, status int, kind string) {
	t.Helper()
	var reply struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Code    int    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil || reply.Error.Message == "" {
		t.Fatalf("invalid native error payload %q (%v)", body, err)
	}
	if keyHeader == claudeKeyHeader {
		if reply.Type != "error" || reply.Error.Type != kind {
			t.Errorf("expected Claude %s error, got %s", kind, body)
		}
	} else if reply.Error.Code != status || reply.Error.Status != kind {
		t.Errorf("expected Gemini %d %s error, got %s", status, kind, body)
	}
}

type nativeRelayTransport func(*http.Request) (*http.Response, error)

func (fn nativeRelayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type nativeRelayFixture struct {
	engine         *gin.Engine
	db             *gorm.DB
	user           model.User
	token          model.Token
	claude, gemini nativeRelayTarget
}

func (f *nativeRelayFixture) key() string { return "sk-" + f.token.Key }

func (f *nativeRelayFixture) post(t *testing.T, path, body, keyHeader, key string, wantCalls int, upstream nativeRelayTransport) *httptest.ResponseRecorder {
	t.Helper()
	calls := 0
	client.HTTPClient = &http.Client{Transport: nativeRelayTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Body != nil {
			defer req.Body.Close()
		}
		if upstream == nil {
			t.Errorf("rejected request reached upstream: %s %s", req.Method, req.URL)
			return nil, errors.New("unexpected upstream request")
		}
		return upstream(req)
	})}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(keyHeader, key)
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	if calls != wantCalls {
		t.Errorf("upstream calls = %d, want %d", calls, wantCalls)
	}
	return w
}

func (f *nativeRelayFixture) setPrice(t *testing.T, target nativeRelayTarget, prices model.TokenPrices) {
	t.Helper()
	if _, err := model.UpdateModelPrice(model.ModelPrice{
		ModelName: target.mapped, ChannelType: target.channel.Type,
		ModelPriceRates: model.ModelPriceRates{TokenPrices: prices},
	}, nil); err != nil {
		t.Fatal(err)
	}
}

type nativeRelayLedger struct {
	userBalance, tokenRemaining     money.Amount
	userSpent, tokenSpent           money.Amount
	channelSpent, otherChannelSpent money.Amount
	requests                        int
}

func (l nativeRelayLedger) reserve(amount money.Amount) nativeRelayLedger {
	l.userBalance -= amount
	l.tokenRemaining -= amount
	return l
}

func (f *nativeRelayFixture) ledger(t *testing.T, channelID int) nativeRelayLedger {
	t.Helper()
	user, err := model.GetUserById(f.user.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := model.GetTokenById(f.token.Id)
	if err != nil {
		t.Fatal(err)
	}
	var channels []model.Channel
	if err := f.db.Select("id", "spent_amount").Find(&channels).Error; err != nil {
		t.Fatal(err)
	}
	ledger := nativeRelayLedger{userBalance: user.Balance, tokenRemaining: token.RemainingAmount,
		userSpent: user.SpentAmount, tokenSpent: token.SpentAmount, requests: user.RequestCount}
	for _, channel := range channels {
		if channel.Id == channelID {
			ledger.channelSpent = channel.SpentAmount
		} else {
			ledger.otherChannelSpent += channel.SpentAmount
		}
	}
	return ledger
}

func waitForRelayTestSettlements(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := model.WaitForRelaySettlements(ctx); err != nil {
		t.Fatalf("wait for relay settlement: %v", err)
	}
}

func (f *nativeRelayFixture) waitForSettlement(t *testing.T, channelID int, before nativeRelayLedger, amount money.Amount, w *httptest.ResponseRecorder) {
	t.Helper()
	waitForRelayTestSettlements(t)
	want := before.reserve(amount)
	want.userSpent += amount
	want.tokenSpent += amount
	want.channelSpent += amount
	want.requests++
	if got := f.ledger(t, channelID); got != want {
		t.Fatalf("settled ledger = %+v, want %+v (HTTP %d: %s)", got, want, w.Code, w.Body)
	}
}

func (f *nativeRelayFixture) consumeLogs(t *testing.T) []model.Log {
	t.Helper()
	var logs []model.Log
	if err := f.db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	return logs
}

func newNativeRelayFixture(t *testing.T) *nativeRelayFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "relay.sqlite")), &gorm.Config{})
	if err != nil && strings.Contains(err.Error(), "go-sqlite3 requires cgo") {
		t.Skip("SQLite tests require CGO")
	}
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Option{}, &model.Log{}, &model.RelayCharge{}); err != nil {
		t.Fatal(err)
	}

	oldDB, oldLogDB, oldClient := model.DB, model.LOG_DB, client.HTTPClient
	oldRedis, oldSQLite, oldPostgres := common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL
	oldCache, oldApprox := config.MemoryCacheEnabled, config.ApproximateTokenEnabled
	oldLog, oldRetry, oldBuffer := config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer
	oldOptions, oldGroups := config.OptionMap, billingratio.GroupRatio2JSONString()
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL = false, true, false
	config.MemoryCacheEnabled, config.ApproximateTokenEnabled = false, true
	config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer = true, 0, 500
	t.Cleanup(func() {
		if err := db.Exec("DELETE FROM options").Error; err != nil {
			t.Error(err)
		}
		model.InitOptionMap()
		config.OptionMap = oldOptions
		if err := billingratio.UpdateGroupRatioByJSONString(oldGroups); err != nil {
			t.Error(err)
		}
		config.LogConsumeEnabled, config.RetryTimes, config.ReservationTokenBuffer = oldLog, oldRetry, oldBuffer
		config.MemoryCacheEnabled, config.ApproximateTokenEnabled = oldCache, oldApprox
		common.RedisEnabled, common.UsingSQLite, common.UsingPostgreSQL = oldRedis, oldSQLite, oldPostgres
		model.DB, model.LOG_DB, client.HTTPClient = oldDB, oldLogDB, oldClient
	})
	model.InitOptionMap()
	if err := billingratio.UpdateGroupRatioByJSONString(`{"native-fixture":2}`); err != nil {
		t.Fatal(err)
	}

	f := &nativeRelayFixture{db: db, engine: gin.New(), user: model.User{
		Username: "native-customer", Group: "native-fixture", Balance: 1_000_000_000, SpentAmount: 17_000_000, RequestCount: 2,
	}}
	if err := db.Create(&f.user).Error; err != nil {
		t.Fatal(err)
	}
	allowed := nativeClaudeAlias + "," + nativeGeminiAlias
	f.token = model.Token{UserId: f.user.Id, Name: "native-token", Key: "localnativefixture", Models: &allowed, RemainingAmount: 500_000_000, SpentAmount: 31_000_000}
	if err := f.token.Insert(); err != nil {
		t.Fatal(err)
	}
	insert := func(provider, keyHeader, alias, mapped string, channelType int, settings string) nativeRelayTarget {
		t.Helper()
		base, mapping := "https://"+provider+".native.relay.test", fmt.Sprintf(`{%q:%q}`, alias, mapped)
		// Both names are routable so the model restriction is tested independently.
		channel := model.Channel{Type: channelType, Group: f.user.Group, Name: provider, Key: provider + "-channel-key",
			Models: alias + "," + mapped, ModelMapping: &mapping, BaseURL: &base, ModelSettingsJSON: settings}
		if err := channel.Insert(); err != nil {
			t.Fatal(err)
		}
		return nativeRelayTarget{channel: channel, alias: alias, mapped: mapped, keyHeader: keyHeader}
	}
	claudeSettings := fmt.Sprintf(`{%q:{"allow_fast":true},%q:{"allow_fast":true}}`, nativeClaudeAlias, nativeClaudeModel)
	f.claude = insert("claude", claudeKeyHeader, nativeClaudeAlias, nativeClaudeModel, channeltype.Anthropic, claudeSettings)
	f.gemini = insert("gemini", geminiKeyHeader, nativeGeminiAlias, nativeGeminiModel, channeltype.Gemini, "")
	priority, base := int64(10), "https://incompatible.native.relay.test"
	wrongType := model.Channel{Type: channeltype.OpenAI, Group: f.user.Group, Name: "incompatible", Key: "decoy-channel-key",
		Models: allowed, BaseURL: &base, Priority: &priority}
	if err := wrongType.Insert(); err != nil {
		t.Fatal(err)
	}
	var requestNumber int
	f.engine.Use(func(c *gin.Context) {
		requestNumber++
		id := fmt.Sprintf("native-%d", requestNumber)
		c.Set(helper.RequestIdKey, id)
		c.Request = c.Request.WithContext(helper.SetRequestID(c.Request.Context(), id))
		c.Header(helper.RequestIdKey, id)
		c.Next()
	})
	SetRelayRouter(f.engine)
	return f
}
