package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/common/render"
	"jiewai-api/model"
	relaymodel "jiewai-api/relay/model"
)

func ListWebChatModels(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	models, err := model.ListWebChatModels(c.Request.Context(), c.GetString(ctxkey.Group))
	if err != nil {
		logger.Error(c.Request.Context(), "could not list web chat models")
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "暂时无法加载可用的聊天模型。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": models})
}

// safeWebChatError retains only server-defined codes and messages for the browser,
// usage logs, and channel diagnostics. Provider errors can echo chat content.
func safeWebChatError(err *relaymodel.ErrorWithStatusCode) relaymodel.Error {
	code, _ := err.Code.(string)
	message := "模型服务暂时不可用，请稍后重试。"
	switch code {
	case "insufficient_user_quota":
		message = "账号余额不足，无法发送。"
	case "web_chat_group_changed":
		message = "账号分组已变更，请重新加载模型列表。"
	case "web_chat_account_unavailable":
		message = "当前账号不能使用站内聊天。"
	case "invalid_text_request", "quota_out_of_range":
		message = "聊天请求无效或超出限制。"
	case "model_price_not_configured", "invalid_model_price":
		message = "这个模型暂时没有可用的聊天价格。"
	case "request_canceled", "web_chat_timeout":
		message = "聊天请求已中断或超时。"
	case "reserve_charge_failed", "mark_dispatch_failed", "relay_charge_lease_lost", "refund_charge_failed":
		message = "暂时无法处理聊天费用，请稍后重试。"
	case "web_chat_output_limit":
		message = "回复太长，已停止生成。"
	case "invalid_stream_event", "stream_read_failed", "stream_interrupted":
		message = "回复在结束前中断，请稍后重试。"
	default:
		code = "web_chat_upstream_failed"
		if err.StatusCode == http.StatusTooManyRequests {
			message = "模型服务繁忙，请稍后重试。"
		}
	}
	return relaymodel.Error{Type: "jiewai_api_error", Code: code, Message: message}
}

func writeWebChatTimeout(c *gin.Context) {
	failure := gin.H{"error": safeWebChatError(&relaymodel.ErrorWithStatusCode{
		Error: relaymodel.Error{Code: "web_chat_timeout"}, StatusCode: http.StatusGatewayTimeout,
	})}
	if c.Writer.Written() {
		_ = render.ObjectData(c, failure)
		return
	}
	c.Writer.Header().Del("Transfer-Encoding")
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusGatewayTimeout, failure)
}
