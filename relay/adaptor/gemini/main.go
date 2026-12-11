package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/image"
	"jiewai-api/common/random"
	channelhelper "jiewai-api/relay/adaptor"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
)

// https://ai.google.dev/docs/gemini_api_overview?hl=zh-cn

const (
	VisionMaxImageNum = 16
)

var mimeTypeMap = map[string]string{
	"json_object": "application/json",
	"text":        "text/plain",
}

// Setting safety to the lowest possible values since Gemini is already powerless enough
func ConvertRequest(textRequest model.GeneralOpenAIRequest) *ChatRequest {
	geminiRequest := ChatRequest{
		Contents: make([]ChatContent, 0, len(textRequest.Messages)),
		SafetySettings: []ChatSafetySettings{
			{
				Category:  "HARM_CATEGORY_HARASSMENT",
				Threshold: config.GeminiSafetySetting,
			},
			{
				Category:  "HARM_CATEGORY_HATE_SPEECH",
				Threshold: config.GeminiSafetySetting,
			},
			{
				Category:  "HARM_CATEGORY_SEXUALLY_EXPLICIT",
				Threshold: config.GeminiSafetySetting,
			},
			{
				Category:  "HARM_CATEGORY_DANGEROUS_CONTENT",
				Threshold: config.GeminiSafetySetting,
			},
			{
				Category:  "HARM_CATEGORY_CIVIC_INTEGRITY",
				Threshold: config.GeminiSafetySetting,
			},
		},
		GenerationConfig: ChatGenerationConfig{
			Temperature:     textRequest.Temperature,
			TopP:            textRequest.TopP,
			MaxOutputTokens: textRequest.MaxTokens,
		},
	}
	if textRequest.ResponseFormat != nil {
		if mimeType, ok := mimeTypeMap[textRequest.ResponseFormat.Type]; ok {
			geminiRequest.GenerationConfig.ResponseMimeType = mimeType
		}
		if textRequest.ResponseFormat.JsonSchema != nil {
			geminiRequest.GenerationConfig.ResponseSchema = textRequest.ResponseFormat.JsonSchema.Schema
			geminiRequest.GenerationConfig.ResponseMimeType = mimeTypeMap["json_object"]
		}
	}
	if textRequest.Tools != nil {
		functions := make([]model.Function, 0, len(textRequest.Tools))
		for _, tool := range textRequest.Tools {
			functions = append(functions, tool.Function)
		}
		geminiRequest.Tools = []ChatTools{
			{
				FunctionDeclarations: functions,
			},
		}
	} else if textRequest.Functions != nil {
		geminiRequest.Tools = []ChatTools{
			{
				FunctionDeclarations: textRequest.Functions,
			},
		}
	}
	type toolCallInfo struct {
		name  string
		order int
	}
	callsByID := make(map[string]toolCallInfo)
	shouldAddDummyModelMessage := false
	for i := 0; i < len(textRequest.Messages); i++ {
		message := textRequest.Messages[i]
		if message.Role == "tool" {
			// Gemini expects the results for parallel calls in a single user turn.
			content := ChatContent{Role: "user"}
			for ; i < len(textRequest.Messages) && textRequest.Messages[i].Role == "tool"; i++ {
				result := textRequest.Messages[i]
				name := callsByID[result.ToolCallId].name
				if name == "" && result.Name != nil {
					name = *result.Name
				}
				content.Parts = append(content.Parts, Part{FunctionResponse: &FunctionResponse{
					ID:       result.ToolCallId,
					Name:     name,
					Response: toolResult(result),
				}})
			}
			i--
			sort.SliceStable(content.Parts, func(i, j int) bool {
				left, leftKnown := callsByID[content.Parts[i].FunctionResponse.ID]
				right, rightKnown := callsByID[content.Parts[j].FunctionResponse.ID]
				if leftKnown != rightKnown {
					return leftKnown
				}
				return left.order < right.order
			})
			geminiRequest.Contents = append(geminiRequest.Contents, content)
			continue
		}

		content := ChatContent{Role: message.Role}
		imageNum := 0
		for _, part := range message.ParseContent() {
			if part.Type == model.ContentTypeText && (part.Text != "" || len(message.ToolCalls) == 0) {
				content.Parts = append(content.Parts, Part{Text: part.Text})
			} else if part.Type == model.ContentTypeImageURL {
				imageNum += 1
				if imageNum > VisionMaxImageNum {
					continue
				}
				mimeType, data, _ := image.GetImageFromUrl(part.ImageURL.Url)
				content.Parts = append(content.Parts, Part{
					InlineData: &InlineData{
						MimeType: mimeType,
						Data:     data,
					},
				})
			}
		}

		switch content.Role {
		case "assistant":
			content.Role = "model"
			for _, tool := range message.ToolCalls {
				args := tool.Function.Arguments
				if text, ok := args.(string); ok {
					if text = strings.TrimSpace(text); text == "" {
						args = nil
					} else {
						args = json.RawMessage(text)
					}
				}
				if tool.Id != "" {
					callsByID[tool.Id] = toolCallInfo{name: tool.Function.Name, order: len(callsByID)}
				}
				content.Parts = append(content.Parts, Part{FunctionCall: &FunctionCall{
					ID:           tool.Id,
					FunctionName: tool.Function.Name,
					Arguments:    args,
				}})
			}
		case "system":
			shouldAddDummyModelMessage = true
			if IsModelSupportSystemInstruction(textRequest.Model) {
				geminiRequest.SystemInstruction = &content
				geminiRequest.SystemInstruction.Role = ""
				continue
			}
			content.Role = "user"
		}

		geminiRequest.Contents = append(geminiRequest.Contents, content)

		// If a system message is the last message, we need to add a dummy model message to make gemini happy
		if shouldAddDummyModelMessage {
			geminiRequest.Contents = append(geminiRequest.Contents, ChatContent{
				Role: "model",
				Parts: []Part{
					{
						Text: "Okay",
					},
				},
			})
			shouldAddDummyModelMessage = false
		}
	}

	return &geminiRequest
}

