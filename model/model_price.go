package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/relaymode"
)

const (
	modelPricesOption      = "ModelPrices"
	modelTokenPricesOption = "ModelTokenPrices"
	TokensPerMillion       = 1_000_000
	maxContextInputTokens  = 1<<53 - 1 // JavaScript's largest safe integer.
)

var (
	ErrInvalidModelPrice       = errors.New("请输入大于或等于 0 的有效单价。")
	ErrUnsupportedPricing      = errors.New("该渠道不支持所选计费方式或缓存项目。")
	ErrModelNotEnabled         = errors.New("该模型已停用或未接入渠道。")
	ErrModelPriceChanged       = errors.New("模型价格已更新，请重新加载后重试。")
	ErrModelPriceNotConfigured = errors.New("model price is not configured")

	modelPriceWriteMu sync.Mutex
	modelPricesMu     sync.RWMutex
	modelPrices       map[string]ModelPriceRates
)

type CachePrices struct {
	ReadPrice      *float64 `json:"read_price,omitempty"`
	WritePrice     *float64 `json:"write_price,omitempty"`
	LongWritePrice *float64 `json:"long_write_price,omitempty"`
}

type FastPrices struct {
	InputPrice   *float64     `json:"input_price,omitempty"`
	OutputPrice  *float64     `json:"output_price,omitempty"`
	RequestPrice *float64     `json:"request_price,omitempty"`
	Cache        *CachePrices `json:"cache,omitempty"`
}

type TokenPrices struct {
	InputPrice   *float64     `json:"input_price,omitempty"`
	OutputPrice  *float64     `json:"output_price,omitempty"`
	RequestPrice *float64     `json:"request_price,omitempty"`
	Cache        *CachePrices `json:"cache,omitempty"`
	Fast         *FastPrices  `json:"fast,omitempty"`
}

type ContextPriceTier struct {
	MinInputTokens int64        `json:"min_input_tokens"`
	InputPrice     *float64     `json:"input_price,omitempty"`
	OutputPrice    *float64     `json:"output_price,omitempty"`
	Cache          *CachePrices `json:"cache,omitempty"`
	Fast           *FastPrices  `json:"fast,omitempty"`
}

func (tier *ContextPriceTier) UnmarshalJSON(data []byte) error {
	type tierFields ContextPriceTier
	var input struct {
		tierFields
		Fast *struct {
			InputPrice  *float64     `json:"input_price"`
			OutputPrice *float64     `json:"output_price"`
			Cache       *CachePrices `json:"cache"`
		} `json:"fast"`
	}
	// Interval overrides are token rates. Reject unknown fields, including a
	// request_price field in either the interval itself or its Fast prices.
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	if fast := input.Fast; fast != nil {
		input.tierFields.Fast = &FastPrices{InputPrice: fast.InputPrice, OutputPrice: fast.OutputPrice, Cache: fast.Cache}
	}
	*tier = ContextPriceTier(input.tierFields)
	return nil
}

type ModelPriceRates struct {
	TokenPrices
	ImagePrice         *float64           `json:"image_price,omitempty"`
	SpeechPrice        *float64           `json:"speech_price,omitempty"`
	TranscriptionPrice *float64           `json:"transcription_price,omitempty"`
	TranslationPrice   *float64           `json:"translation_price,omitempty"`
	ContextTiers       []ContextPriceTier `json:"context_tiers,omitempty"`
}

type ModelPrice struct {
	ModelName              string `json:"model_name"`
	ChannelType            int    `json:"channel_type"`
	CacheType              string `json:"cache_type,omitempty"`
	SupportsRequestPrice   bool   `json:"supports_request_price,omitempty"`
	SupportsFastPrice      bool   `json:"supports_fast_price,omitempty"`
	SupportsContextPricing bool   `json:"supports_context_pricing,omitempty"`
	FastEnabled            bool   `json:"fast_enabled,omitempty"`
	DefaultPriceType       string `json:"default_price_type,omitempty"`
	Version                string `json:"version,omitempty"`
	ModelPriceRates
}

func validOptionalPrices(values ...*float64) bool {
	for _, value := range values {
		if value != nil && !(*value >= 0 && !math.IsInf(*value, 0)) {
			return false
		}
	}
	return true
}

func (prices *CachePrices) valid() bool {
	return prices == nil || validOptionalPrices(prices.ReadPrice, prices.WritePrice, prices.LongWritePrice)
}

