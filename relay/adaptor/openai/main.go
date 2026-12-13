package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"jiewai-api/common/render"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/conv"
	"jiewai-api/common/ctxkey"
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

type streamTierEvidence struct {
	value      string
	rank       int
	conflicted bool
}

func (e *streamTierEvidence) observe(value string, rank int) {
	if value == "" || rank < e.rank {
		return
	}
	if e.value == "" || rank > e.rank {
		*e = streamTierEvidence{value: value, rank: rank}
		return
	}
	if !strings.EqualFold(strings.TrimSpace(e.value), strings.TrimSpace(value)) &&
		!(model.IsFastServiceTier(e.value) && model.IsFastServiceTier(value)) {
		e.conflicted = true
	}
}

func hasReportedUsage(usage *model.Usage) bool {
	return usage != nil && usage.TotalTokens >= 0 && usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 &&
		(usage.TotalTokens > 0 || usage.PromptTokens > 0 || usage.CompletionTokens > 0)
}

func hasFinishReason(reason string) bool {
	reason = strings.TrimSpace(reason)
	return reason != "" && !strings.EqualFold(reason, "null")
}

func StreamHandler(c *gin.Context, resp *http.Response, relayMode int) (*model.ErrorWithStatusCode, string, *model.Usage) {
	defer resp.Body.Close()
	webChat := c.GetBool(ctxkey.WebChat)
	const maxWebChatOutputBytes = 256 << 10
	var responseText strings.Builder
	var usage *model.Usage
	var latestOutput *int
	var usageEvidence streamUsageEvidence
	var tier streamTierEvidence
	finished := make(map[int]bool)
	choicesComplete := func() bool {
		for _, done := range finished {
			if !done {
				return false
			}
		}
		return len(finished) > 0
	}
	finish := func(incomplete bool) *model.Usage {
		var serviceTier string
		if !tier.conflicted {
			serviceTier = tier.value
		}
		if usage == nil && (incomplete || serviceTier != "") {
			usage = &model.Usage{}
		}
		if usage != nil {
			usage.RequestIncomplete = incomplete
			usage.ServiceTier = serviceTier
			usage.ContextInput = usageEvidence.counts.observedContext()
			usage.ContextUsage = usageEvidence.missingFields(latestOutput, usage.PromptTokensDetails, usage.ContextInput)
		}
		if !webChat {
			render.Done(c)
		}
		return usage
	}
	scanner := adaptor.NewStreamScanner(resp.Body)
	common.SetEventStreamHeaders(c)

	for scanner.Scan() {
		data, ok := adaptor.StreamData(scanner.Text())
		if !ok || data == "" {
			continue
		}
		if strings.TrimSpace(data) == "[DONE]" {
			return nil, responseText.String(), finish(!choicesComplete() && !hasReportedUsage(usage))
		}
		var event struct {
			Choices []struct {
				Index        int           `json:"index"`
				Delta        model.Message `json:"delta"`
				Text         string        `json:"text"`
				FinishReason *string       `json:"finish_reason"`
			} `json:"choices"`
			Usage       *reportedTextUsage        `json:"usage"`
			Error       *model.Error              `json:"error"`
			ServiceTier model.ReportedServiceTier `json:"service_tier"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway), "", nil
		}
		if event.Error != nil {
			if webChat {
				return ErrorWrapper(fmt.Errorf("upstream emitted a chat error"), "web_chat_upstream_failed", http.StatusBadGateway), "", nil
			}
			return &model.ErrorWithStatusCode{Error: *event.Error, StatusCode: http.StatusBadGateway}, "", nil
		}
		if event.Usage != nil {
			current := event.Usage.usage()
			usage = &current
			if relayMode == relaymode.ChatCompletions {
				latestOutput = event.Usage.CompletionTokens
				usageEvidence.observe(event.Usage.reportedTokenCounts, event.Usage.PromptTokensDetails)
			}
		}
		var hasFinishedChoice bool
		for _, choice := range event.Choices {
			ended := choice.FinishReason != nil && hasFinishReason(*choice.FinishReason)
			hasFinishedChoice = hasFinishedChoice || ended
			finished[choice.Index] = finished[choice.Index] || ended
			if webChat {
				content, text := choice.Delta.Content.(string)
				reasoning := conv.AsString(choice.Delta.ReasoningContent)
				if choice.Index != 0 || len(choice.Delta.ToolCalls) != 0 || (!text && choice.Delta.Content != nil) {
					return ErrorWrapper(fmt.Errorf("unsupported web chat stream event"), "invalid_stream_event", http.StatusBadGateway), "", nil
				}
				if responseText.Len()+len(content)+len(reasoning) > maxWebChatOutputBytes {
					return ErrorWrapper(fmt.Errorf("web chat response exceeds the limit"), "web_chat_output_limit", http.StatusBadGateway), "", nil
				}
				responseText.WriteString(content)
				responseText.WriteString(reasoning)
				if content != "" {
					// Web chat needs only the text delta, not provider metadata or tool arguments.
					_ = render.ObjectData(c, gin.H{"choices": []gin.H{{"index": 0, "delta": gin.H{"content": content}}}})
				}
				continue
			}
			responseText.WriteString(choice.Text)
			responseText.WriteString(conv.AsString(choice.Delta.Content))
			responseText.WriteString(conv.AsString(choice.Delta.ReasoningContent))
			for _, tool := range choice.Delta.ToolCalls {
				responseText.WriteString(tool.Function.Name)
				responseText.WriteString(conv.AsString(tool.Function.Arguments))
			}
		}
		if relayMode == relaymode.ChatCompletions {
			// Usage-only frames and finishing choices can confirm or supersede an
			// earlier tier. A conflict at the best available rank stays unknown.
			rank := 0
			if len(event.Choices) == 0 && event.Usage != nil && hasReportedUsage(usage) {
				rank = 2
			} else if hasFinishedChoice {
				rank = 1
			}
			tier.observe(string(event.ServiceTier), rank)
			if len(event.Choices) == 0 && event.Usage == nil {
				continue
			}
		}
		if !webChat {
			render.StringData(c, data)
		}
	}
	if err := scanner.Err(); err != nil {
		return ErrorWrapper(err, "stream_read_failed", http.StatusBadGateway), "", nil
	}
	// Some compatible servers end after the final choice instead of sending [DONE].
	if !choicesComplete() {
		return ErrorWrapper(fmt.Errorf("upstream stream ended before completion"), "stream_interrupted", http.StatusBadGateway), "", nil
	}
	return nil, responseText.String(), finish(false)
}

func Handler(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.ErrorWithStatusCode, *model.Usage) {
	var textResponse nonStreamTextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}
	err = json.Unmarshal(responseBody, &textResponse)
	if err != nil {
		return ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusInternalServerError), nil
	}
	if textResponse.Error.Type != "" || textResponse.Error.Message != "" {
		return &model.ErrorWithStatusCode{
			Error:      textResponse.Error,
			StatusCode: http.StatusBadGateway,
		}, nil
	}
	// Reset response body
	resp.Body = io.NopCloser(bytes.NewBuffer(responseBody))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the HTTPClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	for k, v := range resp.Header {
		c.Writer.Header().Set(k, v[0])
	}
	c.Writer.WriteHeader(resp.StatusCode)
	_, err = io.Copy(c.Writer, resp.Body)
	if err != nil {
		return ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}

	return nil, textResponse.billingUsage(promptTokens, modelName)
}

func (r *nonStreamTextResponse) billingUsage(promptTokens int, modelName string) *model.Usage {
	reported := r.Usage
	if reported == nil {
		reported = &reportedTextUsage{}
	}
	usage := reported.usage()
	usage.ServiceTier = string(r.ServiceTier)
	usage.ContextInput = reported.contextInput(promptTokens)
	if reported.PromptTokens == nil {
		usage.PromptTokensDetails = nil
	}
	if reported.CompletionTokens == nil {
		usage.CompletionTokensDetails = nil
	}

	choicesComplete := len(r.Choices) > 0
	for _, choice := range r.Choices {
		if !hasFinishReason(choice.FinishReason) {
			choicesComplete = false
			break
		}
	}
	// Estimation is not evidence that the upstream completed a request.
	usage.RequestIncomplete = !hasReportedUsage(&usage) && !choicesComplete

	if reported.PromptTokens == nil {
		usage.PromptTokens = promptTokens
		usage.Estimated = true
	}
	// Input-only responses have no choices and need no completion estimate.
	if reported.CompletionTokens == nil && len(r.Choices) > 0 {
		usage.Estimated = true
		for _, choice := range r.Choices {
			text := conv.AsString(choice.Text)
			if text == "" {
				text = choice.Message.StringContent()
			}
			if text != "" {
				usage.CompletionTokens += CountTokenText(text, modelName)
			}
		}
	}
	// Settlement validates the billing splits. Do not sum invalid counts or wrap an unrepresentable total.
	if reported.TotalTokens == nil && usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 &&
		usage.PromptTokens <= math.MaxInt-usage.CompletionTokens {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return &usage
}