func toolResult(message model.Message) any {
	if object, ok := message.Content.(map[string]any); ok && object != nil {
		return object
	}
	text := message.StringContent()
	raw := json.RawMessage(strings.TrimSpace(text))
	if json.Valid(raw) {
		if raw[0] == '{' {
			return raw
		}
		return map[string]any{"result": raw}
	}
	return map[string]any{"result": text}
}

func ConvertEmbeddingRequest(request model.GeneralOpenAIRequest) *BatchEmbeddingRequest {
	inputs := request.ParseInput()
	requests := make([]EmbeddingRequest, len(inputs))
	model := fmt.Sprintf("models/%s", request.Model)

	for i, input := range inputs {
		requests[i] = EmbeddingRequest{
			Model: model,
			Content: ChatContent{
				Parts: []Part{
					{
						Text: input,
					},
				},
			},
		}
	}

	return &BatchEmbeddingRequest{
		Requests: requests,
	}
}

type ChatResponse struct {
	Candidates     []ChatCandidate    `json:"candidates"`
	PromptFeedback ChatPromptFeedback `json:"promptFeedback"`
	UsageMetadata  ChatUsageMetadata  `json:"usageMetadata"`
	Error          *Error             `json:"error"`
}

type ChatCandidate struct {
	Content       ChatContent        `json:"content"`
	FinishReason  string             `json:"finishReason"`
	FinishMessage string             `json:"finishMessage"`
	Index         *int               `json:"index"`
	SafetyRatings []ChatSafetyRating `json:"safetyRatings"`
}

type ChatSafetyRating struct {
	Category    string `json:"category"`
	Probability string `json:"probability"`
}

type ChatPromptFeedback struct {
	BlockReason        string             `json:"blockReason"`
	BlockReasonMessage string             `json:"blockReasonMessage"`
	SafetyRatings      []ChatSafetyRating `json:"safetyRatings"`
}

type ChatUsageMetadata struct {
	PromptTokenCount        *int                   `json:"promptTokenCount"`
	CandidatesTokenCount    *int                   `json:"candidatesTokenCount"`
	ThoughtsTokenCount      *int                   `json:"thoughtsTokenCount"`
	ToolUsePromptTokenCount *int                   `json:"toolUsePromptTokenCount"`
	TotalTokenCount         *int                   `json:"totalTokenCount"`
	CachedContentTokenCount *model.CacheTokenCount `json:"cachedContentTokenCount"`
}

