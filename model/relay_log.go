package model

import (
	"context"
	"net/http"
	"sync"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
)

const WebChatLogSource = "web_chat"

type relayLogKey uint8

const (
	relayLogActive relayLogKey = iota
	relayLogFinal
)

// RelayLogCapture is owned by the request goroutine until it finishes. Billing
// runs with the finalized snapshot and never accesses the live request.
type RelayLogCapture struct {
	Log
	Attempt LogAttempt
	settle  func(context.Context)
}

func WithRelayLog(ctx context.Context, capture *RelayLogCapture) context.Context {
	return context.WithValue(ctx, relayLogActive, capture)
}

func RelayLogFromContext(ctx context.Context) *RelayLogCapture {
	capture, _ := ctx.Value(relayLogActive).(*RelayLogCapture)
	return capture
}

func NoteRelayModel(ctx context.Context, mapped string, stream bool) {
	if capture := RelayLogFromContext(ctx); capture != nil {
		capture.Attempt.ModelName = mapped
		capture.IsStream = stream
	}
}

func NoteRelayReservation(ctx context.Context, amount money.Amount) {
	if capture := RelayLogFromContext(ctx); capture != nil {
		capture.Attempt.ReservedAmount = amount
	}
}

func NoteRelayRefund(ctx context.Context, amount money.Amount, succeeded bool) {
	if capture := RelayLogFromContext(ctx); capture != nil && amount > 0 {
		if succeeded {
			capture.Attempt.RefundedAmount = amount
		} else {
			capture.Attempt.RefundFailed = true
		}
	}
}

var relaySettlementActivity struct {
	sync.Mutex
	active int
	idle   chan struct{}
}

func runRelaySettlement(ctx context.Context, settle func(context.Context)) {
	activity := &relaySettlementActivity
	activity.Lock()
	if activity.active == 0 {
		activity.idle = make(chan struct{})
	}
	activity.active++
	activity.Unlock()
	go func() {
		defer func() {
			activity.Lock()
			activity.active--
			if activity.active == 0 {
				close(activity.idle)
			}
			activity.Unlock()
		}()
		settle(ctx)
	}()
}

