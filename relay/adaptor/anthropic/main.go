package anthropic

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/helper"
	"jiewai-api/common/image"
	"jiewai-api/common/render"
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
)

func stopReasonClaude2OpenAI(reason *string) string {
	if reason == nil {
		return ""
	}
	switch *reason {
	case "end_turn":
		return "stop"
	case "stop_sequence":
		return "stop"
	case "max_tokens":
		return "length"
	case "tool_use":
		return "tool_calls"
	default:
		return *reason
	}
}

func ConvertRequest(textRequest model.GeneralOpenAIRequest) *Request {
	claudeTools := make([]Tool, 0, len(textRequest.Tools))

	for _, tool := range textRequest.Tools {
		if params, ok := tool.Function.Parameters.(map[string]any); ok {
			claudeTools = append(claudeTools, Tool{
				Name:        tool.Function.Name,
				Description: tool.Function.Description,
				InputSchema: InputSchema{
					Type:       params["type"].(string),
					Properties: params["properties"],
					Required:   params["required"],
				},
			})
		}
	}

	claudeRequest := Request{
		Model:       textRequest.Model,
		MaxTokens:   textRequest.MaxTokens,
		Temperature: textRequest.Temperature,
		TopP:        textRequest.TopP,
		TopK:        textRequest.TopK,
		Stream:      textRequest.Stream,
		Tools:       claudeTools,
	}
	if len(claudeTools) > 0 {
		claudeToolChoice := struct {
			Type string `json:"type"`
			Name string `json:"name,omitempty"`
		}{Type: "auto"} // default value https://docs.anthropic.com/en/docs/build-with-claude/tool-use#controlling-claudes-output
		if choice, ok := textRequest.ToolChoice.(map[string]any); ok {
			if function, ok := choice["function"].(map[string]any); ok {
				claudeToolChoice.Type = "tool"
				claudeToolChoice.Name = function["name"].(string)
			}
		} else if toolChoiceType, ok := textRequest.ToolChoice.(string); ok {
			if toolChoiceType == "any" {
				claudeToolChoice.Type = toolChoiceType
			}
		}
		claudeRequest.ToolChoice = claudeToolChoice
	}
	if claudeRequest.MaxTokens == 0 {
		claudeRequest.MaxTokens = 4096
	}
	// legacy model name mapping
	if claudeRequest.Model == "claude-instant-1" {
		claudeRequest.Model = "claude-instant-1.1"
	} else if claudeRequest.Model == "claude-2" {
		claudeRequest.Model = "claude-2.1"
	}
	for _, message := range textRequest.Messages {
		if message.Role == "system" && claudeRequest.System == "" {
			claudeRequest.System = message.StringContent()
			continue
		}
		if message.Role == "tool" {
			result := Content{Type: "tool_result", ToolUseId: message.ToolCallId}
			if text, ok := message.Content.(string); ok {
				result.Content = text
			} else if parts := convertMessageContent(message); len(parts) > 0 {
				result.Content = parts
			}
			// Parallel tool results belong to the same user turn.
			if n := len(claudeRequest.Messages); n > 0 {
				previous := &claudeRequest.Messages[n-1]
				if previous.Role == "user" && len(previous.Content) > 0 && previous.Content[0].Type == "tool_result" {
					previous.Content = append(previous.Content, result)
					continue
				}
			}
			claudeRequest.Messages = append(claudeRequest.Messages, Message{Role: "user", Content: []Content{result}})
			continue
		}
		contents := convertMessageContent(message)
		for _, call := range message.ToolCalls {
			contents = append(contents, Content{
				Type:  "tool_use",
				Id:    call.Id,
				Name:  call.Function.Name,
				Input: toolUseInput(call.Function.Arguments),
			})
		}
		claudeRequest.Messages = append(claudeRequest.Messages, Message{Role: message.Role, Content: contents})
	}
	return &claudeRequest
}

func convertMessageContent(message model.Message) []Content {
	var contents []Content
	for _, part := range message.ParseContent() {
		switch part.Type {
		case model.ContentTypeText:
			if part.Text != "" {
				contents = append(contents, Content{Type: "text", Text: part.Text})
			}
		case model.ContentTypeImageURL:
			mimeType, data, _ := image.GetImageFromUrl(part.ImageURL.Url)
			contents = append(contents, Content{Type: "image", Source: &ImageSource{
				Type:      "base64",
				MediaType: mimeType,
				Data:      data,
			}})
		}
	}
	return contents
}

