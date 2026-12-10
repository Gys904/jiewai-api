package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/ctxkey"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func readNativeTextRequest(c *gin.Context, meta *meta.Meta) (*model.GeneralOpenAIRequest, map[string]any, error) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return nil, nil, err
	}
	// Keep provider fields and number precision. The decoded object is also the one
	// forwarded upstream, so shadowed JSON members cannot change what was validated.
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var fields map[string]any
	if decoder.Decode(&fields) != nil || fields == nil || len(bytes.TrimSpace(body[decoder.InputOffset():])) != 0 {
		return nil, nil, errors.New("expected a single JSON request object")
	}
	request := &model.GeneralOpenAIRequest{Model: c.GetString(ctxkey.RequestModel)}
	if meta.Mode == relaymode.AnthropicMessages {
		err = readMessagesFields(fields, request, meta)
	} else {
		_, request.Stream, _ = relaymode.ParseGeminiPath(c.Request.URL.Path)
		err = readGeminiFields(fields, request, meta)
	}
	return request, fields, err
}

func readMessagesFields(fields map[string]any, request *model.GeneralOpenAIRequest, meta *meta.Meta) error {
	for key, value := range fields {
		lower := strings.ToLower(key)
		switch lower {
		case "model", "messages", "max_tokens", "stream", "system", "speed", "service_tier", "tools":
			if key != lower {
				return errors.New("use canonical Messages request field names")
			}
		case "container", "thread", "mcp_servers", "billing_policy":
			// The channel credential is shared across gateway users.
			if value != nil {
				return fmt.Errorf("%s is unavailable on this endpoint", lower)
			}
		}
	}
	if modelName, _ := fields["model"].(string); strings.TrimSpace(modelName) == "" || modelName != request.Model {
		return errors.New("model is required")
	}
	if messages, _ := fields["messages"].([]any); len(messages) == 0 {
		return errors.New("messages are required")
	}
	if stream := fields["stream"]; stream != nil {
		var ok bool
		if request.Stream, ok = stream.(bool); !ok {
			return errors.New("stream must be a boolean")
		}
	}
	maxTokens, err := nativeTokenLimit(fields["max_tokens"], "max_tokens")
	if err != nil || maxTokens == 0 {
		return errors.New("max_tokens must be a positive integer within the supported range")
	}
	request.MaxTokens = maxTokens
	// Claude service_tier governs capacity. Its Fast request field is speed.
	if tier := fields["service_tier"]; tier != nil && tier != "auto" && tier != "standard_only" {
		return errors.New("service_tier must be auto or standard_only")
	}
	if speed := fields["speed"]; speed != nil {
		value, _ := speed.(string)
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "fast":
			meta.FastRequested = true
			meta.OutboundFast = meta.Config.AllowFast
			if meta.OutboundFast {
				fields["speed"] = "fast"
			} else {
				delete(fields, "speed")
			}
		case "standard":
			fields["speed"] = "standard"
		default:
			return errors.New("speed must be standard or fast")
		}
	}
	if meta.ForcedSystemPrompt != "" {
		fields["system"] = meta.ForcedSystemPrompt
	}
	return nil
}

func readGeminiFields(fields map[string]any, request *model.GeneralOpenAIRequest, meta *meta.Meta) error {
	for key, value := range fields {
		switch nativeFieldName(key) {
		case "model", "stream":
			delete(fields, key) // The URL selects both.
		case "cachedcontent":
			if value != nil && value != "" {
				return errors.New("send the content in the request instead of an upstream cache reference")
			}
		case "contents", "tools":
			if key != "contents" && key != "tools" {
				return errors.New("use canonical contents and tools field names")
			}
		case "systeminstruction":
			if meta.ForcedSystemPrompt != "" {
				delete(fields, key)
			}
		}
	}
	if contents, _ := fields["contents"].([]any); len(contents) == 0 {
		return errors.New("contents are required")
	}
	if tools, _ := fields["tools"].([]any); len(tools) > 0 {
		for _, item := range tools {
			tool, _ := item.(map[string]any)
			for key := range tool {
				switch nativeFieldName(key) {
				case "filesearch", "retrieval":
					return errors.New("tools referencing upstream data stores are unavailable")
				}
			}
		}
	}
	if meta.ForcedSystemPrompt != "" {
		fields["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": meta.ForcedSystemPrompt}}}
	}
	generation, err := nativeField(fields, "generationconfig")
	if err != nil || generation == nil {
		return err
	}
	cfg, ok := generation.(map[string]any)
	if !ok {
		return errors.New("generationConfig must be an object")
	}
	maxOutput, err := nativeField(cfg, "maxoutputtokens")
	if err != nil {
		return err
	}
	request.MaxTokens, err = nativeTokenLimit(maxOutput, "maxOutputTokens")
	if err != nil {
		return err
	}
	candidateCount, err := nativeField(cfg, "candidatecount")
	if err != nil {
		return err
	}
	count, err := nativeTokenLimit(candidateCount, "candidateCount")
	if err != nil {
		return err
	}
	if count > 1 {
		if request.MaxTokens > (math.MaxInt32/2)/count {
			return errors.New("combined candidate output limit is too large")
		}
		request.MaxTokens *= count
	}
	return nil
}

func nativeFieldName(key string) string {
	return strings.ToLower(strings.ReplaceAll(key, "_", ""))
}

func nativeField(fields map[string]any, name string) (any, error) {
	var found bool
	var value any
	for key, field := range fields {
		if nativeFieldName(key) == name {
			if found {
				return nil, fmt.Errorf("ambiguous request field %s", key)
			}
			found, value = true, field
		}
	}
	return value, nil
}

func nativeTokenLimit(value any, name string) (int, error) {
	if value == nil {
		return 0, nil
	}
	if number, ok := value.(json.Number); ok {
		if count, err := number.Int64(); err == nil && count >= 0 && count <= math.MaxInt32/2 {
			return int(count), nil
		}
	}
	return 0, fmt.Errorf("%s is invalid", name)
}

func nativePromptTokens(fields map[string]any, meta *meta.Meta) (int, error) {
	var text strings.Builder
	for key, value := range fields {
		switch nativeFieldName(key) {
		case "messages", "contents", "system", "systeminstruction":
			if err := collectNativePrompt(&text, value, meta.Mode); err != nil {
				return 0, err
			}
		case "tools":
			encoded, _ := json.Marshal(value)
			text.Write(encoded)
			text.WriteByte('\n')
		}
	}
	return openai.CountTokenText(text.String(), meta.ActualModelName), nil
}

func collectNativePrompt(text *strings.Builder, value any, mode int) error {
	switch value := value.(type) {
	case string:
		text.WriteString(value)
		text.WriteByte('\n')
	case []any:
		for _, part := range value {
			if err := collectNativePrompt(text, part, mode); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, part := range value {
			switch nativeFieldName(key) {
			case "fileid":
				if mode == relaymode.AnthropicMessages && part != nil && part != "" {
					return errors.New("send file content instead of an upstream file ID")
				}
			case "filedata":
				if mode == relaymode.GeminiGenerateContent && part != nil {
					return errors.New("send inline media instead of an upstream file URI")
				}
			case "data", "inlinedata", "signature", "thoughtsignature":
				// The input estimate counts text, not encoded media or signatures.
			case "args", "input", "response":
				// Function payloads are opaque to the upstream resource APIs.
				encoded, _ := json.Marshal(part)
				text.Write(encoded)
				text.WriteByte('\n')
			default:
				if err := collectNativePrompt(text, part, mode); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
