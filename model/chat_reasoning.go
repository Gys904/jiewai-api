package model

import (
	"errors"
	"strings"

	"jiewai-api/relay/channeltype"
)

var ErrChatReasoningUnsupported = errors.New("当前可用渠道无法转发该推理档位，请改用支持的档位或原生接口。")

// ChatReasoningRequest retains the explicit Chat effort and the routing
// requirement across attempts, even if an opted-in channel stops being eligible.
type ChatReasoningRequest struct {
	Effort   string
	required bool
}

func (r *ChatReasoningRequest) filterChannels(channels []*Channel, modelName string) ([]*Channel, error) {
	if r == nil {
		return channels, nil
	}
	compatible := make([]*Channel, 0, len(channels))
	for _, channel := range channels {
		level, optedIn := r.translationFor(channel, modelName)
		r.required = r.required || optedIn
		if level != "" || forwardsChatReasoning(channel.Type) {
			compatible = append(compatible, channel)
		}
	}
	if !r.required {
		return channels, nil
	}
	if len(compatible) == 0 {
		return nil, ErrChatReasoningUnsupported
	}
	return compatible, nil
}

// GeminiLevelForChannel also checks explicitly selected channels before dispatch.
func (r *ChatReasoningRequest) GeminiLevelForChannel(channel *Channel, modelName string) (string, error) {
	if r == nil {
		return "", nil
	}
	level, optedIn := r.translationFor(channel, modelName)
	r.required = r.required || optedIn
	if r.required && level == "" && !forwardsChatReasoning(channel.Type) {
		return "", ErrChatReasoningUnsupported
	}
	return level, nil
}

func (r *ChatReasoningRequest) translationFor(channel *Channel, modelName string) (level string, optedIn bool) {
	levels := channel.ChatReasoningTranslationLevels(modelName)
	effort := strings.TrimSpace(r.Effort)
	for _, supported := range levels {
		if strings.EqualFold(effort, supported) {
			return strings.ToUpper(supported), true
		}
	}
	return "", len(levels) > 0
}

func forwardsChatReasoning(channelType int) bool {
	switch channelType {
	case channeltype.OpenAI, channeltype.OpenAICompatible, channeltype.Custom, channeltype.Azure, channeltype.GeminiOpenAICompatible:
		return true
	default:
		return false
	}
}
