package controller

import (
	"math"
	"testing"

	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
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
		rates, _ := price.forUsage(requestMeta, usage, &snapshot)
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