func toolUseInput(arguments any) any {
	switch args := arguments.(type) {
	case string:
		input := json.RawMessage(strings.TrimSpace(args))
		if len(input) > 0 && input[0] == '{' && json.Valid(input) {
			return input
		}
	case map[string]any:
		if args != nil {
			return args
		}
	}
	return json.RawMessage("{}")
}

// StreamResponseClaude2OpenAI converts one Anthropic event. Callers with stream
// state can map Index to a tool call's position before converting tool events.
func StreamResponseClaude2OpenAI(claudeResponse *StreamResponse) (*openai.ChatCompletionsStreamResponse, *Response) {
	var meta *Response
	var choice openai.ChatCompletionsStreamResponseChoice
	choice.Delta.Role = "assistant"
	index := claudeResponse.Index

	switch claudeResponse.Type {
	case "message_start":
		return nil, claudeResponse.Message
	case "content_block_start":
		block := claudeResponse.ContentBlock
		if block == nil {
			return nil, nil
		}
		switch block.Type {
		case "text":
			if block.Text == "" {
				return nil, nil
			}
			choice.Delta.Content = block.Text
		case "tool_use":
			choice.Delta.ToolCalls = []model.Tool{{
				Index: &index,
				Id:    block.Id,
				Type:  "function",
				Function: model.Function{
					Name:      block.Name,
					Arguments: "",
				},
			}}
		default:
			return nil, nil
		}
	case "content_block_delta":
		delta := claudeResponse.Delta
		if delta == nil {
			return nil, nil
		}
		switch delta.Type {
		case "text_delta":
			choice.Delta.Content = delta.Text
		case "input_json_delta":
			choice.Delta.ToolCalls = []model.Tool{{
				Index:    &index,
				Function: model.Function{Arguments: delta.PartialJson},
			}}
		default:
			return nil, nil
		}
	case "message_delta":
		if claudeResponse.Usage != nil {
			meta = &Response{Usage: *claudeResponse.Usage}
		}
		if claudeResponse.Delta != nil {
			if reason := stopReasonClaude2OpenAI(claudeResponse.Delta.StopReason); reason != "" && reason != "null" {
				choice.FinishReason = &reason
			}
		}
	default:
		return nil, nil
	}
	return &openai.ChatCompletionsStreamResponse{
		Object:  "chat.completion.chunk",
		Choices: []openai.ChatCompletionsStreamResponseChoice{choice},
	}, meta
}

func ResponseClaude2OpenAI(claudeResponse *Response) *openai.TextResponse {
	var text strings.Builder
	var tools []model.Tool
	for _, block := range claudeResponse.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			args, _ := json.Marshal(block.Input)
			tools = append(tools, model.Tool{
				Id:   block.Id,
				Type: "function",
				Function: model.Function{
					Name:      block.Name,
					Arguments: string(args),
				},
			})
		}
	}
	var content any = text.String()
	if text.Len() == 0 && len(tools) > 0 {
		content = json.RawMessage("null")
	}
	choice := openai.TextResponseChoice{
		Index: 0,
		Message: model.Message{
			Role:      "assistant",
			Content:   content,
			ToolCalls: tools,
		},
		FinishReason: stopReasonClaude2OpenAI(claudeResponse.StopReason),
	}
	fullTextResponse := openai.TextResponse{
		Id:      fmt.Sprintf("chatcmpl-%s", claudeResponse.Id),
		Model:   claudeResponse.Model,
		Object:  "chat.completion",
		Created: helper.GetTimestamp(),
		Choices: []openai.TextResponseChoice{choice},
	}
	return &fullTextResponse
}

func StreamHandler(c *gin.Context, resp *http.Response, promptTokens int) (*model.ErrorWithStatusCode, *model.Usage) {
	streamErr, usage := readClaudeStream(c, resp.Body, promptTokens)
	closeErr := resp.Body.Close()
	if streamErr != nil {
		return streamErr, nil
	}
	if closeErr != nil {
		return openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway), nil
	}
	if !c.Writer.Written() {
		common.SetEventStreamHeaders(c)
	}
	render.Done(c)
	return nil, usage
}

type streamedTool struct {
	index        int
	hasArguments bool
}

