package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
)

type responseObject struct {
	Object      string                    `json:"object"`
	Status      string                    `json:"status"`
	Error       *model.Error              `json:"error"`
	ServiceTier model.ReportedServiceTier `json:"service_tier"`
	Usage       *responseUsage            `json:"usage"`
	Output      []struct {
		Arguments string `json:"arguments"`
		Content   []struct {
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
}

type responseUsage struct {
	Input        *int                       `json:"input_tokens"`
	Output       *int                       `json:"output_tokens"`
	Total        json.RawMessage            `json:"total_tokens"`
	InputDetails *model.PromptTokensDetails `json:"input_tokens_details"`
}

func (response responseObject) reportedTokens() reportedTokenCounts {
	if response.Usage == nil {
		return reportedTokenCounts{}
	}
	usage := response.Usage
	// Consider the optional total as context evidence only when it decodes as an integer.
	var total *int
	if usage.Input == nil && len(usage.Total) != 0 && json.Unmarshal(usage.Total, &total) != nil {
		total = nil
	}
	return reportedTokenCounts{PromptTokens: usage.Input, CompletionTokens: usage.Output, TotalTokens: total}
}

func (response responseObject) usage(meta *meta.Meta, deltas string, counts reportedTokenCounts) *model.Usage {
	contextInput := counts.contextInput(meta.PromptTokens)
	if response.Usage != nil {
		usage := &model.Usage{
			ContextInput:        contextInput,
			PromptTokensDetails: response.Usage.InputDetails,
			RequestIncomplete:   response.Status == "incomplete",
			ServiceTier:         string(response.ServiceTier),
		}
		if response.Usage.Input != nil {
			usage.PromptTokens = *response.Usage.Input
		}
		if response.Usage.Output != nil {
			usage.CompletionTokens = *response.Usage.Output
		}
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		return usage
	}
	var output strings.Builder
	for _, item := range response.Output {
		output.WriteString(item.Arguments)
		for _, part := range item.Content {
			output.WriteString(part.Text)
			output.WriteString(part.Refusal)
		}
	}
	if output.Len() > 0 {
		deltas = output.String()
	}
	usage := ResponseText2Usage(deltas, meta.ActualModelName, meta.PromptTokens)
	usage.ContextInput = contextInput
	usage.RequestIncomplete = response.Status == "incomplete"
	usage.ServiceTier = string(response.ServiceTier)
	return usage
}

func handleResponses(c *gin.Context, resp *http.Response, meta *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	defer resp.Body.Close()
	if meta.IsStream {
		return streamResponses(c, resp.Body, meta)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	var result responseObject
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, ErrorWrapper(err, "invalid_responses_body", http.StatusBadGateway)
	}
	if result.Error != nil {
		return nil, &model.ErrorWithStatusCode{Error: *result.Error, StatusCode: http.StatusBadGateway}
	}
	if result.Object != "response" || (result.Status != "completed" && result.Status != "incomplete") {
		return nil, ErrorWrapper(errors.New("upstream did not return a completed response"), "invalid_responses_body", http.StatusBadGateway)
	}
	c.Data(resp.StatusCode, "application/json", body)
	return result.usage(meta, "", result.reportedTokens()), nil
}

func streamResponses(c *gin.Context, body io.Reader, meta *meta.Meta) (usage *model.Usage, failure *model.ErrorWithStatusCode) {
	scanner := adaptor.NewStreamScanner(body)
	var eventLines, data, deltas strings.Builder
	var usageEvidence streamUsageEvidence
	var sequence int
	common.SetEventStreamHeaders(c)
	defer func() {
		if failure == nil || failure.StreamErrorWritten || !c.Writer.Written() || c.Request.Context().Err() != nil {
			return
		}
		event, _ := json.Marshal(gin.H{
			"type": "error", "sequence_number": sequence + 1,
			"message": failure.Message, "code": failure.Code, "param": nil,
		})
		_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", event)
		c.Writer.Flush()
		failure.StreamErrorWritten = true
	}()

	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			if eventLines.Len()+len(line) > 8<<20 {
				return nil, ErrorWrapper(errors.New("upstream event is too large"), "invalid_stream_event", http.StatusBadGateway)
			}
			eventLines.WriteString(line)
			eventLines.WriteByte('\n')
			if value, ok := adaptor.StreamData(line); ok {
				data.WriteString(value)
				data.WriteByte('\n')
			}
			continue
		}
		if data.Len() == 0 {
			eventLines.Reset()
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Sequence int             `json:"sequence_number"`
			Delta    json.RawMessage `json:"delta"`
			Response *responseObject `json:"response"`
			Code     string          `json:"code"`
			Message  string          `json:"message"`
		}
		if err := json.Unmarshal([]byte(data.String()), &event); err != nil {
			return nil, ErrorWrapper(err, "invalid_stream_event", http.StatusBadGateway)
		}
		if event.Sequence > sequence {
			sequence = event.Sequence
		}
		var currentCounts reportedTokenCounts
		if event.Response != nil && event.Response.Usage != nil {
			currentCounts = event.Response.reportedTokens()
			usageEvidence.observe(currentCounts, event.Response.Usage.InputDetails)
		}
		if !c.Writer.Written() && event.Type == "error" {
			return nil, &model.ErrorWithStatusCode{Error: model.Error{Message: event.Message, Code: event.Code, Type: "upstream_error"}, StatusCode: http.StatusBadGateway}
		}
		if event.Type == "response.completed" || event.Type == "response.incomplete" {
			if event.Response == nil {
				return nil, ErrorWrapper(errors.New("terminal event is missing its response"), "invalid_stream_event", http.StatusBadGateway)
			}
			if status := event.Response.Status; status != "" && status != "completed" && status != "incomplete" {
				return nil, ErrorWrapper(errors.New("terminal event contains a nonterminal response"), "invalid_stream_event", http.StatusBadGateway)
			}
		}
		if _, err := io.WriteString(c.Writer, eventLines.String()+"\n"); err != nil {
			return nil, ErrorWrapper(err, "stream_write_failed", http.StatusBadGateway)
		}
		c.Writer.Flush()
		eventLines.Reset()
		data.Reset()

		switch event.Type {
		case "response.completed", "response.incomplete":
			usage := event.Response.usage(meta, deltas.String(), usageEvidence.counts)
			usage.ContextUsage = usageEvidence.missingFields(currentCounts.CompletionTokens, usage.PromptTokensDetails, usage.ContextInput)
			usage.RequestIncomplete = usage.RequestIncomplete || event.Type == "response.incomplete"
			return usage, nil
		case "response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta", "response.reasoning_summary_text.delta":
			var delta string
			if json.Unmarshal(event.Delta, &delta) == nil {
				deltas.WriteString(delta)
			}
		case "error", "response.failed":
			providerError := model.Error{Type: "upstream_error", Code: event.Code, Message: event.Message}
			if event.Response != nil && event.Response.Error != nil {
				providerError = *event.Response.Error
			}
			return nil, &model.ErrorWithStatusCode{Error: providerError, StatusCode: http.StatusBadGateway, StreamErrorWritten: true}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, ErrorWrapper(err, "stream_read_failed", http.StatusBadGateway)
	}
	return nil, ErrorWrapper(errors.New("upstream Responses stream ended before completion"), "stream_interrupted", http.StatusBadGateway)
}