func (u *ChatUsageMetadata) update(latest ChatUsageMetadata) {
	if latest.PromptTokenCount != nil {
		u.PromptTokenCount = latest.PromptTokenCount
	}
	if latest.CandidatesTokenCount != nil {
		u.CandidatesTokenCount = latest.CandidatesTokenCount
	}
	if latest.ThoughtsTokenCount != nil {
		u.ThoughtsTokenCount = latest.ThoughtsTokenCount
	}
	if latest.ToolUsePromptTokenCount != nil {
		u.ToolUsePromptTokenCount = latest.ToolUsePromptTokenCount
	}
	if latest.TotalTokenCount != nil {
		u.TotalTokenCount = latest.TotalTokenCount
	}
	if latest.CachedContentTokenCount != nil {
		u.CachedContentTokenCount = latest.CachedContentTokenCount
	}
}

func checkedTokenSum(first, second int) int {
	if first < 0 || second < 0 || first > math.MaxInt-second {
		return -1
	}
	return first + second
}

func (u ChatUsageMetadata) toOpenAI(promptTokens int, modelName, output string) model.Usage {
	usage := model.Usage{Estimated: u.PromptTokenCount == nil}
	if u.PromptTokenCount != nil {
		promptTokens = *u.PromptTokenCount
	}
	toolTokens := 0
	if u.ToolUsePromptTokenCount != nil {
		toolTokens = *u.ToolUsePromptTokenCount
	}
	usage.PromptTokens = checkedTokenSum(promptTokens, toolTokens)
	contextEstimated := u.PromptTokenCount == nil && usage.PromptTokens >= 0
	usage.ContextInput = &model.InputContext{Tokens: int64(usage.PromptTokens), Estimated: contextEstimated, MissingPrompt: contextEstimated}

	thoughtTokens := 0
	if u.ThoughtsTokenCount != nil {
		thoughtTokens = *u.ThoughtsTokenCount
		usage.CompletionTokensDetails = &model.CompletionTokensDetails{ReasoningTokens: thoughtTokens}
	}
	if u.CandidatesTokenCount != nil {
		usage.CompletionTokens = checkedTokenSum(*u.CandidatesTokenCount, thoughtTokens)
		if u.PromptTokenCount == nil && toolTokens >= 0 && usage.CompletionTokens >= 0 &&
			u.TotalTokenCount != nil && *u.TotalTokenCount >= usage.CompletionTokens {
			usage.PromptTokens = *u.TotalTokenCount - usage.CompletionTokens
			usage.Estimated = false
			// Use the observed remainder when it can account for all known tool input.
			if usage.PromptTokens >= toolTokens {
				*usage.ContextInput = model.InputContext{Tokens: int64(usage.PromptTokens)}
			}
		}
	} else if known := checkedTokenSum(usage.PromptTokens, thoughtTokens); u.PromptTokenCount != nil &&
		u.TotalTokenCount != nil && known >= 0 && *u.TotalTokenCount >= known {
		usage.CompletionTokens = *u.TotalTokenCount - usage.PromptTokens
	} else {
		usage.Estimated = true
		usage.CompletionTokens = thoughtTokens
		if output != "" && thoughtTokens >= 0 {
			usage.CompletionTokens = checkedTokenSum(thoughtTokens, openai.CountTokenText(output, modelName))
		}
	}
	if u.TotalTokenCount != nil {
		usage.TotalTokens = *u.TotalTokenCount
	} else if total := checkedTokenSum(usage.PromptTokens, usage.CompletionTokens); total >= 0 {
		usage.TotalTokens = total
	}
	if cached := u.CachedContentTokenCount; cached != nil {
		// Tool-use prompts are included in billing input but are outside the cache subset.
		if u.PromptTokenCount == nil || int(*cached) > *u.PromptTokenCount {
			invalid := model.CacheTokenCount(-1)
			cached = &invalid
		}
		usage.Cache = &model.CacheUsage{ReadTokens: cached}
	}
	return usage
}

func decodeChatResponse(data []byte) (ChatResponse, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var response ChatResponse
	if err := decoder.Decode(&response); err != nil {
		return response, err
	}
	if len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 {
		return response, fmt.Errorf("unexpected data after Gemini response")
	}
	return response, nil
}

func geminiError(status int, code any, message string) *model.ErrorWithStatusCode {
	return &model.ErrorWithStatusCode{
		StatusCode: status,
		Error:      model.Error{Message: message, Type: "gemini_error", Code: code},
	}
}