func (prices TokenPrices) valid() bool {
	if (prices.InputPrice == nil) != (prices.OutputPrice == nil) ||
		!validOptionalPrices(prices.InputPrice, prices.OutputPrice, prices.RequestPrice) || !prices.Cache.valid() {
		return false
	}
	if prices.Cache != nil && (prices.InputPrice == nil || prices.RequestPrice != nil) {
		return false
	}
	fast := prices.Fast
	if fast == nil {
		return true
	}
	if prices.RequestPrice != nil {
		return fast.InputPrice == nil && fast.OutputPrice == nil && fast.Cache == nil && validOptionalPrices(fast.RequestPrice)
	}
	return prices.InputPrice != nil && fast.RequestPrice == nil && (fast.Cache == nil || prices.Cache != nil) &&
		validOptionalPrices(fast.InputPrice, fast.OutputPrice) && fast.Cache.valid()
}

func (prices *CachePrices) supported(cacheType string) bool {
	return prices == nil || cacheType != "" &&
		(cacheType != channeltype.CachePricingRead || prices.WritePrice == nil && prices.LongWritePrice == nil)
}

func (prices *FastPrices) supported(fastSupported bool, cacheType string) bool {
	return prices == nil || fastSupported && prices.Cache.supported(cacheType)
}

func validContextTiers(tiers []ContextPriceTier) bool {
	var previousMin int64
	for _, tier := range tiers {
		if tier.MinInputTokens <= previousMin || tier.MinInputTokens > maxContextInputTokens ||
			!validOptionalPrices(tier.InputPrice, tier.OutputPrice) || !tier.Cache.valid() {
			return false
		}
		if fast := tier.Fast; fast != nil && (fast.RequestPrice != nil ||
			!validOptionalPrices(fast.InputPrice, fast.OutputPrice) || !fast.Cache.valid()) {
			return false
		}
		previousMin = tier.MinInputTokens
	}
	return true
}

func supportsContextTiers(tiers []ContextPriceTier, channelType int, modelName string) bool {
	if len(tiers) == 0 {
		return true
	}
	if !channeltype.SupportsContextPricing(channelType) {
		return false
	}
	cacheType := channeltype.CachePricingType(channelType, modelName)
	fastSupported := channeltype.SupportsFastPricing(channelType)
	for _, tier := range tiers {
		if !tier.Cache.supported(cacheType) || !tier.Fast.supported(fastSupported, cacheType) {
			return false
		}
	}
	return true
}

func (prices ModelPriceRates) hasBasePrices() bool {
	return prices.TokenPrices != (TokenPrices{}) || prices.ImagePrice != nil || prices.SpeechPrice != nil ||
		prices.TranscriptionPrice != nil || prices.TranslationPrice != nil
}

func (prices ModelPriceRates) validRates() bool {
	return prices.TokenPrices.valid() && validContextTiers(prices.ContextTiers) &&
		validOptionalPrices(prices.ImagePrice, prices.SpeechPrice, prices.TranscriptionPrice, prices.TranslationPrice)
}

func (prices ModelPriceRates) valid() bool {
	// Context intervals inherit the input/output pair, even if request pricing
	// is currently selected for generation.
	return prices.hasBasePrices() && prices.validRates() && (len(prices.ContextTiers) == 0 || prices.InputPrice != nil)
}

