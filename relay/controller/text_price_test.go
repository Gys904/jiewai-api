package controller

import (
	"encoding/json"
	"math"
	"testing"

	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
	"jiewai-api/relay/apitype"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func TestTextMoneyRoundsCombinedMetersOnce(t *testing.T) {
	previous := billingratio.GroupRatio2JSONString()
	t.Cleanup(func() {
		if err := billingratio.UpdateGroupRatioByJSONString(previous); err != nil {
			t.Error(err)
		}
	})
	if err := billingratio.UpdateGroupRatioByJSONString(`{"fractional":0.1}`); err != nil {
		t.Fatal(err)
	}

	perMillion := 0.02
	units := model.ModelPriceRates{TokenPrices: model.TokenPrices{
		InputPrice: &perMillion, OutputPrice: &perMillion, Cache: &model.CachePrices{},
	}}
	requestMeta := &meta.Meta{Group: "fractional", Mode: relaymode.Responses, ChannelType: channeltype.OpenAI}
	price, err := newTextPrice(requestMeta, "gpt-4o", units)
	if err != nil {
		t.Fatal(err)
	}
	version := units.Version()
	// Pricing must not pick up changes made while this request is in flight.
	perMillion = 2
	if err := billingratio.UpdateGroupRatioByJSONString(`{"fractional":3}`); err != nil {
		t.Fatal(err)
	}

	held, err := price.reservation(4, 1, requestMeta.Mode)
	_, _, _, _, buffer := config.LedgerOptions()
	// Four input tokens, one output token, and the reservation buffer, all at 1/5 atom.
	if want := money.Amount((buffer + 5 + 4) / 5); err != nil || held != want {
		t.Fatalf("reserved amount = %s, error = %v; want %s", held, err, want)
	}

	one := relaymodel.CacheTokenCount(1)
	usage := &relaymodel.Usage{PromptTokens: 4, CompletionTokens: 1, Cache: &relaymodel.CacheUsage{
		ReadTokens: &one, ShortWriteTokens: &one, LongWriteTokens: &one,
	}}
	var snapshot model.LogBilling
	amount, _, err := price.textRates.settle(usage, &snapshot)
	// Each of input, output, read, short write, and long write costs exactly
	// 0.2 atoms at the captured group rate; rounding the sum costs one atom.
	if err != nil || amount != 1 {
		t.Fatalf("computed amount = %s, error = %v; want 0.00000001", amount, err)
	}
	prices := snapshot.Prices
	if snapshot.InputTokens != 1 || prices == nil || prices.InputPrice == nil || *prices.InputPrice != 0.02 ||
		prices.GroupRatio == nil || *prices.GroupRatio != 0.1 || prices.Version != version || prices.Currency != config.DisplayCurrencyLabel() {
		t.Errorf("did not capture usage split and exact prices: %+v, prices %+v", snapshot, prices)
	}
}

func TestRequestMoneyReservesPossibleStandardDowngrade(t *testing.T) {
	standard, fast := 0.0000000101, 0.0
	requestMeta := &meta.Meta{Group: "default", Mode: relaymode.Responses, ChannelType: channeltype.OpenAI, FastRequested: true, OutboundFast: true}
	units := model.ModelPriceRates{TokenPrices: model.TokenPrices{
		RequestPrice: &standard, Fast: &model.FastPrices{RequestPrice: &fast},
	}}
	price, err := newTextPrice(requestMeta, "gpt-4o", units)
	if err != nil {
		t.Fatal(err)
	}
	held, err := price.reservation(0, 0, requestMeta.Mode)
	if err != nil || held != 2 {
		t.Fatalf("reserved amount = %s, error = %v; want 0.00000002", held, err)
	}
	for _, test := range []struct {
		tier       string
		incomplete bool
		billedTier string
		amount     money.Amount
	}{
		{tier: "default", billedTier: "standard", amount: 2},
		{tier: "", billedTier: "fast", amount: 0},
		{tier: "default", incomplete: true, billedTier: "standard", amount: 0},
	} {
		usage := &relaymodel.Usage{ServiceTier: test.tier, RequestIncomplete: test.incomplete}
		var snapshot model.LogBilling
		rates, _, err := price.forUsage(requestMeta, usage, &snapshot)
		if err != nil {
			t.Fatal(err)
		}
		amount, _, err := rates.settle(usage, &snapshot)
		if err != nil || amount != test.amount || snapshot.BilledTier != test.billedTier || snapshot.OutboundTier != "fast" {
			t.Errorf("tier %q, incomplete=%t: amount = %s, error = %v, billed tier = %q; want %s and %q",
				test.tier, test.incomplete, amount, err, snapshot.BilledTier, test.amount, test.billedTier)
		}
		if (snapshot.Status == "refunded") != test.incomplete {
			t.Errorf("tier %q, incomplete=%t: unexpected billing status %q", test.tier, test.incomplete, snapshot.Status)
		}
	}
}

func TestTextMoneyRejectsUnsupportedAmounts(t *testing.T) {
	price := textPrice{textRates: textRates{
		inputRate: decimalRat(math.MaxFloat64), outputRate: decimalRat(0),
	}}
	if _, err := price.reservation(1, 0, relaymode.ChatCompletions); err == nil {
		t.Error("accepted reservation above the maximum ledger amount")
	}
	for _, count := range []int{1, -1} {
		if _, _, err := price.textRates.settle(&relaymodel.Usage{PromptTokens: count}, &model.LogBilling{}); err == nil {
			t.Errorf("accepted invalid usage with %d input tokens", count)
		}
	}
}

func TestContextPricesSelectWholeRequestAndServiceTier(t *testing.T) {
	ptr := func(value float64) *float64 { return &value }
	requestMeta := &meta.Meta{Group: "default", Mode: relaymode.ChatCompletions, ChannelType: channeltype.OpenAI, FastRequested: true, OutboundFast: true}
	standardInput := ptr(5)
	prices := model.ModelPriceRates{
		TokenPrices: model.TokenPrices{
			InputPrice: ptr(2), OutputPrice: ptr(3), Cache: &model.CachePrices{ReadPrice: ptr(1)},
			Fast: &model.FastPrices{OutputPrice: ptr(8)},
		},
		ContextTiers: []model.ContextPriceTier{
			{MinInputTokens: 11, InputPrice: standardInput, OutputPrice: ptr(4), Cache: &model.CachePrices{WritePrice: ptr(6)},
				Fast: &model.FastPrices{InputPrice: ptr(0), Cache: &model.CachePrices{LongWritePrice: ptr(7)}}},
			{MinInputTokens: 30, InputPrice: ptr(1)},
		},
	}
	price, err := newTextPrice(requestMeta, "fixture", prices)
	if err != nil {
		t.Fatal(err)
	}
	frozenVersion := prices.Version()
	*standardInput = 99
	read, write, longWrite := relaymodel.CacheTokenCount(3), relaymodel.CacheTokenCount(2), relaymodel.CacheTokenCount(1)
	for _, tc := range []struct {
		name, serviceTier, billedTier string
		input, min, max               int64
		amount                        money.Amount
	}{
		{"below boundary", "standard", "standard", 10, 0, 11, 2_300},
		{"exact boundary uses new prices for all tokens", "default", "standard", 11, 11, 30, 5_400},
		{"Fast uses local and base overrides", "priority", "fast", 11, 11, 30, 3_800},
		{"last interval is open ended", "flex", "standard", 30, 30, 0, 3_600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := relaymodel.Usage{PromptTokens: int(tc.input), CompletionTokens: 2, ServiceTier: tc.serviceTier,
				ContextInput: &relaymodel.InputContext{Tokens: tc.input},
				Cache:        &relaymodel.CacheUsage{ReadTokens: &read, ShortWriteTokens: &write, LongWriteTokens: &longWrite}}
			var snapshot model.LogBilling
			rates, _, err := price.forUsage(requestMeta, &usage, &snapshot)
			if err != nil {
				t.Fatal(err)
			}
			amount, _, err := rates.settle(&usage, &snapshot)
			if err != nil || amount != tc.amount || snapshot.BilledTier != tc.billedTier || snapshot.Prices.Version != frozenVersion {
				t.Fatalf("settled %s (%v), billed %q, prices %+v; want %s, %q, frozen version", amount, err, snapshot.BilledTier, snapshot.Prices, tc.amount, tc.billedTier)
			}
			match := snapshot.Context
			if match == nil || match.InputTokens != tc.input || match.Source != "upstream" || match.MinInputTokens != tc.min ||
				tc.max == 0 && match.MaxInputTokens != nil || tc.max > 0 && (match.MaxInputTokens == nil || *match.MaxInputTokens != tc.max) {
				t.Fatalf("unexpected interval: %+v", match)
			}
		})
	}
}

