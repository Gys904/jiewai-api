package channeltype

import (
	"strings"

	"jiewai-api/relay/apitype"
	"jiewai-api/relay/relaymode"
)

var ResponsesTypes = []int{OpenAI, OpenAICompatible}

func IsValid(channelType int) bool {
	return channelType > Unknown && channelType < Dummy && channelType != reservedType8
}

// RelayModeChannelTypes returns nil for modes that do not filter channel types.
func RelayModeChannelTypes(mode int) []int {
	switch mode {
	case relaymode.Responses:
		return ResponsesTypes
	case relaymode.AnthropicMessages:
		return []int{Anthropic}
	case relaymode.GeminiGenerateContent:
		return []int{Gemini}
	case relaymode.Proxy:
		return []int{Proxy}
	default:
		return nil
	}
}

func SupportsRelayMode(mode, channelType int) bool {
	if !IsValid(channelType) {
		return false
	}
	types := RelayModeChannelTypes(mode)
	if len(types) == 0 {
		return true
	}
	for _, supported := range types {
		if supported == channelType {
			return true
		}
	}
	return false
}

func SupportsResponses(channelType int) bool {
	return SupportsRelayMode(relaymode.Responses, channelType)
}

func SupportsFastPricing(channelType int) bool {
	switch channelType {
	case OpenAI, OpenAICompatible, Azure, Anthropic:
		return true
	default:
		return false
	}
}

const (
	CachePricingRead   = "read"
	CachePricingOpenAI = "openai"
	CachePricingClaude = "claude"
)

func CachePricingType(channelType int, modelName string) string {
	switch channelType {
	case OpenAI, OpenAICompatible, Azure:
		return CachePricingOpenAI
	case Gemini, GeminiOpenAICompatible:
		return CachePricingRead
	case Anthropic:
		return CachePricingClaude
	case VertextAI:
		if strings.HasPrefix(modelName, "gemini-") {
			return CachePricingRead
		}
	}
	return ""
}

func SupportsRequestPricing(channelType int) bool {
	// These adaptors validate the upstream terminal event before returning usage.
	switch channelType {
	case OpenAI, OpenAICompatible, Azure, Anthropic, Gemini, GeminiOpenAICompatible, VertextAI:
		return true
	default:
		return false
	}
}

func SupportsContextPricing(channelType int) bool {
	// These adaptors normalize input usage for context interval selection.
	switch channelType {
	case OpenAI, OpenAICompatible, Azure, Anthropic, Gemini, GeminiOpenAICompatible, VertextAI:
		return true
	default:
		return false
	}
}

func SupportsTextRequestPrice(mode, channelType int) bool {
	return SupportsRequestPricing(channelType) && (mode == relaymode.ChatCompletions || mode == relaymode.Responses ||
		relaymode.IsNativeGeneration(mode) || mode == relaymode.Completions && ToAPIType(channelType) == apitype.OpenAI)
}

func ToAPIType(channelType int) int {
	if !IsValid(channelType) {
		return apitype.Dummy // No adaptor for invalid or retired channel types.
	}
	apiType := apitype.OpenAI
	switch channelType {
	case Anthropic:
		apiType = apitype.Anthropic
	case Baidu:
		apiType = apitype.Baidu
	case PaLM:
		apiType = apitype.PaLM
	case Zhipu:
		apiType = apitype.Zhipu
	case Ali:
		apiType = apitype.Ali
	case Xunfei:
		apiType = apitype.Xunfei
	case AIProxyLibrary:
		apiType = apitype.AIProxyLibrary
	case Tencent:
		apiType = apitype.Tencent
	case Gemini:
		apiType = apitype.Gemini
	case Ollama:
		apiType = apitype.Ollama
	case AwsClaude:
		apiType = apitype.AwsClaude
	case Coze:
		apiType = apitype.Coze
	case Cohere:
		apiType = apitype.Cohere
	case Cloudflare:
		apiType = apitype.Cloudflare
	case DeepL:
		apiType = apitype.DeepL
	case VertextAI:
		apiType = apitype.VertexAI
	case Replicate:
		apiType = apitype.Replicate
	case Proxy:
		apiType = apitype.Proxy
	}

	return apiType
}
