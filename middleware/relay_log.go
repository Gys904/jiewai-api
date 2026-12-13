package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/model"
	"jiewai-api/relay/relaymode"
)

func RelayLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		mode := relaymode.GetByPath(c.Request.URL.Path)
		if mode == relaymode.Unknown || !config.LogConsumeEnabled {
			c.Next()
			return
		}
		start := time.Now()
		capture := &model.RelayLogCapture{}
		capture.Protocol = relayProtocol(mode)
		capture.Endpoint = c.FullPath()
		if c.GetBool(ctxkey.WebChat) {
			capture.UserId = c.GetInt(ctxkey.Id)
			capture.Source = model.WebChatLogSource
		}
		if mode == relaymode.GeminiGenerateContent {
			_, capture.IsStream, _ = relaymode.ParseGeminiPath(c.Request.URL.Path)
			capture.Endpoint = relaymode.GeminiModelsPath + "/{model}:generateContent"
			if capture.IsStream {
				capture.Endpoint = relaymode.GeminiModelsPath + "/{model}:streamGenerateContent"
			}
		}
		ctx := model.WithRelayLog(c.Request.Context(), capture)
		c.Request = c.Request.WithContext(ctx)
		c.Next()

		capture.CreatedAt = start.Unix()
		capture.ElapsedTime = time.Since(start).Milliseconds()
		capture.HTTPStatus = c.Writer.Status()
		capture.Group = c.GetString(ctxkey.Group)
		if capture.Outcome == "" {
			switch {
			case ctx.Err() != nil:
				capture.Outcome = "canceled"
			case capture.HTTPStatus >= http.StatusBadRequest:
				capture.Outcome = "failed"
			default:
				capture.Outcome = "succeeded"
			}
		}
		if capture.ErrorCode == "" && capture.Outcome != "succeeded" {
			capture.ErrorCode, capture.ErrorMessage = model.RelayErrorSummary(capture.Outcome, capture.HTTPStatus, nil)
		}
		capture.Finish(ctx)
	}
}

func relayProtocol(mode int) string {
	switch mode {
	case relaymode.ChatCompletions:
		return "openai_chat"
	case relaymode.Responses:
		return "openai_responses"
	case relaymode.AnthropicMessages:
		return "anthropic_messages"
	case relaymode.GeminiGenerateContent:
		return "gemini"
	case relaymode.Proxy:
		return "proxy"
	default:
		return "openai_other"
	}
}
