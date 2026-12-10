package controller

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"jiewai-api/common/config"
	"jiewai-api/common/money"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

type textPrice struct {
	textRates
	fast *textRates
}

type textRates struct {
	inputRate, outputRate *big.Rat // Money per token.
	requestRate           *big.Rat // Money per completed generation request.
	cache                 *textCachePrice
	logContent            string
	logPrices             *model.LogPrices
}

type textCachePrice struct {
	readRate, writeRate, longWriteRate *big.Rat
	reservationRate                    *big.Rat
	longWriteHours                     int
	independent                        bool // Claude reports cache usage outside ordinary input.
}

func newPriceScale(meta *meta.Meta, version string) (*big.Rat, model.LogPrices, error) {
	groupRatio := billingratio.GetGroupRatio(meta.Group)
	if !validRate(groupRatio) {
		return nil, model.LogPrices{}, model.ErrInvalidModelPrice
	}
	prices := model.LogPrices{GroupRatio: &groupRatio, Currency: config.DisplayCurrencyLabel(), Version: version}
	return decimalRat(groupRatio), prices, nil
}

func modelPriceError(err error) *relaymodel.ErrorWithStatusCode {
	if errors.Is(err, model.ErrModelPriceNotConfigured) {
		return openai.ErrorWrapper(err, "model_price_not_configured", http.StatusServiceUnavailable)
	}
	return openai.ErrorWrapper(fmt.Errorf("model price configuration is invalid"), "invalid_model_price", http.StatusServiceUnavailable)
}

func newTextPrice(meta *meta.Meta, priceModel string, units model.ModelPriceRates) (textPrice, error) {
	cachedGeneration := meta.Mode == relaymode.ChatCompletions || meta.Mode == relaymode.Responses || relaymode.IsNativeGeneration(meta.Mode)
	fixed := units.RequestPrice != nil && channeltype.SupportsTextRequestPrice(meta.Mode, meta.ChannelType)
	if !fixed && units.InputPrice == nil {
		return textPrice{}, model.ErrModelPriceNotConfigured
	}
	scale, basePrices, err := newPriceScale(meta, units.Version())
	if err != nil {
		return textPrice{}, err
	}
	groupRatio, currency := *basePrices.GroupRatio, basePrices.Currency
	version := fmt.Sprintf("价格版本 %.12s", basePrices.Version)
	cacheType := channeltype.CachePricingType(meta.ChannelType, priceModel)
	cache := units.Cache
	if cacheType == "" || !cachedGeneration {
		cache = nil
	}
	if !fixed {
		scale.Quo(scale, big.NewRat(model.TokensPerMillion, 1))
	}
	toRate := func(unit float64) *big.Rat { return new(big.Rat).Mul(decimalRat(unit), scale) }
	build := func(override model.FastPrices) textRates {
		prices := basePrices
		if fixed {
			unit := priceOr(override.RequestPrice, *units.RequestPrice)
			prices.RequestPrice = &unit
			return textRates{
				requestRate: toRate(unit),
				logContent:  fmt.Sprintf("按次单价 %g %s / 次，分组倍率 %g，%s", unit, currency, groupRatio, version),
				logPrices:   &prices,
			}
		}
		input := priceOr(override.InputPrice, *units.InputPrice)
		output := priceOr(override.OutputPrice, *units.OutputPrice)
		prices.InputPrice, prices.OutputPrice = &input, &output
		rates := textRates{
			inputRate:  toRate(input),
			outputRate: toRate(output),
			logContent: fmt.Sprintf("输入单价 %g / 百万 Token，输出单价 %g / 百万 Token（%s），分组倍率 %g", input, output, currency, groupRatio),
			logPrices:  &prices,
		}
		if cache == nil {
			if meta.FastRequested || meta.OutboundFast {
				rates.logContent += "\n" + version
			}
			return rates
		}
		// Blank Fast prices inherit the effective standard item, including inherited cache prices.
		read := priceOr(cache.ReadPrice, *units.InputPrice)
		write := priceOr(cache.WritePrice, *units.InputPrice)
		longWrite := priceOr(cache.LongWritePrice, write)
		if overrides := override.Cache; overrides != nil {
			read = priceOr(overrides.ReadPrice, read)
			write = priceOr(overrides.WritePrice, write)
			longWrite = priceOr(overrides.LongWritePrice, longWrite)
		}
		rates.cache = &textCachePrice{
			readRate: toRate(read), independent: cacheType == channeltype.CachePricingClaude,
		}
		prices.CacheReadPrice = &read
		highestInput := input
		if read > highestInput {
			highestInput = read
		}
		rates.logContent += fmt.Sprintf("\n缓存读取单价 %g / 百万 Token", read)
		if cacheType != channeltype.CachePricingRead {
			rates.cache.longWriteHours = 12
			if rates.cache.independent {
				rates.cache.longWriteHours = 1
			}
			rates.cache.writeRate, rates.cache.longWriteRate = toRate(write), toRate(longWrite)
			prices.CacheWritePrice, prices.CacheLongWritePrice = &write, &longWrite
			for _, unit := range []float64{write, longWrite} {
				if unit > highestInput {
					highestInput = unit
				}
			}
			rates.logContent += fmt.Sprintf("，缓存写入单价 %g / 百万 Token，%d 小时写入单价 %g / 百万 Token", write, rates.cache.longWriteHours, longWrite)
		}
		rates.cache.reservationRate = toRate(highestInput)
		rates.logContent += "\n" + version
		return rates
	}
	price := textPrice{textRates: build(model.FastPrices{})}
	if meta.OutboundFast && units.Fast != nil && (fixed || units.RequestPrice == nil) {
		fast := build(*units.Fast)
		price.fast = &fast
	}
	return price, nil
}

