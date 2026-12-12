package model

import (
	"encoding/json"
	"errors"
	"strings"

	"jiewai-api/common/config"
	"jiewai-api/relay/channeltype"
)

var ErrInvalidModelCapabilities = errors.New("模型能力设置无效：请检查模态、推理档位和 Chat 推理翻译配置。")

// ModelCapabilities records declared capabilities. A nil list is unknown; an empty list declares none.
type ModelCapabilities struct {
	InputModalities        []string `json:"input_modalities"`
	OutputModalities       []string `json:"output_modalities"`
	ReasoningEfforts       []string `json:"reasoning_efforts"`
	TranslateChatReasoning bool     `json:"translate_chat_reasoning,omitempty"`
}

type storedModelSettings struct {
	ModelSettings
	Capabilities *boundModelCapabilities `json:"capabilities,omitempty"`
}

// The channel row and settings key scope the declaration to one channel and alias.
// The target binding also guards against edits made through the legacy channel API.
type boundModelCapabilities struct {
	ModelCapabilities
	ChannelType int    `json:"channel_type"`
	Upstream    string `json:"upstream"`
}

func (stored *boundModelCapabilities) forTarget(channelType int, upstream string) *ModelCapabilities {
	if stored == nil || stored.ChannelType != channelType || stored.Upstream != upstream {
		return nil
	}
	return &stored.ModelCapabilities
}

var capabilityModalities = []string{"text", "image", "audio"}
var capabilityReasoningEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

func parseModelCapabilities(raw json.RawMessage, channel *Channel, upstream string) (*ModelCapabilities, error) {
	var input *struct {
		ModelCapabilities
		Translate json.RawMessage `json:"translate_chat_reasoning"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, ErrInvalidModelCapabilities
	}
	if input == nil {
		return nil, nil // An explicit null clears the declaration.
	}
	caps := input.ModelCapabilities
	if input.Translate != nil {
		var enabled *bool
		if err := json.Unmarshal(input.Translate, &enabled); err != nil || enabled == nil {
			return nil, ErrInvalidModelCapabilities
		}
		caps.TranslateChatReasoning = *enabled
	}
	var valid bool
	if caps.InputModalities, valid = canonicalCapabilityList(caps.InputModalities, capabilityModalities); !valid {
		return nil, ErrInvalidModelCapabilities
	}
	if caps.OutputModalities, valid = canonicalCapabilityList(caps.OutputModalities, capabilityModalities); !valid {
		return nil, ErrInvalidModelCapabilities
	}
	if caps.ReasoningEfforts, valid = canonicalCapabilityList(caps.ReasoningEfforts, capabilityReasoningEfforts); !valid {
		return nil, ErrInvalidModelCapabilities
	}
	if caps.TranslateChatReasoning && len(intersectReasoningLevels(channel.verifiedChatReasoningLevels(upstream), caps.ReasoningEfforts)) == 0 {
		return nil, ErrInvalidModelCapabilities
	}
	return &caps, nil
}

func canonicalCapabilityList(values, allowed []string) ([]string, bool) {
	if values == nil {
		return nil, true
	}
	if len(values) > len(allowed) {
		return nil, false
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		seen[value] = true
	}
	canonical := make([]string, 0, len(values))
	for _, value := range allowed {
		if seen[value] {
			canonical = append(canonical, value)
		}
	}
	// Duplicates and unknown values both leave the canonical list shorter.
	return canonical, len(canonical) == len(values)
}

func (channel *Channel) verifiedChatReasoningLevels(upstream string) []string {
	if channel.Type != channeltype.Gemini {
		return nil
	}
	var levels []string
	switch upstream {
	case "gemini-3.1-pro-preview":
		levels = []string{"low", "medium", "high"}
	case "gemini-3-flash-preview":
		levels = []string{"minimal", "low", "medium", "high"}
	default:
		return nil
	}

	// Match the Chat adaptor's version precedence for these exact Gemini models.
	cfg, err := channel.LoadConfig()
	if err != nil {
		return nil
	}
	version := cfg.APIVersion
	if version == "" && channel.Other != nil {
		version = *channel.Other
	}
	if version == "" {
		version = config.GeminiVersion
	}
	if version != "v1" && version != "v1beta" {
		return nil
	}
	return levels
}

func intersectReasoningLevels(verified, declared []string) []string {
	var allowed []string
	for _, level := range verified {
		for _, effort := range declared {
			if effort == level {
				allowed = append(allowed, level)
				break
			}
		}
	}
	return allowed
}

// ChatReasoningTranslationLevels reports the explicitly opted-in levels for a published alias on this channel.
func (channel *Channel) ChatReasoningTranslationLevels(modelName string) []string {
	if modelName == "" || channel.Type != channeltype.Gemini || channel.ModelSettingsJSON == "" {
		return nil
	}
	upstream, _ := ResolveMappedModelName(modelName, channel.GetModelMapping())
	verified := channel.verifiedChatReasoningLevels(upstream)
	if len(verified) == 0 {
		return nil
	}
	settings, err := channel.readModelSettings()
	if err != nil {
		return nil
	}
	caps := settings[modelName].Capabilities.forTarget(channel.Type, upstream)
	if caps == nil || !caps.TranslateChatReasoning {
		return nil
	}
	for _, name := range strings.Split(channel.Models, ",") {
		if name == modelName {
			return intersectReasoningLevels(verified, caps.ReasoningEfforts)
		}
	}
	return nil
}