func (prices ModelPriceRates) Version() string {
	// Published prices are immutable. Missing price fields are distinct from zero.
	encoded, _ := json.Marshal(prices)
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

func modelPriceKey(name string, channelType int) string {
	return strconv.Itoa(channelType) + ":" + name
}

func GetModelPriceRates(name string, channelType int) (ModelPriceRates, bool) {
	modelPricesMu.RLock()
	defer modelPricesMu.RUnlock()
	prices, ok := modelPrices[modelPriceKey(name, channelType)]
	return prices, ok
}

func (channel *Channel) hasModelPrice(name string, mode int, prices map[string]ModelPriceRates) bool {
	mappedName, _ := ResolveMappedModelName(name, channel.GetModelMapping())
	rates := prices[modelPriceKey(mappedName, channel.Type)]
	switch mode {
	case relaymode.ImagesGenerations:
		return rates.ImagePrice != nil
	case relaymode.AudioSpeech:
		return rates.SpeechPrice != nil
	case relaymode.AudioTranscription, relaymode.AudioTranslation:
		return rates.TranscriptionPrice != nil
	}
	if channel.Type == channeltype.DeepL {
		return rates.TranslationPrice != nil
	}
	return rates.InputPrice != nil || rates.RequestPrice != nil && channeltype.SupportsTextRequestPrice(mode, channel.Type)
}

func decodeModelPrices(value string) (map[string]ModelPriceRates, error) {
	prices := make(map[string]ModelPriceRates)
	if value != "" {
		if err := json.Unmarshal([]byte(value), &prices); err != nil {
			return nil, err
		}
	}
	if prices == nil {
		return nil, ErrInvalidModelPrice
	}
	for key, price := range prices {
		if !price.valid() {
			return nil, ErrInvalidModelPrice
		}
		if len(price.ContextTiers) == 0 {
			continue
		}
		channel, modelName, _ := strings.Cut(key, ":")
		channelType, err := strconv.Atoi(channel)
		if err != nil || modelName == "" {
			return nil, ErrInvalidModelPrice
		}
		if !supportsContextTiers(price.ContextTiers, channelType, modelName) {
			return nil, ErrUnsupportedPricing
		}
	}
	return prices, nil
}

func replaceModelPrices(prices map[string]ModelPriceRates) {
	modelPricesMu.Lock()
	defer modelPricesMu.Unlock()
	modelPrices = prices
}

func defaultModelPriceType(name string, channelType int) string {
	if channelType == channeltype.DeepL {
		return "translation"
	}
	if _, image := billingratio.ImageGenerationAmounts[name]; image {
		return "image"
	}
	switch name {
	case "whisper-1":
		return "transcription"
	case "tts-1", "tts-1-1106", "tts-1-hd", "tts-1-hd-1106":
		return "speech"
	}
	return ""
}

func pricingModels(db *gorm.DB, includeInactive bool, channelID int) ([]ModelPrice, error) {
	var channels []Channel
	query := db.Select("id", "type", "status", "models", "model_mapping", "draft_models", "model_settings", "config", "system_prompt").
		Where("type <> ?", channeltype.Proxy)
	if !includeInactive {
		query = query.Where("status = ?", ChannelStatusEnabled)
	}
	if channelID != 0 {
		query = query.Where("id = ?", channelID)
	}
	if err := query.Find(&channels).Error; err != nil {
		return nil, err
	}
	models := make([]ModelPrice, 0)
	modelIndices := make(map[string]int)
	for i := range channels {
		channel := &channels[i]
		entries, err := channel.ManagedModels()
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !includeInactive && !entry.Enabled {
				continue
			}
			fastEnabled := entry.SupportsFast && entry.AllowFast && channel.Status == ChannelStatusEnabled
			key := modelPriceKey(entry.Upstream, channel.Type)
			if index, ok := modelIndices[key]; ok {
				models[index].FastEnabled = models[index].FastEnabled || fastEnabled
				continue
			}
			modelIndices[key] = len(models)
			priceType := defaultModelPriceType(entry.Upstream, channel.Type)
			if priceType == "" {
				priceType = defaultModelPriceType(entry.Name, channel.Type)
			}
			models = append(models, ModelPrice{
				ModelName: entry.Upstream, ChannelType: channel.Type, DefaultPriceType: priceType,
				CacheType:              channeltype.CachePricingType(channel.Type, entry.Upstream),
				SupportsRequestPrice:   channeltype.SupportsRequestPricing(channel.Type),
				SupportsFastPrice:      entry.SupportsFast,
				SupportsContextPricing: channeltype.SupportsContextPricing(channel.Type),
				FastEnabled:            fastEnabled,
			})
		}
	}
	return models, nil
}

func GetModelPrices() ([]ModelPrice, error) {
	return getModelPrices(DB, false)
}

func GetManagedModelPrices(ctx context.Context) ([]ModelPrice, error) {
	return getModelPrices(DB.WithContext(ctx), true)
}

func getModelPrices(db *gorm.DB, includeInactive bool) ([]ModelPrice, error) {
	models, err := pricingModels(db, includeInactive, 0)
	if err != nil {
		return nil, err
	}
	prices, err := readConfiguredModelPrices(db)
	if err != nil {
		return nil, err
	}
	for i := range models {
		row := &models[i]
		if rates, ok := prices[modelPriceKey(row.ModelName, row.ChannelType)]; ok {
			row.ModelPriceRates = rates
			row.Version = rates.Version()
		}
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].ModelName == models[j].ModelName {
			return models[i].ChannelType < models[j].ChannelType
		}
		return models[i].ModelName < models[j].ModelName
	})
	return models, nil
}

func UpdateModelPrice(row ModelPrice, expectedVersion *string) (ModelPrice, error) {
	return updateModelPrice(DB, row, expectedVersion, 0)
}

func UpdateManagedModelPrice(ctx context.Context, channelID int, row ModelPrice, expectedVersion *string) (ModelPrice, error) {
	return updateModelPrice(DB.WithContext(ctx), row, expectedVersion, channelID)
}