func priceOr(price *float64, fallback float64) float64 {
	if price != nil {
		return *price
	}
	return fallback
}

func validRate(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0)
}

func decimalRat(value float64) *big.Rat {
	// Parse the displayed decimal rather than its binary float approximation.
	number, _ := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
	return number
}

func (price textPrice) forUsage(meta *meta.Meta, usage *relaymodel.Usage, snapshot *model.LogBilling) (textRates, string) {
	snapshot.OutboundTier, snapshot.BilledTier = "standard", "standard"
	observed := "上游未确认"
	standard := false
	switch strings.ToLower(strings.TrimSpace(usage.ServiceTier)) {
	case "fast", "priority":
		observed = "Fast"
		snapshot.UpstreamTier = "fast"
	case "standard", "default":
		observed, standard = "标准", true
		snapshot.UpstreamTier = "standard"
	case "flex":
		observed, standard = "Flex", true
		snapshot.UpstreamTier = "standard"
	case "scale":
		observed = "Scale"
	case "ultrafast":
		observed = "Ultra Fast"
	}
	if !meta.FastRequested && !meta.OutboundFast && observed != "Fast" {
		return price.textRates, ""
	}
	outbound, billed := "标准", "标准"
	rates := price.textRates
	if meta.OutboundFast {
		outbound, snapshot.OutboundTier = "Fast", "fast"
		if !standard {
			billed, snapshot.BilledTier = "Fast", "fast"
			if price.fast != nil {
				rates = *price.fast
			}
		}
	}
	return rates, fmt.Sprintf("出站档位 %s，回包档位 %s，计费档位 %s", outbound, observed, billed)
}

func (price textPrice) reservation(inputTokens, maxOutputTokens, mode int) (money.Amount, error) {
	var input, output int64
	if price.requestRate == nil {
		_, _, _, _, buffer := config.LedgerOptions()
		if inputTokens < 0 || maxOutputTokens < 0 || buffer < 0 || int64(inputTokens) > math.MaxInt64-buffer {
			return 0, errors.New("estimated token counts are out of range")
		}
		input = int64(inputTokens) + buffer
		output = int64(maxOutputTokens)
		if output == 0 && mode != relaymode.Embeddings && mode != relaymode.Moderations {
			output = buffer
		}
	}
	total := price.textRates.estimate(input, output)
	if price.fast != nil {
		// Either set of prices may apply once the upstream reports its tier.
		if fast := price.fast.estimate(input, output); fast.Cmp(total) > 0 {
			total = fast
		}
	}
	return money.Ceil(total)
}

func (price textRates) estimate(input, output int64) *big.Rat {
	if price.requestRate != nil {
		return price.requestRate
	}
	inputRate := price.inputRate
	if price.cache != nil {
		inputRate = price.cache.reservationRate
	}
	total := tokenCost(input, inputRate)
	return total.Add(total, tokenCost(output, price.outputRate))
}