func readClaudeStream(c *gin.Context, body io.Reader, promptTokens int) (*model.ErrorWithStatusCode, *model.Usage) {
	created := helper.GetTimestamp()
	scanner := adaptor.NewStreamScanner(body)
	var totals claudeUsageTotals
	var modelName, id string
	messageStopped := false
	// Native indices count all content blocks, while OpenAI counts only tool calls.
	tools := make(map[int]*streamedTool)
	nextToolIndex := 0

stream:
	for scanner.Scan() {
		data, ok := adaptor.StreamData(scanner.Text())
		if !ok || strings.TrimSpace(data) == "" {
			continue
		}

		var event meteredStreamResponse
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return openai.ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway), nil
		}

		switch event.Type {
		case "":
			return openai.ErrorWrapper(fmt.Errorf("Anthropic stream event has no type"), "invalid_stream_event", http.StatusBadGateway), nil
		case "error":
			return claudeStreamError(event.Error), nil
		case "message_stop":
			messageStopped = true
			break stream
		case "message_start":
			if event.Message != nil {
				id = "chatcmpl-" + event.Message.Id
				modelName = event.Message.Model
				totals.merge(event.Message.Usage)
			}
		case "message_delta":
			totals.merge(event.Usage)
		case "content_block_start":
			if event.ContentBlock != nil && event.ContentBlock.Type == "tool_use" {
				tools[event.Index] = &streamedTool{index: nextToolIndex}
				event.Index = nextToolIndex
				nextToolIndex++
			}
		case "content_block_delta":
			if event.Delta != nil && event.Delta.Type == "input_json_delta" {
				tool := tools[event.Index]
				if tool == nil {
					continue
				}
				event.Index = tool.index
				tool.hasArguments = tool.hasArguments || event.Delta.PartialJson != ""
			}
		case "content_block_stop":
			tool := tools[event.Index]
			if tool == nil {
				continue
			}
			delete(tools, event.Index)
			if tool.hasArguments {
				continue
			}
			// The tool's initial input object is empty when no JSON fragments arrive.
			event.Type = "content_block_delta"
			event.Index = tool.index
			event.Delta = &Delta{Type: "input_json_delta", PartialJson: "{}"}
		}

		response, _ := StreamResponseClaude2OpenAI(&event.StreamResponse)
		if response == nil || (event.Type == "message_delta" && response.Choices[0].FinishReason == nil) {
			continue
		}

		response.Id = id
		response.Model = modelName
		response.Created = created
		if !c.Writer.Written() {
			common.SetEventStreamHeaders(c)
		}
		if err := render.ObjectData(c, response); err != nil {
			return openai.ErrorWrapper(err, "encode_stream_chunk_failed", http.StatusInternalServerError), nil
		}
	}

	if err := scanner.Err(); err != nil {
		return openai.ErrorWrapper(err, "read_stream_failed", http.StatusBadGateway), nil
	}
	if !messageStopped {
		return openai.ErrorWrapper(fmt.Errorf("Anthropic stream ended before message_stop: %w", io.ErrUnexpectedEOF), "incomplete_stream", http.StatusBadGateway), nil
	}
	if len(tools) > 0 {
		return openai.ErrorWrapper(fmt.Errorf("Anthropic stream stopped before a tool block finished"), "incomplete_stream", http.StatusBadGateway), nil
	}
	usage := totals.billingUsage(promptTokens)
	usage.RequestIncomplete = id == ""
	return nil, usage
}

func claudeStreamError(upstream Error) *model.ErrorWithStatusCode {
	return claudeError(upstream, "upstream_stream_error", "Anthropic returned a stream error")
}

func claudeError(upstream Error, fallbackType, fallbackMessage string) *model.ErrorWithStatusCode {
	if upstream.Type == "" {
		upstream.Type = fallbackType
	}
	if upstream.Message == "" {
		upstream.Message = fallbackMessage
	}
	return &model.ErrorWithStatusCode{
		Error: model.Error{
			Message: upstream.Message,
			Type:    upstream.Type,
			Code:    upstream.Type,
		},
		StatusCode: http.StatusBadGateway,
	}
}