func updateModelPrice(db *gorm.DB, row ModelPrice, expectedVersion *string, channelID int) (ModelPrice, error) {
	if (!row.hasBasePrices() && row.ContextTiers == nil) || !row.validRates() {
		return ModelPrice{}, ErrInvalidModelPrice
	}
	if row.ChannelType == channeltype.DeepL {
		if row.TranslationPrice == nil || row.TokenPrices != (TokenPrices{}) || len(row.ContextTiers) != 0 ||
			row.ImagePrice != nil || row.SpeechPrice != nil || row.TranscriptionPrice != nil {
			return ModelPrice{}, ErrUnsupportedPricing
		}
	} else if row.TranslationPrice != nil {
		return ModelPrice{}, ErrUnsupportedPricing
	}
	models, err := pricingModels(db, channelID != 0, channelID)
	if err != nil {
		return ModelPrice{}, err
	}
	for _, enabled := range models {
		if enabled.ModelName != row.ModelName || enabled.ChannelType != row.ChannelType {
			continue
		}
		if row.RequestPrice != nil && !enabled.SupportsRequestPrice ||
			!row.Cache.supported(enabled.CacheType) || !row.Fast.supported(enabled.SupportsFastPrice, enabled.CacheType) {
			return ModelPrice{}, ErrUnsupportedPricing
		}
		enabled.ModelPriceRates = row.ModelPriceRates
		if err := saveModelPrice(db, &enabled, expectedVersion); err != nil {
			return ModelPrice{}, err
		}
		return enabled, nil
	}
	return ModelPrice{}, ErrModelNotEnabled
}

func readConfiguredModelPrices(db *gorm.DB) (map[string]ModelPriceRates, error) {
	var option Option
	if err := db.Find(&option, Option{Key: modelPricesOption}).Error; err != nil {
		return nil, err
	}
	return decodeStoredModelPrices(db, option.Value)
}

func decodeStoredModelPrices(db *gorm.DB, value string) (map[string]ModelPriceRates, error) {
	if value == "" {
		var legacy Option
		if err := db.Find(&legacy, Option{Key: modelTokenPricesOption}).Error; err != nil {
			return nil, err
		}
		value = legacy.Value
	}
	return decodeModelPrices(value)
}

func saveModelPrice(db *gorm.DB, row *ModelPrice, expectedVersion *string) error {
	modelPriceWriteMu.Lock()
	defer modelPriceWriteMu.Unlock()

	var option Option
	query := db.Where(Option{Key: modelPricesOption}).Find(&option)
	if query.Error != nil {
		return query.Error
	}
	prices, err := decodeStoredModelPrices(db, option.Value)
	if err != nil {
		return err
	}
	key := modelPriceKey(row.ModelName, row.ChannelType)
	current, configured := prices[key]
	if expectedVersion != nil {
		version := ""
		if configured {
			version = current.Version()
		}
		if *expectedVersion != version {
			return ErrModelPriceChanged
		}
	}
	if next := row.TokenPrices; next != (TokenPrices{}) {
		if next.InputPrice == nil {
			next.InputPrice, next.OutputPrice = current.InputPrice, current.OutputPrice
		}
		current.TokenPrices = next
	}
	if row.ContextTiers != nil {
		current.ContextTiers = append([]ContextPriceTier(nil), row.ContextTiers...)
	}
	if row.ImagePrice != nil {
		current.ImagePrice = row.ImagePrice
	}
	if row.SpeechPrice != nil {
		current.SpeechPrice = row.SpeechPrice
	}
	if row.TranscriptionPrice != nil {
		current.TranscriptionPrice = row.TranscriptionPrice
	}
	if row.TranslationPrice != nil {
		current.TranslationPrice = row.TranslationPrice
	}
	if !current.valid() {
		return ErrInvalidModelPrice
	}
	if !supportsContextTiers(current.ContextTiers, row.ChannelType, row.ModelName) {
		return ErrUnsupportedPricing
	}
	prices[key] = current
	encoded, err := json.Marshal(prices)
	if err != nil {
		return err
	}
	if query.RowsAffected == 0 {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: modelPricesOption}).Error; err != nil {
			return err
		}
	}
	if value := string(encoded); value != option.Value {
		// Preserve concurrent edits made by other instances sharing the options table.
		result := db.Model(&Option{}).Where(Option{Key: modelPricesOption}).Where("value = ?", option.Value).Update("value", value)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrModelPriceChanged
		}
	}
	row.ModelPriceRates = current
	row.Version = current.Version()
	replaceModelPrices(prices)
	return nil
}