func (price textRates) settle(usage *relaymodel.Usage, snapshot *model.LogBilling) (amount money.Amount, details string, err error) {
	snapshot.Prices = price.logPrices
	if price.requestRate != nil {
		snapshot.Mode = "request"
		if usage.RequestIncomplete {
			snapshot.Status, snapshot.Note = "refunded", "请求未完成"
			return 0, "请求未完成，已退回预扣金额", nil
		}
		amount, err = money.Ceil(price.requestRate)
		return amount, "计费次数 1", err
	}
	snapshot.Mode = "tokens"
	input, output := int64(usage.PromptTokens), int64(usage.CompletionTokens)
	if input < 0 || output < 0 {
		return 0, "", errors.New("reported token counts cannot be negative")
	}
	total := tokenCost(output, price.outputRate)
	if cache := price.cache; cache != nil {
		read, write, longWrite, notes := cache.split(usage, snapshot)
		if !cache.independent {
			input -= read + write + longWrite
		}
		snapshot.InputTokens = int(input)
		total.Add(total, tokenCost(read, cache.readRate))
		details = fmt.Sprintf("普通输入 %d，缓存读取 %d，输出 %d Token", input, read, output)
		if cache.writeRate != nil {
			total.Add(total, tokenCost(write, cache.writeRate))
			total.Add(total, tokenCost(longWrite, cache.longWriteRate))
			snapshot.CacheLongWriteTTL = strconv.Itoa(cache.longWriteHours) + "h"
			details += fmt.Sprintf("，缓存写入 %d，%d 小时写入 %d Token", write, cache.longWriteHours, longWrite)
		}
		if notes != "" {
			snapshot.Note = notes
			details += "\n" + notes
		}
	}
	total.Add(total, tokenCost(input, price.inputRate))
	amount, err = money.Ceil(total)
	return amount, details, err
}

func (cache *textCachePrice) split(usage *relaymodel.Usage, snapshot *model.LogBilling) (read, write, longWrite int64, notes string) {
	var reported relaymodel.CacheUsage
	if usage.Cache != nil {
		reported = *usage.Cache
	} else if details := usage.PromptTokensDetails; details != nil && !cache.independent {
		reported.ReadTokens = details.CachedTokens
		if cache.writeRate != nil {
			reported.WriteTokens = details.CacheWriteTokens
			if writes := details.CacheWriteTokensDetails; writes != nil {
				reported.ShortWriteTokens, reported.LongWriteTokens = writes.Tokens30m, writes.Tokens12h
			}
		}
	}
	hasWrites := cache.writeRate != nil && (reported.WriteTokens != nil || reported.ShortWriteTokens != nil || reported.LongWriteTokens != nil)
	if reported.ReadTokens == nil && !hasWrites {
		if usage.Estimated {
			return 0, 0, 0, "上游未提供缓存明细，按估算用量和基础价结算"
		}
		return 0, 0, 0, "上游未提供缓存明细，按基础用量结算"
	}
	var messages []string
	if count := reported.ReadTokens; count != nil {
		if !cache.independent && (*count < 0 || int(*count) > usage.PromptTokens) {
			return 0, 0, 0, "缓存明细无效，按基础用量结算"
		}
		if *count < 0 {
			messages = append(messages, "缓存读取用量无效")
		} else {
			read = int64(*count)
			snapshot.CacheReadTokens = &read
		}
	}
	if !hasWrites {
		return read, 0, 0, strings.Join(messages, "；")
	}
	hasWrite, hasLongWrite := reported.ShortWriteTokens != nil, reported.LongWriteTokens != nil
	if hasWrite {
		write = int64(*reported.ShortWriteTokens)
	}
	if hasLongWrite {
		longWrite = int64(*reported.LongWriteTokens)
	}
	validSplit := write >= 0 && longWrite >= 0 && longWrite <= math.MaxInt64-write
	if total := reported.WriteTokens; total != nil && *total >= 0 {
		// Use the total once. Unspecified TTLs and unusable splits use the ordinary write rate.
		if !validSplit || write+longWrite > int64(*total) {
			longWrite = 0
			hasLongWrite = false
			messages = append(messages, "缓存写入时长明细无效，按写入总量结算")
		} else if write+longWrite < int64(*total) {
			messages = append(messages, "未区分时长的用量按普通缓存写入价结算")
		}
		write = int64(*total) - longWrite
		hasWrite = true
	} else if !validSplit || (reported.WriteTokens != nil && !hasWrite && !hasLongWrite) {
		write, longWrite = 0, 0
		hasWrite, hasLongWrite = false, false
		messages = append(messages, "缓存写入用量无效")
	}
	// Some OpenAI-format providers report raw cache prefixes. If these cannot
	// fit in the aggregate input, retain the read split and price the rest as input.
	if !cache.independent && write+longWrite > int64(usage.PromptTokens)-read {
		write, longWrite = 0, 0
		hasWrite, hasLongWrite = false, false
		messages = append(messages, "缓存读写超过输入总量，剩余输入按基础价结算")
	}
	if hasWrite {
		snapshot.CacheWriteTokens = &write
	}
	if hasLongWrite {
		snapshot.CacheLongWriteTokens = &longWrite
	}
	return read, write, longWrite, strings.Join(messages, "；")
}

func tokenCost(tokens int64, rate *big.Rat) *big.Rat {
	return new(big.Rat).Mul(big.NewRat(tokens, 1), rate)
}
