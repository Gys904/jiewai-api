package model

import (
	"encoding/json"
	"strings"
)

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`

	CompletionTokensDetails *CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
	PromptTokensDetails     *PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`

	Cache             *CacheUsage   `json:"-"`
	ContextInput      *InputContext `json:"-"`
	ContextUsage      *ContextUsage `json:"-"`
	Estimated         bool          `json:"-"`
	RequestIncomplete bool          `json:"-"`
	ServiceTier       string        `json:"-"`
}

// InputContext measures the full input for context-based pricing. A negative
// token count indicates invalid usage.
type InputContext struct {
	Tokens           int64
	Estimated        bool
	MissingPrompt    bool // The estimate covers the full input and cannot be split into cache counts.
	IndependentCache bool // Reported ordinary input excludes cache reads and writes.
}

// ContextUsage preserves reported splits omitted by the last stream usage frame.
type ContextUsage struct {
	CompletionTokens    *int
	PromptTokensDetails *PromptTokensDetails
}

func IsFastServiceTier(tier string) bool {
	tier = strings.TrimSpace(tier)
	return strings.EqualFold(tier, "fast") || strings.EqualFold(tier, "priority")
}

// ReportedServiceTier decodes optional upstream tier metadata without rejecting
// usage or content when a compatible server uses a malformed value.
type ReportedServiceTier string

func (tier *ReportedServiceTier) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || strings.TrimSpace(value) == "" {
		value = ""
	}
	*tier = ReportedServiceTier(value)
	return nil
}

type PromptTokensDetails struct {
	CachedTokens            *CacheTokenCount         `json:"cached_tokens,omitempty"`
	CacheWriteTokens        *CacheTokenCount         `json:"cache_write_tokens,omitempty"`
	CacheWriteTokensDetails *CacheWriteTokensDetails `json:"cache_write_tokens_details,omitempty"`
}

type CacheWriteTokensDetails struct {
	Tokens30m *CacheTokenCount `json:"ttl_30m_tokens,omitempty"`
	Tokens12h *CacheTokenCount `json:"ttl_12h_tokens,omitempty"`
}

func (details *CacheWriteTokensDetails) UnmarshalJSON(data []byte) error {
	type plain CacheWriteTokensDetails
	if err := json.Unmarshal(data, (*plain)(details)); err != nil {
		invalid := CacheTokenCount(-1)
		details.Tokens30m, details.Tokens12h = &invalid, &invalid
	}
	return nil
}

func (details *PromptTokensDetails) UnmarshalJSON(data []byte) error {
	type plain PromptTokensDetails
	if err := json.Unmarshal(data, (*plain)(details)); err != nil {
		invalid := CacheTokenCount(-1)
		details.CachedTokens = &invalid
	}
	return nil
}

// Invalid optional cache counts must not turn a valid upstream response into an error.
type CacheTokenCount int

func (count *CacheTokenCount) UnmarshalJSON(data []byte) error {
	var value int
	if err := json.Unmarshal(data, &value); err != nil {
		value = -1
	}
	*count = CacheTokenCount(value)
	return nil
}

// CacheUsage records counts reported by native providers. Nil is distinct from zero.
type CacheUsage struct {
	ReadTokens       *CacheTokenCount
	WriteTokens      *CacheTokenCount
	ShortWriteTokens *CacheTokenCount
	LongWriteTokens  *CacheTokenCount
}

type CompletionTokensDetails struct {
	ReasoningTokens          int `json:"reasoning_tokens"`
	AcceptedPredictionTokens int `json:"accepted_prediction_tokens"`
	RejectedPredictionTokens int `json:"rejected_prediction_tokens"`
}

type Error struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param"`
	Code    any    `json:"code"`
}

type ErrorWithStatusCode struct {
	Error
	StatusCode         int  `json:"status_code"`
	StreamErrorWritten bool `json:"-"`
	RefundFailed       bool `json:"-"` // The local hold could not be released; do not try another channel.
}
