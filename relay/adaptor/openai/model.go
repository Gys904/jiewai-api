package openai

import "jiewai-api/relay/model"

type ChatRequest struct {
	Model     string          `json:"model"`
	Messages  []model.Message `json:"messages"`
	MaxTokens int             `json:"max_tokens"`
}

// ImageRequest docs: https://platform.openai.com/docs/api-reference/images/create
type ImageRequest struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt" binding:"required"`
	N              int    `json:"n,omitempty"`
	Size           string `json:"size,omitempty"`
	Quality        string `json:"quality,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
	Style          string `json:"style,omitempty"`
	User           string `json:"user,omitempty"`
}

type WhisperJSONResponse struct {
	Text string `json:"text,omitempty"`
}

type WhisperVerboseJSONResponse struct {
	Task     string    `json:"task,omitempty"`
	Language string    `json:"language,omitempty"`
	Duration float64   `json:"duration,omitempty"`
	Text     string    `json:"text,omitempty"`
	Segments []Segment `json:"segments,omitempty"`
}

type Segment struct {
	Id               int     `json:"id"`
	Seek             int     `json:"seek"`
	Start            float64 `json:"start"`
	End              float64 `json:"end"`
	Text             string  `json:"text"`
	Tokens           []int   `json:"tokens"`
	Temperature      float64 `json:"temperature"`
	AvgLogprob       float64 `json:"avg_logprob"`
	CompressionRatio float64 `json:"compression_ratio"`
	NoSpeechProb     float64 `json:"no_speech_prob"`
}

type TextToSpeechRequest struct {
	Model          string  `json:"model" binding:"required"`
	Input          string  `json:"input" binding:"required"`
	Voice          string  `json:"voice" binding:"required"`
	Speed          float64 `json:"speed"`
	ResponseFormat string  `json:"response_format"`
}

type SlimTextResponse struct {
	Choices     []TextResponseChoice `json:"choices"`
	model.Usage `json:"usage"`
	ServiceTier model.ReportedServiceTier `json:"service_tier"`
	Error       model.Error               `json:"error"`
}

// nonStreamTextResponse is the handler's decoding view, not the shared response schema.
type nonStreamTextResponse struct {
	Choices []struct {
		TextResponseChoice
		Text any `json:"text"`
	} `json:"choices"`
	Usage       *reportedTextUsage        `json:"usage"`
	ServiceTier model.ReportedServiceTier `json:"service_tier"`
	Error       model.Error               `json:"error"`
}

type reportedTextUsage struct {
	reportedTokenCounts
	PromptTokensDetails     *model.PromptTokensDetails     `json:"prompt_tokens_details"`
	CompletionTokensDetails *model.CompletionTokensDetails `json:"completion_tokens_details"`
}

type reportedTokenCounts struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
	TotalTokens      *int `json:"total_tokens"`
	observedSplit    *model.InputContext
}

func (r *reportedTokenCounts) update(latest reportedTokenCounts) {
	if latest.PromptTokens != nil && (r.PromptTokens == nil || *r.PromptTokens >= 0) {
		r.PromptTokens = latest.PromptTokens
	}
	if latest.CompletionTokens != nil {
		r.CompletionTokens = latest.CompletionTokens
	}
	if latest.TotalTokens != nil {
		r.TotalTokens = latest.TotalTokens
	}
	// A split from one frame is stronger evidence than mixing counters that
	// may have accumulated to different points in the stream.
	if r.PromptTokens == nil {
		if observed := latest.contextFromTotals(); observed != nil {
			r.observedSplit = observed
		}
	}
}

func (r reportedTokenCounts) observedContext() *model.InputContext {
	if r.PromptTokens != nil {
		return &model.InputContext{Tokens: int64(*r.PromptTokens)}
	}
	if r.observedSplit != nil {
		return r.observedSplit
	}
	return r.contextFromTotals()
}

func (r reportedTokenCounts) contextFromTotals() *model.InputContext {
	if r.TotalTokens != nil && r.CompletionTokens != nil && *r.CompletionTokens >= 0 && *r.TotalTokens >= *r.CompletionTokens {
		return &model.InputContext{Tokens: int64(*r.TotalTokens - *r.CompletionTokens)}
	}
	return nil
}

func (r reportedTokenCounts) contextInput(estimate int) *model.InputContext {
	if observed := r.observedContext(); observed != nil {
		return observed
	}
	return &model.InputContext{Tokens: int64(estimate), Estimated: true, MissingPrompt: true}
}

type streamUsageEvidence struct {
	counts        reportedTokenCounts
	promptDetails *model.PromptTokensDetails
	detailsPrompt int64
}

func (e *streamUsageEvidence) observe(counts reportedTokenCounts, details *model.PromptTokensDetails) {
	e.counts.update(counts)
	if details == nil {
		return
	}
	context := counts.observedContext()
	if context == nil {
		context = e.counts.observedContext()
	}
	if context != nil && context.Tokens >= 0 {
		e.promptDetails = details
		e.detailsPrompt = context.Tokens
	}
}

func (e *streamUsageEvidence) missingFields(output *int, details *model.PromptTokensDetails, context *model.InputContext) *model.ContextUsage {
	var usage model.ContextUsage
	if output == nil {
		usage.CompletionTokens = e.counts.CompletionTokens
	}
	if details == nil && context != nil && !context.MissingPrompt && context.Tokens == e.detailsPrompt {
		usage.PromptTokensDetails = e.promptDetails
	}
	if usage.CompletionTokens == nil && usage.PromptTokensDetails == nil {
		return nil
	}
	return &usage
}

func (r *reportedTextUsage) usage() model.Usage {
	usage := model.Usage{PromptTokensDetails: r.PromptTokensDetails, CompletionTokensDetails: r.CompletionTokensDetails}
	if r.PromptTokens != nil {
		usage.PromptTokens = *r.PromptTokens
	}
	if r.CompletionTokens != nil {
		usage.CompletionTokens = *r.CompletionTokens
	}
	if r.TotalTokens != nil {
		usage.TotalTokens = *r.TotalTokens
	}
	return usage
}

type TextResponseChoice struct {
	Index         int `json:"index"`
	model.Message `json:"message"`
	FinishReason  string `json:"finish_reason"`
}

type TextResponse struct {
	Id          string               `json:"id"`
	Model       string               `json:"model,omitempty"`
	Object      string               `json:"object"`
	Created     int64                `json:"created"`
	Choices     []TextResponseChoice `json:"choices"`
	model.Usage `json:"usage"`
}

type EmbeddingResponseItem struct {
	Object    string    `json:"object"`
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

type EmbeddingResponse struct {
	Object      string                  `json:"object"`
	Data        []EmbeddingResponseItem `json:"data"`
	Model       string                  `json:"model"`
	model.Usage `json:"usage"`
}

type ImageData struct {
	Url           string `json:"url,omitempty"`
	B64Json       string `json:"b64_json,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

type ImageResponse struct {
	Created int64       `json:"created"`
	Data    []ImageData `json:"data"`
	//model.Usage `json:"usage"`
}

type ChatCompletionsStreamResponseChoice struct {
	Index        int           `json:"index"`
	Delta        model.Message `json:"delta"`
	FinishReason *string       `json:"finish_reason,omitempty"`
}

type ChatCompletionsStreamResponse struct {
	Id      string                                `json:"id"`
	Object  string                                `json:"object"`
	Created int64                                 `json:"created"`
	Model   string                                `json:"model"`
	Choices []ChatCompletionsStreamResponseChoice `json:"choices"`
	Usage   *model.Usage                          `json:"usage,omitempty"`
}