func TestContextPriceReservationIncludesReachableIntervals(t *testing.T) {
	ptr := func(value float64) *float64 { return &value }
	_, _, _, _, buffer := config.LedgerOptions()
	first, unreachable := buffer+7, buffer+100
	requestMeta := &meta.Meta{Group: "default", Mode: relaymode.ChatCompletions, ChannelType: channeltype.OpenAI, OutboundFast: true}
	prices := model.ModelPriceRates{TokenPrices: model.TokenPrices{InputPrice: ptr(5), OutputPrice: ptr(1)},
		ContextTiers: []model.ContextPriceTier{
			{MinInputTokens: first, InputPrice: ptr(0), OutputPrice: ptr(0), Fast: &model.FastPrices{OutputPrice: ptr(10)}},
			{MinInputTokens: unreachable, InputPrice: ptr(1000)},
		},
	}
	price, err := newTextPrice(requestMeta, "fixture", prices)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input, output int
		want          money.Amount
	}{
		{6, 1, money.Amount((first-1)*500 + 100)},
		{7, 1, money.Amount((first-1)*500 + 100)},   // the preceding interval is more expensive
		{7, int(first), money.Amount(first * 1000)}, // the new interval's Fast output is the maximum
	} {
		amount, err := price.reservation(tc.input, tc.output, requestMeta.Mode)
		if err != nil || amount != tc.want {
			t.Errorf("hold for %d/%d = %s (%v), want %s", tc.input, tc.output, amount, err, tc.want)
		}
	}
}