func (g ChatResponse) responseError(status int) *model.ErrorWithStatusCode {
	if providerError := g.Error; providerError != nil {
		if providerError.Code >= 400 && providerError.Code <= 599 {
			status = providerError.Code
		} else if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		message := providerError.Message
		if message == "" {
			message = fmt.Sprintf("Gemini returned an upstream error (%s)", providerError.Status)
		}
		return geminiError(status, providerError.Code, message)
	}
	if status >= 400 {
		return geminiError(status, "bad_response_status_code", fmt.Sprintf("Gemini returned HTTP %d", status))
	}
	return nil
}

func (feedback ChatPromptFeedback) blocked() bool {
	return feedback.BlockReason != "" && feedback.BlockReason != "BLOCK_REASON_UNSPECIFIED"
}

func (g ChatResponse) upstreamError(status int) *model.ErrorWithStatusCode {
	if err := g.responseError(status); err != nil {
		return err
	}
	if feedback := g.PromptFeedback; feedback.blocked() {
		message := feedback.BlockReasonMessage
		if message == "" {
			message = "Gemini blocked the prompt: " + feedback.BlockReason
		}
		return geminiError(http.StatusBadRequest, feedback.BlockReason, message)
	}
	return nil
}

func (candidate ChatCandidate) choiceIndex(fallback int) int {
	if candidate.Index != nil {
		return *candidate.Index
	}
	return fallback
}

func (candidate ChatCandidate) message() (model.Message, error) {
	var text, reasoning strings.Builder
	message := model.Message{}
	for _, part := range candidate.Content.Parts {
		if part.Thought {
			reasoning.WriteString(part.Text)
		} else {
			text.WriteString(part.Text)
		}
		if call := part.FunctionCall; call != nil {
			args := []byte("{}")
			if call.Arguments != nil {
				var err error
				args, err = json.Marshal(call.Arguments)
				if err != nil {
					return message, err
				}
				if args[0] != '{' {
					return message, fmt.Errorf("Gemini function call %q arguments are not an object", call.FunctionName)
				}
			}
			if call.FunctionName == "" {
				return message, fmt.Errorf("Gemini returned a function call without a name")
			}
			id := call.ID
			if id == "" {
				id = "call_" + random.GetUUID()
			}
			message.ToolCalls = append(message.ToolCalls, model.Tool{
				Id: id, Type: "function", Function: model.Function{Name: call.FunctionName, Arguments: string(args)},
			})
		}
	}
	if text.Len() > 0 {
		message.Content = text.String()
	}
	if reasoning.Len() > 0 {
		message.ReasoningContent = reasoning.String()
	}
	return message, nil
}

func (candidate ChatCandidate) finishReason(hasTools bool) (string, *model.ErrorWithStatusCode) {
	switch candidate.FinishReason {
	case "", "FINISH_REASON_UNSPECIFIED":
		return "", nil
	case "STOP":
		if hasTools {
			return "tool_calls", nil
		}
		return "stop", nil
	case "MAX_TOKENS", "CONTINUATION":
		return "length", nil
	case "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "ESCALATION", "PUP_LIMITED_DISABLED":
		return "content_filter", nil
	default:
		message := "Gemini stopped generation: " + candidate.FinishReason
		if candidate.FinishMessage != "" {
			message += ": " + candidate.FinishMessage
		}
		return "", geminiError(http.StatusBadGateway, candidate.FinishReason, message)
	}
}

func collectOutput(output *strings.Builder, message model.Message) {
	output.WriteString(message.StringContent())
	for _, call := range message.ToolCalls {
		output.WriteString(call.Function.Name)
		if arguments, ok := call.Function.Arguments.(string); ok {
			output.WriteString(arguments)
		}
	}
}

type nativeGeneration struct {
	candidates map[int]string
	blocked    bool
	usage      ChatUsageMetadata
	output     strings.Builder
	thoughts   strings.Builder
}

