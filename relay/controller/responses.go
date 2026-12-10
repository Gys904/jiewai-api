package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
)

type responsesRequest struct {
	Model            string `json:"model"`
	Stream           bool   `json:"stream"`
	Instructions     string `json:"instructions"`
	MaxOutputTokens  int    `json:"max_output_tokens"`
	PreviousResponse string `json:"previous_response_id"`
	Background       bool   `json:"background"`
	fields           map[string]json.RawMessage
	items            []responsesInputItem
}

type responsesInputItem struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Content   json.RawMessage `json:"content"`
	Arguments string          `json:"arguments"`
	Output    json.RawMessage `json:"output"`
}

func readResponsesRequest(c *gin.Context) (*responsesRequest, error) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return nil, err
	}
	var request responsesRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	if strings.TrimSpace(request.Model) == "" {
		return nil, errors.New("model is required")
	}
	if request.MaxOutputTokens < 0 || request.MaxOutputTokens > math.MaxInt32/2 {
		return nil, errors.New("max_output_tokens is invalid")
	}
	if err := json.Unmarshal(body, &request.fields); err != nil {
		return nil, err
	}
	for key := range request.fields {
		switch lower := strings.ToLower(key); lower {
		case "model", "stream", "instructions", "max_output_tokens", "previous_response_id", "conversation", "background", "prompt", "input", "tools", "store":
			if key != lower {
				return nil, errors.New("use canonical Responses request field names")
			}
		}
	}
	// The upstream credential is shared across gateway users. Only the supplied history should be read.
	if request.PreviousResponse != "" || request.Background || responseFieldSet(request.fields["conversation"]) || responseFieldSet(request.fields["prompt"]) {
		return nil, errors.New("send conversation history and instructions in the request; stored resources and background responses are unavailable")
	}
	if input := bytes.TrimSpace(request.fields["input"]); len(input) > 0 && input[0] == '[' {
		if err := json.Unmarshal(input, &request.items); err != nil {
			return nil, err
		}
		for _, item := range request.items {
			if strings.EqualFold(item.Type, "item_reference") || (item.Type == "" && item.ID != "") {
				return nil, errors.New("send the full input item instead of a stored item reference")
			}
			for _, content := range []json.RawMessage{item.Content, item.Output} {
				var parts []struct {
					FileID string `json:"file_id"`
				}
				if json.Unmarshal(content, &parts) == nil {
					for _, part := range parts {
						if part.FileID != "" {
							return nil, errors.New("send file content or a URL instead of an upstream file ID")
						}
					}
				}
			}
		}
	}
	if responseFieldSet(request.fields["tools"]) {
		var tools []struct {
			Type      string          `json:"type"`
			Container json.RawMessage `json:"container"`
			ImageMask struct {
				FileID string `json:"file_id"`
			} `json:"input_image_mask"`
		}
		if err := json.Unmarshal(request.fields["tools"], &tools); err != nil {
			return nil, err
		}
		for _, tool := range tools {
			switch strings.ToLower(tool.Type) {
			case "file_search":
				return nil, errors.New("tool references to upstream vector stores are unavailable")
			case "code_interpreter":
				if responseFieldSet(tool.Container) {
					var container struct {
						FileIDs []string `json:"file_ids"`
					}
					if json.Unmarshal(tool.Container, &container) != nil || len(container.FileIDs) > 0 {
						return nil, errors.New("use a new container without upstream file IDs")
					}
				}
			case "image_generation":
				if tool.ImageMask.FileID != "" {
					return nil, errors.New("send an image mask URL instead of an upstream file ID")
				}
			}
		}
	}
	return &request, nil
}

func responseFieldSet(value json.RawMessage) bool {
	value = bytes.TrimSpace(value)
	return len(value) > 0 && !bytes.Equal(value, []byte("null"))
}

func (request *responsesRequest) upstreamBody(meta *meta.Meta, filteredBody []byte) ([]byte, error) {
	fields := make(map[string]json.RawMessage, len(request.fields)+1)
	if filteredBody != nil {
		if err := json.Unmarshal(filteredBody, &fields); err != nil {
			return nil, err
		}
	} else {
		for key, value := range request.fields {
			fields[key] = value
		}
	}
	fields["model"], _ = json.Marshal(meta.ActualModelName)
	fields["store"] = json.RawMessage("false")
	if meta.ForcedSystemPrompt != "" {
		fields["instructions"], _ = json.Marshal(meta.ForcedSystemPrompt)
	}
	return json.Marshal(fields)
}

func (request *responsesRequest) promptTokens(meta *meta.Meta) int {
	var text strings.Builder
	instructions := request.Instructions
	if meta.ForcedSystemPrompt != "" {
		instructions = meta.ForcedSystemPrompt
	}
	text.WriteString(instructions)
	var input string
	if json.Unmarshal(request.fields["input"], &input) == nil {
		text.WriteString(input)
	} else {
		for _, item := range request.items {
			text.WriteString(item.Arguments)
			for _, content := range []json.RawMessage{item.Content, item.Output} {
				var value string
				if json.Unmarshal(content, &value) == nil {
					text.WriteString(value)
					continue
				}
				var parts []struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(content, &parts) == nil {
					for _, part := range parts {
						text.WriteString(part.Text)
					}
				}
			}
		}
	}
	text.Write(request.fields["tools"])
	return openai.CountTokenText(text.String(), meta.ActualModelName)
}