func Handler(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.ErrorWithStatusCode, *model.Usage) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}
	var claudeResponse meteredResponse
	err = json.Unmarshal(responseBody, &claudeResponse)
	if err != nil {
		return openai.ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusInternalServerError), nil
	}
	if claudeResponse.Error.Type != "" {
		return &model.ErrorWithStatusCode{
			Error: model.Error{
				Message: claudeResponse.Error.Message,
				Type:    claudeResponse.Error.Type,
				Param:   "",
				Code:    claudeResponse.Error.Type,
			},
			StatusCode: resp.StatusCode,
		}, nil
	}
	fullTextResponse := ResponseClaude2OpenAI(&claudeResponse.Response)
	fullTextResponse.Model = modelName
	var totals claudeUsageTotals
	totals.merge(claudeResponse.Usage)
	usage := totals.billingUsage(promptTokens)
	usage.RequestIncomplete = claudeResponse.StopReason == nil || *claudeResponse.StopReason == ""
	fullTextResponse.Usage = *usage
	jsonResponse, err := json.Marshal(fullTextResponse)
	if err != nil {
		return openai.ErrorWrapper(err, "marshal_response_body_failed", http.StatusInternalServerError), nil
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(jsonResponse); err != nil {
		return openai.ErrorWrapper(err, "write_response_body_failed", http.StatusInternalServerError), nil
	}
	return nil, usage
}

func handleNativeMessage(c *gin.Context, resp *http.Response, meta *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	body, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	if closeErr != nil {
		return nil, openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway)
	}
	var message nativeMessage
	if err := json.Unmarshal(body, &message); err != nil {
		return nil, openai.ErrorWrapper(err, "invalid_anthropic_message", http.StatusBadGateway)
	}
	if message.Type == "error" || message.Error != nil {
		var upstream Error
		if message.Error != nil {
			upstream = *message.Error
		}
		return nil, claudeError(upstream, "upstream_error", "Anthropic returned an error response")
	}
	if message.Type != "message" || strings.TrimSpace(message.Id) == "" ||
		message.Content == nil || !message.validContent() || strings.TrimSpace(message.StopReason) == "" {
		return nil, openai.ErrorWrapper(fmt.Errorf("Anthropic did not return a complete message"), "invalid_anthropic_message", http.StatusBadGateway)
	}
	var totals claudeUsageTotals
	if err := totals.mergeNative(message.Usage); err != nil {
		return nil, openai.ErrorWrapper(err, "invalid_anthropic_message", http.StatusBadGateway)
	}
	var output strings.Builder
	if totals.output == nil {
		for _, block := range message.Content {
			block.appendOutput(&output)
		}
	}
	usage, err := totals.relayUsage(meta, output.String())
	if err != nil {
		return nil, openai.ErrorWrapper(err, "invalid_anthropic_message", http.StatusBadGateway)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(body); err != nil {
		return nil, openai.ErrorWrapper(err, "write_response_body_failed", http.StatusBadGateway)
	}
	return usage, nil
}

func (m nativeMessage) validContent() bool {
	for _, block := range m.Content {
		if strings.TrimSpace(block.Type) == "" {
			return false
		}
	}
	return true
}

func handleNativeStream(c *gin.Context, resp *http.Response, meta *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	state := nativeStreamState{openBlocks: make(map[int]struct{})}
	stop, respErr := state.relay(c, resp.Body)
	closeErr := resp.Body.Close()
	if respErr != nil {
		return nil, respErr
	}
	if closeErr != nil {
		return nil, openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway)
	}
	usage, err := state.usage.relayUsage(meta, state.output.String())
	if err != nil {
		return nil, openai.ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway)
	}
	if err := adaptor.WriteStreamFrame(c, stop); err != nil {
		return nil, openai.ErrorWrapper(err, "stream_write_failed", http.StatusBadGateway)
	}
	return usage, nil
}

type nativeStreamState struct {
	started    bool
	openBlocks map[int]struct{}
	usage      claudeUsageTotals
	output     strings.Builder
}

