package relaymode

import "strings"

func IsNativeGeneration(mode int) bool {
	return mode == AnthropicMessages || mode == GeminiGenerateContent
}

// IsGeminiModelsPath also matches requests missing the model or the slash.
func IsGeminiModelsPath(path string) bool {
	return path == GeminiModelsPath || strings.HasPrefix(path, GeminiModelsPath+"/") || strings.HasPrefix(path, GeminiModelsPath+":")
}

// ParseGeminiPath extracts the model and action from the decoded URL path.
func ParseGeminiPath(path string) (model string, stream bool, ok bool) {
	const prefix = GeminiModelsPath + "/"
	if !strings.HasPrefix(path, prefix) {
		return "", false, false
	}
	segment := path[len(prefix):]
	model, action, found := strings.Cut(segment, ":")
	if !found || strings.TrimSpace(model) == "" || strings.Contains(segment, "/") {
		return "", false, false
	}
	switch action {
	case "generateContent":
		return model, false, true
	case "streamGenerateContent":
		return model, true, true
	default:
		return "", false, false
	}
}

// IsWebChatPath identifies the reserved namespace, including unmatched child routes.
func IsWebChatPath(path string) bool {
	return path == webChatPathPrefix || strings.HasPrefix(path, webChatPathPrefix+"/")
}

func GetByPath(path string) int {
	if IsWebChatPath(path) {
		if path == WebChatCompletionsPath {
			return ChatCompletions
		}
		return Unknown
	}
	if path == AnthropicMessagesPath {
		return AnthropicMessages
	}
	if IsGeminiModelsPath(path) {
		if _, _, ok := ParseGeminiPath(path); ok {
			return GeminiGenerateContent
		}
		return Unknown
	}
	relayMode := Unknown
	if strings.HasPrefix(path, "/v1"+ProxyPathPrefix) {
		relayMode = Proxy
	} else if path == "/v1/responses" {
		relayMode = Responses
	} else if strings.HasPrefix(path, "/v1/chat/completions") {
		relayMode = ChatCompletions
	} else if strings.HasPrefix(path, "/v1/completions") {
		relayMode = Completions
	} else if strings.HasPrefix(path, "/v1/embeddings") {
		relayMode = Embeddings
	} else if strings.HasSuffix(path, "embeddings") {
		relayMode = Embeddings
	} else if strings.HasPrefix(path, "/v1/moderations") {
		relayMode = Moderations
	} else if strings.HasPrefix(path, "/v1/images/generations") {
		relayMode = ImagesGenerations
	} else if strings.HasPrefix(path, "/v1/edits") {
		relayMode = Edits
	} else if strings.HasPrefix(path, "/v1/audio/speech") {
		relayMode = AudioSpeech
	} else if strings.HasPrefix(path, "/v1/audio/transcriptions") {
		relayMode = AudioTranscription
	} else if strings.HasPrefix(path, "/v1/audio/translations") {
		relayMode = AudioTranslation
	}
	return relayMode
}
