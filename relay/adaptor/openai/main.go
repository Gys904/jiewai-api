package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"jiewai-api/common/render"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/common/conv"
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
	var responseText strings.Builder
	var usage *model.Usage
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
		}
		render.Done(c)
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
			Usage       *model.Usage              `json:"usage"`
			Error       *model.Error              `json:"error"`
			ServiceTier model.ReportedServiceTier `json:"service_tier"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway), "", nil
		}
		if event.Error != nil {
			return &model.ErrorWithStatusCode{Error: *event.Error, StatusCode: http.StatusBadGateway}, "", nil
		}
		if event.Usage != nil {
			usage = event.Usage
		}
		var hasFinishedChoice bool
		for _, choice := range event.Choices {
			ended := choice.FinishReason != nil && hasFinishReason(*choice.FinishReason)
			hasFinishedChoice = hasFinishedChoice || ended
			finished[choice.Index] = finished[choice.Index] || ended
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
			if len(event.Choices) == 0 && hasReportedUsage(event.Usage) {
				rank = 2
			} else if hasFinishedChoice {
				rank = 1
			}
			tier.observe(string(event.ServiceTier), rank)
			if len(event.Choices) == 0 && event.Usage == nil {
				continue
			}
		}
		render.StringData(c, data)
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
	var textResponse SlimTextResponse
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

	choicesComplete := len(textResponse.Choices) > 0
	for _, choice := range textResponse.Choices {
		choicesComplete = choicesComplete && hasFinishReason(choice.FinishReason)
	}
	complete := hasReportedUsage(&textResponse.Usage) || choicesComplete
	if textResponse.Usage.TotalTokens == 0 || (textResponse.Usage.PromptTokens == 0 && textResponse.Usage.CompletionTokens == 0) {
		completionTokens := 0
		for _, choice := range textResponse.Choices {
			completionTokens += CountTokenText(choice.Message.StringContent(), modelName)
		}
		textResponse.Usage = model.Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
			Estimated:        true,
		}
	}
	textResponse.Usage.RequestIncomplete = !complete
	textResponse.Usage.ServiceTier = string(textResponse.ServiceTier)
	return nil, &textResponse.Usage
}
