package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/render"
	"jiewai-api/middleware"
	dbmodel "jiewai-api/model"
	"jiewai-api/monitor"
	"jiewai-api/relay/controller"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

// https://platform.openai.com/docs/api-reference/chat

func relayHelper(c *gin.Context, relayMode int) *model.ErrorWithStatusCode {
	ctx := c.Request.Context()
	capture := dbmodel.RelayLogFromContext(ctx)
	start := time.Now()
	if capture != nil {
		capture.Attempt = dbmodel.LogAttempt{
			ChannelId: c.GetInt(ctxkey.ChannelId), ChannelName: c.GetString(ctxkey.ChannelName), ChannelType: c.GetInt(ctxkey.Channel),
		}
	}
	var err *model.ErrorWithStatusCode
	switch relayMode {
	case relaymode.ImagesGenerations:
		err = controller.RelayImageHelper(c, relayMode)
	case relaymode.AudioSpeech:
		fallthrough
	case relaymode.AudioTranslation:
		fallthrough
	case relaymode.AudioTranscription:
		err = controller.RelayAudioHelper(c, relayMode)
	case relaymode.Proxy:
		err = controller.RelayProxyHelper(c, relayMode)
	default:
		err = controller.RelayTextHelper(c)
	}
	if err != nil {
		if c.GetBool(ctxkey.WebChat) {
			err.Error = safeWebChatError(err)
		} else if relaymode.IsNativeGeneration(relayMode) {
			err.Message = render.RedactNativeCredentials(c, err.Message)
		}
	}
	if capture != nil {
		attempt := &capture.Attempt
		attempt.ElapsedTime = time.Since(start).Milliseconds()
		var code any
		attempt.HTTPStatus = c.Writer.Status()
		if err != nil {
			attempt.HTTPStatus, code = err.StatusCode, err.Code
		}
		switch {
		case ctx.Err() != nil:
			attempt.Outcome = "canceled"
		case err != nil || attempt.HTTPStatus >= http.StatusBadRequest:
			attempt.Outcome = "failed"
		case attempt.Outcome == "":
			attempt.Outcome = "succeeded"
		}
		if attempt.Outcome == "failed" || attempt.Outcome == "canceled" {
			attempt.ErrorCode, attempt.ErrorMessage = dbmodel.RelayErrorSummary(attempt.Outcome, attempt.HTTPStatus, code)
		}
		capture.Outcome, capture.ChannelId, capture.ModelName = attempt.Outcome, attempt.ChannelId, attempt.ModelName
		capture.ErrorCode, capture.ErrorMessage = attempt.ErrorCode, attempt.ErrorMessage
		capture.Attempts = append(capture.Attempts, *attempt)
	}
	return err
}