func (g *nativeGeneration) update(response ChatResponse) *model.ErrorWithStatusCode {
	usage := response.UsageMetadata
	for _, count := range []*int{usage.PromptTokenCount, usage.CandidatesTokenCount, usage.ThoughtsTokenCount, usage.ToolUsePromptTokenCount, usage.TotalTokenCount} {
		if count != nil && *count < 0 {
			return geminiError(http.StatusBadGateway, "invalid_gemini_usage", "Gemini returned a negative token count")
		}
	}
	if response.PromptFeedback.blocked() {
		if len(g.candidates) != 0 {
			return geminiError(http.StatusBadGateway, "invalid_gemini_response", "Gemini blocked the prompt after returning candidates")
		}
		g.blocked = true
	}
	if g.blocked && len(response.Candidates) != 0 {
		return geminiError(http.StatusBadGateway, "invalid_gemini_response", "Gemini returned candidates for a blocked prompt")
	}
	g.usage.update(usage)
	if g.usage.CandidatesTokenCount != nil {
		g.output.Reset()
		g.thoughts.Reset()
	}

	seen := make(map[int]bool, len(response.Candidates))
	for i, candidate := range response.Candidates {
		index := candidate.choiceIndex(i)
		if index < 0 || seen[index] {
			return geminiError(http.StatusBadGateway, "invalid_gemini_candidate", fmt.Sprintf("Invalid Gemini candidate index %d", index))
		}
		seen[index] = true
		finish := strings.TrimSpace(candidate.FinishReason)
		if finish == "FINISH_REASON_UNSPECIFIED" {
			finish = ""
		}
		if previous := g.candidates[index]; previous != "" {
			if len(candidate.Content.Parts) > 0 || (finish != "" && finish != previous) {
				return geminiError(http.StatusBadGateway, "invalid_gemini_candidate", fmt.Sprintf("Gemini continued candidate %d after it finished", index))
			}
			continue
		}
		g.candidates[index] = finish
		if g.usage.CandidatesTokenCount != nil {
			continue
		}
		for _, part := range candidate.Content.Parts {
			if part.Thought {
				g.thoughts.WriteString(part.Text)
			} else {
				g.output.WriteString(part.Text)
			}
			if call := part.FunctionCall; call != nil {
				g.output.WriteString(call.FunctionName)
				if call.Arguments != nil {
					args, _ := json.Marshal(call.Arguments) // Arguments came from decoded JSON.
					g.output.Write(args)
				}
			}
		}
	}
	return nil
}

func (g *nativeGeneration) complete() bool {
	if len(g.candidates) == 0 {
		return g.blocked
	}
	for _, finish := range g.candidates {
		if finish == "" {
			return false
		}
	}
	return true
}

func (g *nativeGeneration) responseUsage(meta *meta.Meta) *model.Usage {
	if g.usage.ThoughtsTokenCount == nil {
		g.output.WriteString(g.thoughts.String())
	}
	usage := g.usage.toOpenAI(meta.PromptTokens, meta.ActualModelName, g.output.String())
	usage.RequestIncomplete = g.blocked
	return &usage
}

func decodeNativeChatResponse(data []byte, status int, decodeErrorCode string) (ChatResponse, *model.ErrorWithStatusCode) {
	data = bytes.TrimSpace(data)
	var response ChatResponse
	var err error
	if len(data) == 0 || data[0] != '{' {
		err = fmt.Errorf("expected a Gemini response object")
	} else {
		response, err = decodeChatResponse(data)
	}
	if err != nil {
		if upstreamErr := (ChatResponse{}).responseError(status); upstreamErr != nil {
			return response, upstreamErr
		}
		return response, openai.ErrorWrapper(err, decodeErrorCode, http.StatusBadGateway)
	}
	if upstreamErr := response.responseError(status); upstreamErr != nil {
		return response, upstreamErr
	}
	if status < 200 || status >= 300 {
		return response, geminiError(http.StatusBadGateway, "bad_response_status_code", fmt.Sprintf("Gemini returned HTTP %d", status))
	}
	return response, nil
}

func handleNativeGenerateContent(c *gin.Context, resp *http.Response, meta *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	body, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	if closeErr != nil {
		return nil, openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway)
	}
	response, failure := decodeNativeChatResponse(body, resp.StatusCode, "unmarshal_response_body_failed")
	if failure != nil {
		return nil, failure
	}
	generation := nativeGeneration{candidates: make(map[int]string)}
	if failure := generation.update(response); failure != nil {
		return nil, failure
	}
	if !generation.complete() {
		return nil, geminiError(http.StatusBadGateway, "incomplete_gemini_response", "Gemini returned no completed generation")
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(body); err != nil {
		return nil, openai.ErrorWrapper(err, "write_response_body_failed", http.StatusInternalServerError)
	}
	return generation.responseUsage(meta), nil
}