func TestContextPriceUsesClaudeFullInputOnce(t *testing.T) {
	input, output, high := 2.0, 3.0, 5.0
	requestMeta := &meta.Meta{Group: "default", Mode: relaymode.AnthropicMessages, ChannelType: channeltype.Anthropic, PromptTokens: 15}
	price, err := newTextPrice(requestMeta, "fixture", model.ModelPriceRates{
		TokenPrices:  model.TokenPrices{InputPrice: &input, OutputPrice: &output},
		ContextTiers: []model.ContextPriceTier{{MinInputTokens: 20, InputPrice: &high}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cached := relaymodel.CacheTokenCount(19)
	for _, tc := range []struct {
		name            string
		context         *relaymodel.InputContext
		want, baseInput money.Amount
		min             int64
	}{
		{"cache selects interval even when no cache prices are configured", &relaymodel.InputContext{Tokens: 20, IndependentCache: true}, 500, 1, 20},
		{"full fallback is counted once", &relaymodel.InputContext{Tokens: 23, IndependentCache: true, MissingPrompt: true, Estimated: true}, 11_500, 23, 20},
		{"explicit zero does not use estimate", &relaymodel.InputContext{Tokens: 0, IndependentCache: true}, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := relaymodel.Usage{PromptTokens: 1, ContextInput: tc.context, Cache: &relaymodel.CacheUsage{ReadTokens: &cached}}
			if tc.context.Tokens == 0 {
				usage.PromptTokens, usage.Cache = 0, nil
			}
			var snapshot model.LogBilling
			rates, _, err := price.forUsage(requestMeta, &usage, &snapshot)
			if err != nil {
				t.Fatal(err)
			}
			amount, _, err := rates.settle(&usage, &snapshot)
			if err != nil || amount != tc.want || money.Amount(usage.PromptTokens) != tc.baseInput || snapshot.Context.MinInputTokens != tc.min ||
				tc.context.MissingPrompt && (usage.Cache != nil || snapshot.Context.Source != "estimated") {
				t.Fatalf("settled %s (%v), input %d, snapshot %+v", amount, err, usage.PromptTokens, snapshot.Context)
			}
		})
	}
	_, _, err = price.forUsage(requestMeta, &relaymodel.Usage{ContextInput: &relaymodel.InputContext{Tokens: -1}}, &model.LogBilling{})
	if err == nil {
		t.Fatal("invalid full input selected a price")
	}
}

func TestConvertedChatOutputLimit(t *testing.T) {
	requestMeta := &meta.Meta{Mode: relaymode.ChatCompletions, APIType: apitype.Anthropic}
	for _, test := range []struct {
		name, body string
		want       int
	}{
		{"both omitted", `{}`, 0},
		{"both zero", `{"max_tokens":0,"max_completion_tokens":0}`, 0},
		{"legacy only", `{"max_tokens":32}`, 32},
		{"completion only", `{"max_completion_tokens":64}`, 64},
		{"smaller legacy limit", `{"max_tokens":32,"max_completion_tokens":64}`, 32},
		{"smaller completion limit", `{"max_tokens":64,"max_completion_tokens":32}`, 32},
		{"zero completion limit ignored", `{"max_tokens":32,"max_completion_tokens":0}`, 32},
		{"zero legacy limit ignored", `{"max_tokens":0,"max_completion_tokens":64}`, 64},
	} {
		t.Run(test.name, func(t *testing.T) {
			var request relaymodel.GeneralOpenAIRequest
			if err := json.Unmarshal([]byte(test.body), &request); err != nil {
				t.Fatal(err)
			}
			if limit, ok := convertedChatOutputLimit(&request, requestMeta); limit != test.want || ok != (test.want > 0) {
				t.Errorf("convertedChatOutputLimit() = (%d, %t), want (%d, %t)", limit, ok, test.want, test.want > 0)
			}
		})
	}
}

func TestConvertedChatOutputLimitUsesSelectedChannelAndMappedModel(t *testing.T) {
	const vertexClaude = "claude-3-haiku@20240307"
	const vertexGemini = "gemini-2.0-flash-001"
	const bedrockClaude = "claude-3-haiku-20240307"
	const alias = "chat-alias"
	for _, test := range []struct {
		name              string
		channelType, mode int
		origin, actual    string
		want              bool
	}{
		{"direct Gemini", channeltype.Gemini, relaymode.ChatCompletions, alias, vertexGemini, true},
		{"Vertex Claude", channeltype.VertextAI, relaymode.ChatCompletions, alias, vertexClaude, true},
		{"Vertex Gemini", channeltype.VertextAI, relaymode.ChatCompletions, alias, vertexGemini, true},
		{"unregistered Vertex Claude", channeltype.VertextAI, relaymode.ChatCompletions, vertexClaude, "claude-unregistered", false},
		{"unregistered Vertex Gemini", channeltype.VertextAI, relaymode.ChatCompletions, vertexGemini, "gemini-unregistered", false},
		{"Bedrock Claude", channeltype.AwsClaude, relaymode.ChatCompletions, alias, bedrockClaude, true},
		{"Bedrock Llama", channeltype.AwsClaude, relaymode.ChatCompletions, bedrockClaude, "llama3-8b-8192", false},
		{"unregistered Bedrock Claude", channeltype.AwsClaude, relaymode.ChatCompletions, bedrockClaude, "claude-unregistered", false},
		{"OpenAI-compatible Claude", channeltype.OpenAICompatible, relaymode.ChatCompletions, alias, bedrockClaude, false},
		{"OpenAI-compatible Gemini", channeltype.GeminiOpenAICompatible, relaymode.ChatCompletions, alias, vertexGemini, false},
		{"native Claude", channeltype.Anthropic, relaymode.AnthropicMessages, alias, bedrockClaude, false},
		{"native Gemini", channeltype.Gemini, relaymode.GeminiGenerateContent, alias, vertexGemini, false},
		{"Responses", channeltype.OpenAI, relaymode.Responses, alias, bedrockClaude, false},
		{"legacy completions", channeltype.Anthropic, relaymode.Completions, alias, bedrockClaude, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			requestMeta := &meta.Meta{
				ChannelType: test.channelType, APIType: channeltype.ToAPIType(test.channelType), Mode: test.mode,
				OriginModelName: test.origin, ActualModelName: test.actual,
			}
			completionLimit := 32
			request := &relaymodel.GeneralOpenAIRequest{Model: test.actual, MaxTokens: 64, MaxCompletionTokens: &completionLimit}
			wantLimit := 0
			if test.want {
				wantLimit = completionLimit
			}
			if limit, ok := convertedChatOutputLimit(request, requestMeta); limit != wantLimit || ok != test.want {
				t.Errorf("convertedChatOutputLimit() = (%d, %t), want (%d, %t)", limit, ok, wantLimit, test.want)
			}
		})
	}
}