func Relay(c *gin.Context) {
	ctx := c.Request.Context()
	relayMode := relaymode.GetByPath(c.Request.URL.Path)
	webChat := c.GetBool(ctxkey.WebChat)
	if config.DebugEnabled && !webChat {
		requestBody, _ := common.GetRequestBody(c)
		logger.Debugf(ctx, "request body: %s", string(requestBody))
	}
	channelId := c.GetInt(ctxkey.ChannelId)
	userId := c.GetInt(ctxkey.Id)
	bizErr := relayHelper(c, relayMode)
	if bizErr == nil {
		monitor.Emit(channelId, true)
		return
	}
	if ctx.Err() != nil {
		if webChat && ctx.Err() == context.DeadlineExceeded {
			writeWebChatTimeout(c)
		}
		return
	}
	lastFailedChannelId := channelId
	channelName := c.GetString(ctxkey.ChannelName)
	group := c.GetString(ctxkey.Group)
	originalModel := c.GetString(ctxkey.OriginalModel)
	go processChannelRelayError(ctx, userId, channelId, channelName, *bizErr, webChat)
	requestId := c.GetString(helper.RequestIdKey)
	retryTimes := config.RetryTimes
	if !shouldRetry(c, bizErr) {
		logger.Errorf(ctx, "relay error happen, status code is %d, won't retry in this case", bizErr.StatusCode)
		retryTimes = 0
	}
	reasoning := middleware.RequestedChatReasoning(c)
	for i := retryTimes; i > 0; i-- {
		var channel *dbmodel.Channel
		var err error
		if webChat {
			channel, err = dbmodel.SelectWebChatChannel(ctx, group, originalModel, lastFailedChannelId)
		} else {
			channel, err = dbmodel.CacheGetRandomSatisfiedChannel(group, originalModel, relayMode, i != retryTimes, reasoning)
		}
		if err != nil {
			if webChat {
				logger.Error(ctx, "no eligible web chat channel for retry")
			} else {
				logger.Errorf(ctx, "CacheGetRandomSatisfiedChannel failed: %+v", err)
			}
			break
		}
		logger.Infof(ctx, "using channel #%d to retry (remain times %d)", channel.Id, i)
		if channel.Id == lastFailedChannelId {
			continue
		}
		if err := middleware.SetupContextForSelectedChannel(c, channel, originalModel); err != nil {
			logger.Errorf(ctx, "retry channel cannot handle the requested reasoning effort: %v", err)
			break
		}
		requestBody, err := common.GetRequestBody(c)
		c.Request.Body = io.NopCloser(bytes.NewBuffer(requestBody))
		bizErr = relayHelper(c, relayMode)
		if bizErr == nil {
			return
		}
		if ctx.Err() != nil {
			break
		}
		channelId := c.GetInt(ctxkey.ChannelId)
		lastFailedChannelId = channelId
		channelName := c.GetString(ctxkey.ChannelName)
		go processChannelRelayError(ctx, userId, channelId, channelName, *bizErr, webChat)
		if !shouldRetry(c, bizErr) {
			break
		}
	}
	if ctx.Err() != nil {
		if webChat && ctx.Err() == context.DeadlineExceeded {
			writeWebChatTimeout(c)
		}
		return
	}
	if bizErr.StatusCode == http.StatusTooManyRequests {
		bizErr.Error.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	if relaymode.IsNativeGeneration(relayMode) {
		if !c.Writer.Written() || !bizErr.StreamErrorWritten {
			render.NativeError(c, relayMode, bizErr.StatusCode, bizErr.Error.Message)
		}
		return
	}
	bizErr.Error.Message = helper.MessageWithRequestId(bizErr.Error.Message, requestId)
	if c.Writer.Written() {
		if !bizErr.StreamErrorWritten && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
			_ = render.ObjectData(c, gin.H{"error": bizErr.Error})
		}
		return
	}
	c.Writer.Header().Del("Transfer-Encoding")
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(bizErr.StatusCode, gin.H{"error": bizErr.Error})
}

func shouldRetry(c *gin.Context, err *model.ErrorWithStatusCode) bool {
	if hasUnconfirmedRelayCharge(err) || c.Writer.Written() || c.Request.Context().Err() != nil {
		return false
	}
	if _, ok := c.Get(ctxkey.SpecificChannelId); ok {
		return false
	}
	statusCode := err.StatusCode
	if c.GetBool(ctxkey.WebChat) {
		return statusCode == http.StatusTooManyRequests || statusCode/100 == 5
	}
	if statusCode == http.StatusTooManyRequests {
		return true
	}
	if statusCode/100 == 5 {
		return true
	}
	if statusCode == http.StatusBadRequest {
		return false
	}
	if statusCode/100 == 2 {
		return false
	}
	return true
}

func hasUnconfirmedRelayCharge(err *model.ErrorWithStatusCode) bool {
	code, _ := err.Code.(string)
	return err.RefundFailed || code == "reserve_charge_failed" || code == "mark_dispatch_failed" || code == "relay_charge_lease_lost"
}

func processChannelRelayError(ctx context.Context, userId int, channelId int, channelName string, err model.ErrorWithStatusCode, webChat bool) {
	// Local funds or price failures are unrelated to upstream health.
	code, _ := err.Code.(string)
	if hasUnconfirmedRelayCharge(&err) || code == "model_price_not_configured" || code == "invalid_model_price" {
		return
	}
	if webChat && err.StatusCode == http.StatusForbidden {
		return
	}
	logger.Errorf(ctx, "relay error (channel id %d, user id: %d): %s", channelId, userId, err.Message)
	// https://platform.openai.com/docs/guides/error-codes/api-errors
	if monitor.ShouldDisableChannel(&err.Error, err.StatusCode) {
		monitor.DisableChannelWithContext(ctx, channelId, channelName, &err.Error, err.StatusCode)
	} else {
		monitor.Emit(channelId, false)
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := model.Error{
		Message: "API not implemented",
		Type:    "jiewai_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := model.Error{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}