func streamNativeGenerateContent(c *gin.Context, resp *http.Response, meta *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	body := resp.Body
	defer func() {
		if body != nil {
			_ = body.Close()
		}
	}()

	scanner := channelhelper.NewStreamFrameScanner(body)
	generation := nativeGeneration{candidates: make(map[int]string)}
	var pending strings.Builder
	done := false
	for scanner.Scan() {
		frame := scanner.Text()
		data := strings.TrimSpace(channelhelper.StreamFrameData(frame))
		if done && data != "" {
			return nil, geminiError(http.StatusBadGateway, "invalid_gemini_stream_data", "Gemini sent data after [DONE]")
		}
		if isGeminiStreamError(frame) {
			// Preserve a structured upstream error when present.
			if response, err := decodeChatResponse([]byte(data)); err == nil && response.Error != nil {
				return nil, response.responseError(resp.StatusCode)
			}
			return nil, geminiError(http.StatusBadGateway, "upstream_stream_error", "Gemini returned a stream error")
		}
		if data == "[DONE]" {
			if !generation.complete() {
				return nil, geminiError(http.StatusBadGateway, "incomplete_gemini_stream", "Gemini sent [DONE] before generation completed")
			}
			done = true
			continue
		}
		if data != "" {
			response, failure := decodeNativeChatResponse([]byte(data), resp.StatusCode, "invalid_gemini_stream_data")
			if failure != nil {
				return nil, failure
			}
			if failure := generation.update(response); failure != nil {
				return nil, failure
			}
		}

		// Buffer leading keepalives until a candidate is validated, and hold terminal
		// frames until the upstream body has closed without errors.
		if len(generation.candidates) == 0 || generation.complete() {
			if pending.Len()+len(frame) > 16<<20 {
				return nil, geminiError(http.StatusBadGateway, "invalid_gemini_stream_data", "Buffered Gemini stream frames are too large")
			}
			pending.WriteString(frame)
			continue
		}
		if pending.Len() > 0 {
			pending.WriteString(frame)
			frame = pending.String()
			pending.Reset()
		}
		if err := channelhelper.WriteStreamFrame(c, frame); err != nil {
			return nil, openai.ErrorWrapper(err, "write_gemini_stream_failed", http.StatusInternalServerError)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, openai.ErrorWrapper(err, "read_gemini_stream_failed", http.StatusBadGateway)
	}
	if !generation.complete() {
		return nil, geminiError(http.StatusBadGateway, "incomplete_gemini_stream", "Gemini stream ended before generation completed")
	}
	closeErr := body.Close()
	body = nil
	if closeErr != nil {
		return nil, openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway)
	}
	if err := channelhelper.WriteStreamFrame(c, pending.String()); err != nil {
		return nil, openai.ErrorWrapper(err, "write_gemini_stream_failed", http.StatusInternalServerError)
	}
	return generation.responseUsage(meta), nil
}

func isGeminiStreamError(frame string) bool {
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
	return name == "error"
}

func embeddingResponseGemini2OpenAI(response *EmbeddingResponse, promptTokens int) *openai.EmbeddingResponse {
	openAIEmbeddingResponse := openai.EmbeddingResponse{
		Object: "list",
		Data:   make([]openai.EmbeddingResponseItem, 0, len(response.Embeddings)),
		Model:  "gemini-embedding",
	}
	hasVector := false
	for _, item := range response.Embeddings {
		hasVector = hasVector || len(item.Values) > 0
		openAIEmbeddingResponse.Data = append(openAIEmbeddingResponse.Data, openai.EmbeddingResponseItem{
			Object:    `embedding`,
			Index:     0,
			Embedding: item.Values,
		})
	}
	if !hasVector {
		openAIEmbeddingResponse.RequestIncomplete = true
		return &openAIEmbeddingResponse
	}
	count := response.UsageMetadata.PromptTokenCount
	estimated := count == nil || *count < 0
	if !estimated {
		promptTokens = *count
	}
	openAIEmbeddingResponse.Usage = model.Usage{
		PromptTokens: promptTokens,
		TotalTokens:  promptTokens,
		Estimated:    estimated,
	}
	return &openAIEmbeddingResponse
}

