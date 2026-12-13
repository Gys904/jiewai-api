package relaymode

const (
	ProxyPathPrefix       = "/jiewai-api/proxy/"
	AnthropicMessagesPath = "/v1/messages"
	GeminiModelsPath      = "/v1beta/models"

	webChatPathPrefix      = "/api/chat"
	WebChatModelsPath      = webChatPathPrefix + "/models"
	WebChatCompletionsPath = webChatPathPrefix + "/completions"
)

const (
	Unknown = iota
	ChatCompletions
	Completions
	Embeddings
	Moderations
	ImagesGenerations
	Edits
	AudioSpeech
	AudioTranscription
	AudioTranslation
	// Proxy is a special relay mode for proxying requests to custom upstream
	Proxy
	Responses
	AnthropicMessages
	GeminiGenerateContent
)
