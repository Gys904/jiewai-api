package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"jiewai-api/common/helper"
	"jiewai-api/relay/constant/role"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/billing"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/controller/validator"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func getAndValidateTextRequest(c *gin.Context, relayMode int) (*relaymodel.GeneralOpenAIRequest, error) {
	textRequest := &relaymodel.GeneralOpenAIRequest{}
	err := common.UnmarshalBodyReusable(c, textRequest)
	if err != nil {
		return nil, err
	}
	if relayMode == relaymode.Moderations && textRequest.Model == "" {
		textRequest.Model = "text-moderation-latest"
	}
	if relayMode == relaymode.Embeddings && textRequest.Model == "" {
		textRequest.Model = c.Param("model")
	}
	err = validator.ValidateTextRequest(textRequest, relayMode)
	if err != nil {
		return nil, err
	}
	return textRequest, nil
}

func getPromptTokens(textRequest *relaymodel.GeneralOpenAIRequest, relayMode int) int {
	switch relayMode {
	case relaymode.ChatCompletions:
		return openai.CountTokenMessages(textRequest.Messages, textRequest.Model)
	case relaymode.Completions:
		return openai.CountTokenInput(textRequest.Prompt, textRequest.Model)
	case relaymode.Moderations:
		return openai.CountTokenInput(textRequest.Input, textRequest.Model)
	}
	return 0
}

func reserveCharge(ctx context.Context, meta *meta.Meta, amount money.Amount) (*billing.Reservation, *relaymodel.ErrorWithStatusCode) {
	if err := ctx.Err(); err != nil {
		return nil, openai.ErrorWrapper(err, "request_canceled", http.StatusRequestTimeout)
	}
	reservation, err := billing.Reserve(ctx, meta.UserId, meta.TokenId, amount)
	switch {
	case err == nil:
		return reservation, nil
	case ctx.Err() != nil:
		return nil, openai.ErrorWrapper(ctx.Err(), "request_canceled", http.StatusRequestTimeout)
	case errors.Is(err, model.ErrInsufficientBalance):
		return nil, openai.ErrorWrapper(model.ErrInsufficientBalance, "insufficient_user_quota", http.StatusForbidden)
	case errors.Is(err, model.ErrInsufficientTokenAmount):
		return nil, openai.ErrorWrapper(model.ErrInsufficientTokenAmount, "pre_consume_token_quota_failed", http.StatusForbidden)
	default:
		logger.Error(ctx, "error reserving relay charge: "+err.Error())
		return nil, openai.ErrorWrapper(errors.New("could not reserve billing amount"), "reserve_charge_failed", http.StatusInternalServerError)
	}
}

func refundUnsettledCharge(ctx context.Context, reservation *billing.Reservation, relayErr **relaymodel.ErrorWithStatusCode) {
	if reservation.Refund(ctx) {
		return
	}
	// Keep the original upstream status and response handling, if any.
	if *relayErr == nil {
		*relayErr = openai.ErrorWrapper(errors.New("could not refund reserved billing amount"), "refund_charge_failed", http.StatusInternalServerError)
	}
	(*relayErr).RefundFailed = true
}