type streamChoiceState struct {
	started      bool
	toolCount    int
	finishReason string
}

func StreamHandler(c *gin.Context, resp *http.Response, promptTokens int, modelName string, includeUsage bool) (*model.ErrorWithStatusCode, *model.Usage) {
	body := resp.Body
	defer func() {
		if body != nil {
			_ = body.Close()
		}
	}()
	scanner := channelhelper.NewStreamScanner(body)
	chunk := openai.ChatCompletionsStreamResponse{
		Id:      "chatcmpl-" + random.GetUUID(),
		Created: helper.GetTimestamp(),
		Object:  "chat.completion.chunk",
		Model:   modelName,
	}
	var output strings.Builder
	var nativeUsage ChatUsageMetadata
	choices := make(map[int]*streamChoiceState)
	var indices []int
	for scanner.Scan() {
		data, ok := channelhelper.StreamData(scanner.Text())
		if !ok || strings.TrimSpace(data) == "" {
			continue
		}
		if strings.TrimSpace(data) == "[DONE]" {
			break
		}
		response, err := decodeChatResponse([]byte(data))
		if err != nil {
			return openai.ErrorWrapper(err, "invalid_gemini_stream_data", http.StatusBadGateway), nil
		}
		if upstreamErr := response.upstreamError(resp.StatusCode); upstreamErr != nil {
			return upstreamErr, nil
		}
		nativeUsage.update(response.UsageMetadata)
		chunk.Choices = nil
		for i, candidate := range response.Candidates {
			index := candidate.choiceIndex(i)
			state := choices[index]
			if state == nil {
				state = &streamChoiceState{}
				choices[index] = state
				indices = append(indices, index)
			}
			message, err := candidate.message()
			if err != nil {
				return openai.ErrorWrapper(err, "invalid_gemini_candidate", http.StatusBadGateway), nil
			}
			for i := range message.ToolCalls {
				toolIndex := state.toolCount
				message.ToolCalls[i].Index = &toolIndex
				state.toolCount++
			}
			finish, upstreamErr := candidate.finishReason(state.toolCount > 0)
			if upstreamErr != nil {
				return upstreamErr, nil
			}
			if finish != "" {
				state.finishReason = finish
			}
			if message.Content == nil && message.ReasoningContent == nil && len(message.ToolCalls) == 0 {
				continue
			}
			if !state.started {
				message.Role = "assistant"
				state.started = true
			}
			collectOutput(&output, message)
			chunk.Choices = append(chunk.Choices, openai.ChatCompletionsStreamResponseChoice{Index: index, Delta: message})
		}
		if len(chunk.Choices) > 0 {
			if writeErr := writeStreamChunk(c, chunk); writeErr != nil {
				return writeErr, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return openai.ErrorWrapper(err, "read_gemini_stream_failed", http.StatusBadGateway), nil
	}

	// Only publish terminal chunks after a clean upstream read and a finish reason for every candidate.
	if len(indices) == 0 {
		return geminiError(http.StatusBadGateway, "incomplete_gemini_stream", "Gemini stream ended without candidates"), nil
	}
	chunk.Choices = nil
	for _, index := range indices {
		state := choices[index]
		if state.finishReason == "" {
			return geminiError(http.StatusBadGateway, "incomplete_gemini_stream", fmt.Sprintf("Gemini stream ended before candidate %d finished", index)), nil
		}
		choice := openai.ChatCompletionsStreamResponseChoice{Index: index, FinishReason: &state.finishReason}
		if !state.started {
			choice.Delta.Role = "assistant"
		}
		chunk.Choices = append(chunk.Choices, choice)
	}
	closeErr := body.Close()
	body = nil
	if closeErr != nil {
		return openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway), nil
	}
	if writeErr := writeStreamChunk(c, chunk); writeErr != nil {
		return writeErr, nil
	}
	usage := nativeUsage.toOpenAI(promptTokens, modelName, output.String())
	if includeUsage {
		chunk.Choices = []openai.ChatCompletionsStreamResponseChoice{}
		chunk.Usage = &usage
		if writeErr := writeStreamChunk(c, chunk); writeErr != nil {
			return writeErr, nil
		}
	}
	if err := writeStreamData(c, "[DONE]"); err != nil {
		return openai.ErrorWrapper(err, "write_gemini_stream_failed", http.StatusInternalServerError), nil
	}
	return nil, &usage
}

func writeStreamChunk(c *gin.Context, chunk openai.ChatCompletionsStreamResponse) *model.ErrorWithStatusCode {
	data, err := json.Marshal(chunk)
	if err != nil {
		return openai.ErrorWrapper(err, "marshal_response_body_failed", http.StatusInternalServerError)
	}
	if err := writeStreamData(c, string(data)); err != nil {
		return openai.ErrorWrapper(err, "write_gemini_stream_failed", http.StatusInternalServerError)
	}
	return nil
}

func writeStreamData(c *gin.Context, data string) error {
	if !c.Writer.Written() {
		common.SetEventStreamHeaders(c)
	}
	if _, err := io.WriteString(c.Writer, "data: "+data+"\n\n"); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

func Handler(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.ErrorWithStatusCode, *model.Usage) {
	responseBody, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway), nil
	}
	if closeErr != nil {
		return openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusBadGateway), nil
	}
	geminiResponse, err := decodeChatResponse(responseBody)
	if err != nil {
		return openai.ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusBadGateway), nil
	}
	if upstreamErr := geminiResponse.upstreamError(resp.StatusCode); upstreamErr != nil {
		return upstreamErr, nil
	}
	if len(geminiResponse.Candidates) == 0 {
		return geminiError(http.StatusBadGateway, "no_gemini_candidates", "No candidates returned by Gemini"), nil
	}
	fullTextResponse := openai.TextResponse{
		Id:      "chatcmpl-" + random.GetUUID(),
		Model:   modelName,
		Object:  "chat.completion",
		Created: helper.GetTimestamp(),
		Choices: make([]openai.TextResponseChoice, 0, len(geminiResponse.Candidates)),
	}
	var output strings.Builder
	for i, candidate := range geminiResponse.Candidates {
		message, err := candidate.message()
		if err != nil {
			return openai.ErrorWrapper(err, "invalid_gemini_candidate", http.StatusBadGateway), nil
		}
		finish, upstreamErr := candidate.finishReason(len(message.ToolCalls) > 0)
		if upstreamErr != nil {
			return upstreamErr, nil
		}
		if finish == "" {
			return geminiError(http.StatusBadGateway, "incomplete_gemini_response", fmt.Sprintf("Gemini response ended before candidate %d finished", candidate.choiceIndex(i))), nil
		}
		message.Role = "assistant"
		collectOutput(&output, message)
		fullTextResponse.Choices = append(fullTextResponse.Choices, openai.TextResponseChoice{
			Index: candidate.choiceIndex(i), Message: message, FinishReason: finish,
		})
	}
	usage := geminiResponse.UsageMetadata.toOpenAI(promptTokens, modelName, output.String())
	fullTextResponse.Usage = usage
	jsonResponse, err := json.Marshal(fullTextResponse)
	if err != nil {
		return openai.ErrorWrapper(err, "marshal_response_body_failed", http.StatusInternalServerError), nil
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(jsonResponse); err != nil {
		return openai.ErrorWrapper(err, "write_response_body_failed", http.StatusInternalServerError), nil
	}
	return nil, &usage
}

func EmbeddingHandler(c *gin.Context, resp *http.Response, promptTokens int) (*model.ErrorWithStatusCode, *model.Usage) {
	var geminiEmbeddingResponse EmbeddingResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}
	err = json.Unmarshal(responseBody, &geminiEmbeddingResponse)
	if err != nil {
		return openai.ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusInternalServerError), nil
	}
	if geminiEmbeddingResponse.Error != nil {
		return &model.ErrorWithStatusCode{
			Error: model.Error{
				Message: geminiEmbeddingResponse.Error.Message,
				Type:    "gemini_error",
				Param:   "",
				Code:    geminiEmbeddingResponse.Error.Code,
			},
			StatusCode: resp.StatusCode,
		}, nil
	}
	fullTextResponse := embeddingResponseGemini2OpenAI(&geminiEmbeddingResponse, promptTokens)
	jsonResponse, err := json.Marshal(fullTextResponse)
	if err != nil {
		return openai.ErrorWrapper(err, "marshal_response_body_failed", http.StatusInternalServerError), nil
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, err = c.Writer.Write(jsonResponse)
	return nil, &fullTextResponse.Usage
}
