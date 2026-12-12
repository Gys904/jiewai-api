package middleware

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/relaymode"
)

type ModelRequest struct {
	Model           string          `json:"model" form:"model"`
	ReasoningEffort json.RawMessage `json:"reasoning_effort" form:"-"`
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		userId := c.GetInt(ctxkey.Id)
		mode := relaymode.GetByPath(c.Request.URL.Path)
		native := relaymode.IsNativeGeneration(mode)
		userGroup, groupErr := model.CacheGetUserGroup(userId)
		if native && groupErr != nil && userGroup == "" {
			abortWithMessage(c, http.StatusInternalServerError, "无法获取用户分组")
			return
		}
		c.Set(ctxkey.Group, userGroup)
		requestModel := c.GetString(ctxkey.RequestModel)
		if requestModel == "" && (mode == relaymode.Responses || native) {
			abortWithMessage(c, http.StatusBadRequest, "model is required")
			return
		}
		var channel *model.Channel
		channelId, ok := c.Get(ctxkey.SpecificChannelId)
		if ok {
			id, err := strconv.Atoi(channelId.(string))
			if err != nil {
				abortWithMessage(c, http.StatusBadRequest, "无效的渠道 Id")
				return
			}
			channel, err = model.GetChannelById(id, true)
			if err != nil {
				abortWithMessage(c, http.StatusBadRequest, "无效的渠道 Id")
				return
			}
			if channel.Status != model.ChannelStatusEnabled {
				abortWithMessage(c, http.StatusForbidden, "该渠道已被禁用")
				return
			}
			if !channeltype.SupportsRelayMode(mode, channel.Type) {
				message := "该渠道不支持此 API"
				if mode == relaymode.Responses {
					message = "该渠道不支持 Responses"
				}
				abortWithMessage(c, http.StatusBadRequest, message)
				return
			}
			if mode != relaymode.Proxy && (requestModel == "" || !inCommaSeparatedList(requestModel, channel.Models) ||
				!inCommaSeparatedList(userGroup, channel.Group)) {
				abortWithMessage(c, http.StatusForbidden, "该渠道不支持当前分组或模型")
				return
			}
		} else {
			var err error
			channel, err = model.CacheGetRandomSatisfiedChannel(userGroup, requestModel, mode, false, RequestedChatReasoning(c))
			if errors.Is(err, model.ErrChatReasoningUnsupported) {
				abortUnsupportedChatReasoning(c)
				return
			}
			if err != nil {
				message := fmt.Sprintf("当前分组 %s 下对于模型 %s 无可用渠道", userGroup, requestModel)
				abortWithMessage(c, http.StatusServiceUnavailable, message)
				return
			}
		}
		if err := SetupContextForSelectedChannel(c, channel, requestModel); err != nil {
			abortUnsupportedChatReasoning(c)
			return
		}
		logger.Debugf(ctx, "user id %d, user group: %s, request model: %s, using channel #%d", userId, userGroup, requestModel, channel.Id)
		c.Next()
	}
}

func RequestedChatReasoning(c *gin.Context) *model.ChatReasoningRequest {
	value, _ := c.Get(ctxkey.ChatReasoning)
	reasoning, _ := value.(*model.ChatReasoningRequest)
	return reasoning
}

func abortUnsupportedChatReasoning(c *gin.Context) {
	message := model.ErrChatReasoningUnsupported.Error()
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
		"message": helper.MessageWithRequestId(message, c.GetString(helper.RequestIdKey)),
		"type":    "jiewai_api_error",
		"code":    "reasoning_effort_unsupported",
		"param":   "reasoning_effort",
	}})
	logger.Error(c.Request.Context(), message)
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) error {
	level, err := RequestedChatReasoning(c).GeminiLevelForChannel(channel, modelName)
	if err != nil {
		return err
	}
	c.Set(ctxkey.GeminiChatThinkingLevel, level)
	c.Set(ctxkey.Channel, channel.Type)
	c.Set(ctxkey.ChannelId, channel.Id)
	c.Set(ctxkey.ChannelName, channel.Name)
	c.Set(ctxkey.ModelMapping, channel.GetModelMapping())
	c.Set(ctxkey.OriginalModel, modelName) // for retry
	c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", channel.Key))
	c.Set(ctxkey.BaseURL, channel.GetBaseURL())
	cfg, _ := channel.LoadConfig()
	settings := channel.GetModelSettings(modelName, cfg)
	cfg.AllowFast = settings.AllowFast
	c.Set(ctxkey.SystemPrompt, settings.SystemPrompt)
	// this is for backward compatibility
	if channel.Other != nil {
		switch channel.Type {
		case channeltype.Azure:
			if cfg.APIVersion == "" {
				cfg.APIVersion = *channel.Other
			}
		case channeltype.Xunfei:
			if cfg.APIVersion == "" {
				cfg.APIVersion = *channel.Other
			}
		case channeltype.Gemini:
			if cfg.APIVersion == "" {
				cfg.APIVersion = *channel.Other
			}
		case channeltype.AIProxyLibrary:
			if cfg.LibraryID == "" {
				cfg.LibraryID = *channel.Other
			}
		case channeltype.Ali:
			if cfg.Plugin == "" {
				cfg.Plugin = *channel.Other
			}
		}
	}
	c.Set(ctxkey.Config, cfg)
	return nil
}