func settleTextCharge(ctx context.Context, usage *relaymodel.Usage, meta *meta.Meta, price textPrice, reservation *billing.Reservation, systemPromptReset bool) {
	promptTokens := usage.PromptTokens
	completionTokens := usage.CompletionTokens
	snapshot := &model.LogBilling{
		InputTokens:    promptTokens,
		OutputTokens:   completionTokens,
		UsageSource:    "upstream",
		ReservedAmount: reservation.Amount(),
	}
	if usage.Estimated {
		snapshot.UsageSource = "estimated"
	}
	rates, tierDetails := price.forUsage(meta, usage, snapshot)
	amount, details, err := rates.settle(usage, snapshot)
	if err != nil {
		logger.Errorf(ctx, "invalid billable usage for model %s: %d input tokens, %d output tokens: %v", meta.ActualModelName, promptTokens, completionTokens, err)
		failCharge(ctx, reservation, snapshot, "计费用量无效")
		return
	}
	content := rates.logContent
	if tierDetails != "" {
		content = tierDetails + "\n" + content
	}
	if details != "" {
		content += "\n" + details
	}
	if details != "" || tierDetails != "" {
		// Both amounts are nonnegative; their difference fits in a signed Amount.
		delta := amount - snapshot.ReservedAmount
		deltaText := delta.String()
		if delta > 0 {
			deltaText = "+" + deltaText
		}
		currency := rates.logPrices.Currency
		content += fmt.Sprintf("\n预扣金额 %s %s，退补金额 %s %s", snapshot.ReservedAmount, currency, deltaText, currency)
	}
	settleCharge(ctx, reservation, &model.Log{
		UserId:            meta.UserId,
		ChannelId:         meta.ChannelId,
		PromptTokens:      promptTokens,
		CompletionTokens:  completionTokens,
		ModelName:         meta.ActualModelName,
		TokenName:         meta.TokenName,
		Amount:            amount,
		Content:           content,
		IsStream:          meta.IsStream,
		ElapsedTime:       helper.CalcElapsedTime(meta.StartTime),
		SystemPromptReset: systemPromptReset,
		Billing:           snapshot,
	})
}

func settleCharge(ctx context.Context, reservation *billing.Reservation, log *model.Log) {
	snapshot := log.Billing
	if err := reservation.Settle(ctx, log.Amount, log.ChannelId); err != nil {
		logger.Error(ctx, "error settling relay charge: "+err.Error())
		failCharge(ctx, reservation, snapshot, "金额结算失败")
		return
	}
	if snapshot.Status == "" {
		snapshot.Status = "settled"
	}
	snapshot.SettledAmount = log.Amount
	if delta := log.Amount - snapshot.ReservedAmount; delta > 0 {
		snapshot.AdditionalAmount = delta
	} else if delta < 0 {
		snapshot.RefundedAmount = -delta
	}
	model.RecordConsumeLog(ctx, log)
}

func failCharge(ctx context.Context, reservation *billing.Reservation, snapshot *model.LogBilling, note string) {
	refunded := reservation.Refund(ctx)
	snapshot.Status, snapshot.Note = "failed", note
	if snapshot.ReservedAmount > 0 {
		if refunded {
			snapshot.RefundedAmount = snapshot.ReservedAmount
			snapshot.Note += "，已退回预扣金额"
		} else {
			snapshot.Note += "，退回预扣金额失败"
		}
	}
	model.RecordRelaySettlementFailure(ctx, snapshot, !refunded)
}

func isErrorHappened(meta *meta.Meta, resp *http.Response) bool {
	if resp == nil {
		if meta.ChannelType == channeltype.AwsClaude {
			return false
		}
		return true
	}
	if resp.StatusCode != http.StatusOK &&
		// replicate return 201 to create a task
		resp.StatusCode != http.StatusCreated {
		return true
	}
	if meta.ChannelType == channeltype.DeepL {
		// skip stream check for deepl
		return false
	}

	if meta.IsStream && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") &&
		// Even if stream mode is enabled, replicate will first return a task info in JSON format,
		// requiring the client to request the stream endpoint in the task info
		meta.ChannelType != channeltype.Replicate {
		return true
	}
	return false
}

func setSystemPrompt(ctx context.Context, request *relaymodel.GeneralOpenAIRequest, prompt string) (reset bool) {
	if prompt == "" {
		return false
	}
	if len(request.Messages) == 0 {
		return false
	}
	if request.Messages[0].Role == role.System {
		request.Messages[0].Content = prompt
		logger.Infof(ctx, "rewrite system prompt")
		return true
	}
	request.Messages = append([]relaymodel.Message{{
		Role:    role.System,
		Content: prompt,
	}}, request.Messages...)
	logger.Infof(ctx, "add system prompt")
	return true
}
