package anthropic

import (
	"encoding/json"

	"jiewai-api/relay/model"
)

// https://docs.anthropic.com/claude/reference/messages_post

type ImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type Content struct {
	Type   string       `json:"type"`
	Text   string       `json:"text,omitempty"`
	Source *ImageSource `json:"source,omitempty"`
	// tool_calls
	Id        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     any    `json:"input,omitempty"`
	Content   any    `json:"content,omitempty"`
	ToolUseId string `json:"tool_use_id,omitempty"`
}

type Message struct {
	Role    string    `json:"role"`
	Content []Content `json:"content"`
}

type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	InputSchema InputSchema `json:"input_schema"`
}

type InputSchema struct {
	Type       string `json:"type"`
	Properties any    `json:"properties,omitempty"`
	Required   any    `json:"required,omitempty"`
}

type Request struct {
	Model         string    `json:"model"`
	Messages      []Message `json:"messages"`
	System        string    `json:"system,omitempty"`
	MaxTokens     int       `json:"max_tokens,omitempty"`
	StopSequences []string  `json:"stop_sequences,omitempty"`
	Stream        bool      `json:"stream,omitempty"`
	Temperature   *float64  `json:"temperature,omitempty"`
	TopP          *float64  `json:"top_p,omitempty"`
	TopK          int       `json:"top_k,omitempty"`
	Speed         string    `json:"speed,omitempty"`
	Tools         []Tool    `json:"tools,omitempty"`
	ToolChoice    any       `json:"tool_choice,omitempty"`
}

type Usage struct {
	InputTokens         int                       `json:"input_tokens"`
	OutputTokens        int                       `json:"output_tokens"`
	CacheReadTokens     *model.CacheTokenCount    `json:"cache_read_input_tokens,omitempty"`
	CacheCreationTokens *model.CacheTokenCount    `json:"cache_creation_input_tokens,omitempty"`
	CacheCreation       json.RawMessage           `json:"cache_creation,omitempty"`
	Speed               model.ReportedServiceTier `json:"speed,omitempty"`
}

func (u Usage) mergeCache(cache *model.CacheUsage) {
	if u.CacheReadTokens != nil {
		cache.ReadTokens = u.CacheReadTokens
	}
	if u.CacheCreationTokens != nil {
		cache.WriteTokens = u.CacheCreationTokens
	}
	if len(u.CacheCreation) == 0 || string(u.CacheCreation) == "null" {
		return
	}
	var split struct {
		Short *model.CacheTokenCount `json:"ephemeral_5m_input_tokens"`
		Long  *model.CacheTokenCount `json:"ephemeral_1h_input_tokens"`
	}
	if err := json.Unmarshal(u.CacheCreation, &split); err != nil {
		invalid := model.CacheTokenCount(-1)
		cache.ShortWriteTokens, cache.LongWriteTokens = &invalid, &invalid
		return
	}
	if split.Short != nil {
		cache.ShortWriteTokens = split.Short
	}
	if split.Long != nil {
		cache.LongWriteTokens = split.Long
	}
}

type Error struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type Response struct {
	Id           string    `json:"id"`
	Type         string    `json:"type"`
	Role         string    `json:"role"`
	Content      []Content `json:"content"`
	Model        string    `json:"model"`
	StopReason   *string   `json:"stop_reason"`
	StopSequence *string   `json:"stop_sequence"`
	Usage        Usage     `json:"usage"`
	Error        Error     `json:"error"`
}

type Delta struct {
	Type         string  `json:"type"`
	Text         string  `json:"text"`
	PartialJson  string  `json:"partial_json,omitempty"`
	StopReason   *string `json:"stop_reason"`
	StopSequence *string `json:"stop_sequence"`
}

type StreamResponse struct {
	Type         string    `json:"type"`
	Message      *Response `json:"message"`
	Index        int       `json:"index"`
	ContentBlock *Content  `json:"content_block"`
	Delta        *Delta    `json:"delta"`
	Usage        *Usage    `json:"usage"`
	Error        Error     `json:"error"`
}

// These decoding views distinguish absent usage counters from explicit zero in
// the converted relay, while Response and StreamResponse also serve Bedrock.
type meteredResponse struct {
	Response
	Usage *nativeUsage `json:"usage"`
}

type meteredStreamResponse struct {
	StreamResponse
	Message *meteredResponse `json:"message"`
	Usage   *nativeUsage     `json:"usage"`
}

// The native response structs decode only fields used for validation and billing.
// Keep the wire response unchanged, including content types the relay does not know.
type nativeMessage struct {
	Type       string          `json:"type"`
	Id         string          `json:"id"`
	Content    []nativeContent `json:"content"`
	StopReason string          `json:"stop_reason"`
	Usage      *nativeUsage    `json:"usage"`
	Error      *Error          `json:"error"`
}

type nativeContent struct {
	Type        string          `json:"type"`
	Text        json.RawMessage `json:"text"`
	Thinking    json.RawMessage `json:"thinking"`
	Input       json.RawMessage `json:"input"`
	PartialJSON json.RawMessage `json:"partial_json"`
}

type nativeStreamEvent struct {
	Type         string          `json:"type"`
	Message      json.RawMessage `json:"message"`
	Index        json.RawMessage `json:"index"`
	ContentBlock json.RawMessage `json:"content_block"`
	Delta        json.RawMessage `json:"delta"`
	Usage        json.RawMessage `json:"usage"`
	Error        json.RawMessage `json:"error"`
}

type nativeUsage struct {
	Usage
	// These fields shadow the embedded counters so omitted values remain distinct from zero.
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
}