// relay writes validated frames and returns the terminal frame so the caller
// can check the body close and finalize usage before forwarding it.
func (s *nativeStreamState) relay(c *gin.Context, body io.Reader) (string, *model.ErrorWithStatusCode) {
	scanner := adaptor.NewStreamFrameScanner(body)
	var beforeStart strings.Builder
	for scanner.Scan() {
		frame := scanner.Text()
		data := adaptor.StreamFrameData(frame)
		name := nativeEventName(frame)
		hasData := strings.TrimSpace(data) != ""
		var event nativeStreamEvent
		if hasData {
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				return "", openai.ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway)
			}
		}
		if event.Type == "error" || name == "error" {
			// The controller renders a native error once, in JSON or SSE according to commitment.
			var upstream Error
			if err := json.Unmarshal(event.Error, &upstream); err != nil {
				upstream = Error{}
			}
			return "", claudeStreamError(upstream)
		}
		if hasData && (strings.TrimSpace(event.Type) == "" || (name != "" && name != event.Type)) {
			return "", openai.ErrorWrapper(fmt.Errorf("invalid Anthropic stream event type"), "invalid_stream_event", http.StatusBadGateway)
		}
		if event.Type == "message_stop" {
			if err := scanner.Err(); err != nil {
				return "", openai.ErrorWrapper(err, "read_stream_failed", http.StatusBadGateway)
			}
			if !s.started || len(s.openBlocks) != 0 {
				return "", openai.ErrorWrapper(fmt.Errorf("Anthropic stream stopped without a complete message"), "incomplete_stream", http.StatusBadGateway)
			}
			return frame, nil
		}
		if err := s.apply(event); err != nil {
			return "", openai.ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway)
		}
		if !s.started {
			// Preserve leading keepalives without committing the response before a usable message.
			if beforeStart.Len()+len(frame) > 8<<20 {
				return "", openai.ErrorWrapper(fmt.Errorf("Anthropic stream prelude is too large"), "invalid_stream_event", http.StatusBadGateway)
			}
			beforeStart.WriteString(frame)
			continue
		}
		if beforeStart.Len() > 0 {
			beforeStart.WriteString(frame)
			frame = beforeStart.String()
			beforeStart.Reset()
		}
		if err := adaptor.WriteStreamFrame(c, frame); err != nil {
			return "", openai.ErrorWrapper(err, "stream_write_failed", http.StatusBadGateway)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", openai.ErrorWrapper(err, "read_stream_failed", http.StatusBadGateway)
	}
	return "", openai.ErrorWrapper(fmt.Errorf("Anthropic stream ended before message_stop: %w", io.ErrUnexpectedEOF), "incomplete_stream", http.StatusBadGateway)
}

func nativeEventName(frame string) string {
	var name string
	for frame != "" {
		var line string
		line, frame, _ = strings.Cut(frame, "\n")
		line = strings.TrimSuffix(line, "\r")
		if value, ok := strings.CutPrefix(line, "event:"); ok {
			name = strings.TrimPrefix(value, " ")
		} else if line == "event" {
			name = ""
		}
	}
	return name
}

func (s *nativeStreamState) apply(event nativeStreamEvent) error {
	switch event.Type {
	case "message_start":
		var message nativeMessage
		if s.started || json.Unmarshal(event.Message, &message) != nil || strings.TrimSpace(message.Id) == "" ||
			(message.Type != "" && message.Type != "message") || message.Error != nil || !message.validContent() {
			return fmt.Errorf("invalid Anthropic message_start")
		}
		if err := s.usage.mergeNative(message.Usage); err != nil {
			return err
		}
		s.started = true
		if s.usage.output == nil {
			for _, block := range message.Content {
				block.appendOutput(&s.output)
			}
		}
	case "message_delta":
		if !s.started {
			return fmt.Errorf("Anthropic message_delta preceded message_start")
		}
		if len(event.Usage) == 0 {
			return nil
		}
		var usage *nativeUsage
		if err := json.Unmarshal(event.Usage, &usage); err != nil {
			return err
		}
		if err := s.usage.mergeNative(usage); err != nil {
			return err
		}
		if s.usage.output != nil {
			s.output.Reset()
		}
	case "content_block_start", "content_block_delta", "content_block_stop":
		var index *int
		if !s.started || json.Unmarshal(event.Index, &index) != nil || index == nil || *index < 0 {
			return fmt.Errorf("invalid Anthropic content block index or missing message_start")
		}
		_, open := s.openBlocks[*index]
		payload := event.Delta
		if event.Type == "content_block_start" {
			if open {
				return fmt.Errorf("Anthropic content block %d started twice", *index)
			}
			payload = event.ContentBlock
			s.openBlocks[*index] = struct{}{}
		} else if !open {
			return fmt.Errorf("Anthropic %s preceded the start of block %d", event.Type, *index)
		} else if event.Type == "content_block_stop" {
			delete(s.openBlocks, *index)
			return nil
		}
		var block nativeContent
		if err := json.Unmarshal(payload, &block); err != nil {
			return err
		}
		if strings.TrimSpace(block.Type) == "" {
			return fmt.Errorf("Anthropic %s has no content type", event.Type)
		}
		if s.usage.output == nil {
			block.appendOutput(&s.output)
		}
	}
	return nil
}