// WaitForRelaySettlements is called after the HTTP server stops admitting work
// and all active handlers have returned.
func WaitForRelaySettlements(ctx context.Context) error {
	relaySettlementActivity.Lock()
	active, idle := relaySettlementActivity.active, relaySettlementActivity.idle
	relaySettlementActivity.Unlock()
	if active == 0 {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func ScheduleRelaySettlement(ctx context.Context, settle func(context.Context)) {
	if capture := RelayLogFromContext(ctx); capture != nil {
		capture.settle = settle
		return
	}
	runRelaySettlement(ctx, settle)
}

func (capture *RelayLogCapture) Finish(ctx context.Context) {
	log := capture.Log
	if capture.settle != nil {
		final := context.WithValue(WithRelayLog(ctx, nil), relayLogFinal, &log)
		runRelaySettlement(final, capture.settle)
		return
	}
	if log.UserId == 0 || !config.LogConsumeEnabled {
		return
	}
	billing := mergeAttemptAmounts(ctx, LogBilling{Status: "none"}, log.Attempts)
	if billing != nil && billing.ReservedAmount > 0 {
		if billing.Status != "failed" {
			billing.Status = "refunded"
		}
		log.Billing = billing
	}
	recordCallResult(ctx, &log)
}

func fillRelayLog(ctx context.Context, log *Log) {
	final, _ := ctx.Value(relayLogFinal).(*Log)
	if final == nil {
		return
	}
	log.RequestedModel, log.Protocol, log.Endpoint = final.RequestedModel, final.Protocol, final.Endpoint
	log.HTTPStatus = final.HTTPStatus
	if log.Outcome == "" {
		log.Outcome = final.Outcome
	}
	if log.ErrorCode == "" {
		log.ErrorCode, log.ErrorMessage = final.ErrorCode, final.ErrorMessage
	}
	log.Group, log.Attempts = final.Group, final.Attempts
	log.CreatedAt = final.CreatedAt
	log.ElapsedTime, log.IsStream = final.ElapsedTime, final.IsStream
	if log.Billing != nil && len(final.Attempts) > 1 {
		// Billing already includes the final attempt. Add only earlier attempts.
		log.Billing = mergeAttemptAmounts(ctx, *log.Billing, final.Attempts[:len(final.Attempts)-1])
	}
}

// If attempt totals do not fit Amount, retain the call and its individual
// attempts instead of publishing a wrapped or partial billing summary.
func mergeAttemptAmounts(ctx context.Context, billing LogBilling, attempts []LogAttempt) *LogBilling {
	for _, attempt := range attempts {
		var err error
		billing.ReservedAmount, err = money.Add(billing.ReservedAmount, attempt.ReservedAmount)
		if err != nil {
			logger.Error(ctx, "reserved amount across relay attempts could not be logged: "+err.Error())
			return nil
		}
		billing.RefundedAmount, err = money.Add(billing.RefundedAmount, attempt.RefundedAmount)
		if err != nil {
			logger.Error(ctx, "refunded amount across relay attempts could not be logged: "+err.Error())
			return nil
		}
		if attempt.RefundFailed {
			billing.Status = "failed"
		}
	}
	return &billing
}

func RecordRelaySettlementFailure(ctx context.Context, billing *LogBilling, refundFailed bool) {
	final, _ := ctx.Value(relayLogFinal).(*Log)
	if final == nil || !config.LogConsumeEnabled {
		return
	}
	log := *final
	log.ErrorCode = "settlement_failed"
	log.ErrorMessage = "金额结算失败"
	log.Billing = billing
	fillRelayLog(ctx, &log)
	if last := len(log.Attempts) - 1; last >= 0 && billing.ReservedAmount > 0 {
		// The request snapshot is immutable. Use this attempt's refund, not the merged total.
		log.Attempts = append([]LogAttempt(nil), log.Attempts...)
		log.Attempts[last].RefundedAmount = billing.RefundedAmount
		log.Attempts[last].RefundFailed = refundFailed
	}
	recordCallResult(ctx, &log)
}

func recordCallResult(ctx context.Context, log *Log) {
	log.Type = LogTypeCallResult
	log.Username = GetUsernameById(log.UserId)
	recordLogHelper(ctx, log)
}

// Persist a stable diagnostic without copying provider errors or client inputs.
func RelayErrorSummary(outcome string, status int, code any) (string, string) {
	if outcome == "canceled" {
		return "request_canceled", "请求已中止"
	}
	name, _ := code.(string)
	switch name {
	case "incomplete_stream", "incomplete_gemini_stream", "read_stream_failed", "read_gemini_stream_failed":
		return "stream_interrupted", "流式响应在结束前中断"
	case "insufficient_user_quota", "pre_consume_token_quota_failed":
		return "insufficient_quota", "余额不足或预扣失败"
	case "model_price_not_configured":
		return name, "模型未配置此请求的单价"
	case "invalid_model_price":
		return name, "模型价格配置无效"
	case "do_request_failed":
		return "upstream_request_failed", "连接上游或发送请求失败"
	case "invalid_text_request", "invalid_image_request":
		return "invalid_request", "请求参数无效"
	case "invalid_api_type", "unsupported_channel":
		return "unsupported_channel", "渠道不支持此请求"
	}
	switch status {
	case http.StatusUnauthorized:
		return "authentication_failed", "认证失败"
	case http.StatusForbidden:
		return "request_forbidden", "当前令牌、账户或分组不允许此请求"
	case http.StatusTooManyRequests:
		return "rate_limited", "请求触发限流"
	case http.StatusServiceUnavailable:
		return "service_unavailable", "当前没有可用渠道或上游服务暂不可用"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "request_timeout", "请求超时"
	default:
		if status >= http.StatusInternalServerError {
			return "relay_failed", "转发或处理上游响应失败"
		}
		return "request_rejected", "请求被拒绝"
	}
}