// The response is forwarded verbatim. These fields are read only as a fallback
// for providers that omit reported output tokens.
func (block nativeContent) appendOutput(output *strings.Builder) {
	var text json.RawMessage
	switch block.Type {
	case "text", "text_delta":
		text = block.Text
	case "thinking", "thinking_delta":
		text = block.Thinking
	case "input_json_delta":
		text = block.PartialJSON
	case "tool_use", "server_tool_use":
		output.Write(block.Input)
		return
	}
	var value string
	if len(text) > 0 && json.Unmarshal(text, &value) == nil {
		output.WriteString(value)
	}
}

type claudeUsageTotals struct {
	input, output *int
	cache         model.CacheUsage
	speed         string
}

func (u *claudeUsageTotals) merge(latest *nativeUsage) {
	if latest == nil {
		return
	}
	// Reported counts are cumulative. Preserve explicit zero and reject a negative input.
	if latest.Input != nil && (u.input == nil || (*u.input >= 0 && (*latest.Input < 0 || *latest.Input > *u.input))) {
		u.input = latest.Input
	}
	if latest.Output != nil && (u.output == nil || *latest.Output > *u.output) {
		u.output = latest.Output
	}
	latest.mergeCache(&u.cache)
	if latest.Speed != "" {
		u.speed = string(latest.Speed)
	}
}

func (u *claudeUsageTotals) mergeNative(latest *nativeUsage) error {
	if latest != nil && ((latest.Input != nil && *latest.Input < 0) || (latest.Output != nil && *latest.Output < 0)) {
		return fmt.Errorf("Anthropic returned a negative token count")
	}
	u.merge(latest)
	return nil
}

func (u *claudeUsageTotals) contextInput(promptEstimate int) *model.InputContext {
	context := &model.InputContext{IndependentCache: true}
	if u.input != nil {
		context.Tokens = int64(*u.input)
		if context.Tokens < 0 {
			return context
		}
	}

	estimated := u.input == nil
	counts := [...]*model.CacheTokenCount{u.cache.ReadTokens, u.cache.ShortWriteTokens, u.cache.LongWriteTokens}
	if total := u.cache.WriteTokens; total != nil {
		if *total >= 0 {
			// The aggregate already contains both TTLs, even if their details are inconsistent.
			counts[1], counts[2] = total, nil
		} else if counts[1] == nil && counts[2] == nil {
			estimated = true
		}
	}
	for _, count := range counts {
		if count == nil {
			continue
		}
		if *count < 0 {
			estimated = true
			continue
		}
		if int64(*count) > math.MaxInt64-context.Tokens {
			context.Tokens = -1
			return context
		}
		context.Tokens += int64(*count)
	}
	if estimated {
		if promptEstimate < 0 {
			context.Tokens = -1
			return context
		}
		// The request estimate covers the whole prompt. Reported counts provide a lower bound.
		if int64(promptEstimate) > context.Tokens {
			context.Tokens = int64(promptEstimate)
		}
		context.Estimated = true
		context.MissingPrompt = u.input == nil
	}
	return context
}

func (u *claudeUsageTotals) billingUsage(promptEstimate int) *model.Usage {
	usage := &model.Usage{Cache: &u.cache, ServiceTier: u.speed, ContextInput: u.contextInput(promptEstimate)}
	if u.input != nil {
		usage.PromptTokens = *u.input
	}
	if u.output != nil {
		usage.CompletionTokens = *u.output
	}
	if usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 && usage.PromptTokens <= math.MaxInt-usage.CompletionTokens {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage
}

func (u *claudeUsageTotals) relayUsage(meta *meta.Meta, output string) (*model.Usage, error) {
	usage := u.billingUsage(meta.PromptTokens)
	usage.Estimated = u.input == nil || u.output == nil
	if u.input == nil {
		usage.PromptTokens = meta.PromptTokens
	}
	if u.output == nil && output != "" {
		usage.CompletionTokens = openai.CountTokenText(output, meta.ActualModelName)
	}
	if usage.PromptTokens > math.MaxInt-usage.CompletionTokens {
		return nil, fmt.Errorf("Anthropic total token count exceeds the supported range")
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	return usage, nil
}
