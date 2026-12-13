package model

import (
	"context"
	"encoding/json"

	"jiewai-api/relay/channeltype"
)

type ManagedChannel struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Type   int    `json:"type"`
	Status int    `json:"status"`
}

type ModelManagement struct {
	Channels []ManagedChannel `json:"channels"`
	Models   []ManagedModel   `json:"models"`
	Groups   []ModelGroup     `json:"groups"`
}

func GetModelManagement(ctx context.Context) (ModelManagement, error) {
	channels, err := ListManagedChannels(ctx)
	if err != nil {
		return ModelManagement{}, err
	}
	prices, err := readConfiguredModelPrices(DB.WithContext(ctx))
	if err != nil {
		return ModelManagement{}, err
	}
	groups, err := ListModelGroups(ctx)
	if err != nil {
		return ModelManagement{}, err
	}
	catalog := ModelManagement{
		Channels: make([]ManagedChannel, 0, len(channels)),
		Models:   make([]ManagedModel, 0),
		Groups:   groups,
	}
	names := make(map[string]struct{})
	for _, channel := range channels {
		catalog.Channels = append(catalog.Channels, ManagedChannel{ID: channel.Id, Name: channel.Name, Type: channel.Type, Status: channel.Status})
		models, err := channel.ManagedModels()
		if err != nil {
			return ModelManagement{}, err
		}
		for _, entry := range models {
			_, entry.Priced = prices[modelPriceKey(entry.Upstream, channel.Type)]
			catalog.Models = append(catalog.Models, entry)
			names[entry.Name] = struct{}{}
		}
	}
	for i := range catalog.Groups {
		group := &catalog.Groups[i]
		members := make([]string, 0, len(group.ModelNames))
		for _, name := range group.ModelNames {
			if _, exists := names[name]; exists {
				members = append(members, name)
			}
		}
		group.ModelNames = members
	}
	return catalog, nil
}

// ModelCatalogGroup is a public classification, not a user entitlement.
type ModelCatalogGroup struct {
	Name   string              `json:"name"`
	Models []ModelCatalogModel `json:"models"`
}

type ModelCatalogModel struct {
	Name     string                `json:"name"`
	Variants []ModelCatalogVariant `json:"variants"`
}

type ModelCatalogVariant struct {
	InputModalities  []string         `json:"input_modalities"`
	OutputModalities []string         `json:"output_modalities"`
	ReasoningEfforts []string         `json:"reasoning_efforts"`
	Prices           *ModelPriceRates `json:"prices,omitempty"`
}

func ListModelCatalog(ctx context.Context) ([]ModelCatalogGroup, error) {
	groups, err := ListModelGroups(ctx)
	if err != nil {
		return nil, err
	}
	catalog := make([]ModelCatalogGroup, len(groups))
	byAlias := make(map[string][]ModelCatalogVariant)
	for i, group := range groups {
		catalog[i] = ModelCatalogGroup{Name: group.Name, Models: make([]ModelCatalogModel, 0)}
		for _, name := range group.ModelNames {
			byAlias[name] = nil
		}
	}
	if len(byAlias) == 0 {
		return catalog, nil
	}

	db := credentialDB(DB).WithContext(ctx)
	var channels []Channel
	if err := db.Select("type", "models", "model_mapping", "model_settings").
		Where("status = ? AND type <> ?", ChannelStatusEnabled, channeltype.Proxy).Order("id ASC").Find(&channels).Error; err != nil {
		return nil, err
	}
	prices, err := readConfiguredModelPrices(db)
	if err != nil {
		return nil, err
	}
	type variantKey struct{ alias, parameters string }
	seenVariants := make(map[variantKey]bool)
	for i := range channels {
		channel := &channels[i]
		if !channeltype.IsValid(channel.Type) {
			continue
		}
		var settings map[string]storedModelSettings
		var mapping map[string]string
		// Channel.Models contains the published aliases. Do not read drafts or
		// use the administration inventory as a public response.
		for _, name := range splitChannelModels(channel.Models) {
			if _, grouped := byAlias[name]; !grouped {
				continue
			}
			if settings == nil {
				settings, err = channel.readModelSettings()
				if err != nil {
					return nil, err
				}
				mapping = channel.GetModelMapping()
			}
			upstream, _ := ResolveMappedModelName(name, mapping)
			entry := settings[name]
			variant := ModelCatalogVariant{}
			if caps := entry.Capabilities.forTarget(channel.Type, upstream); caps != nil {
				variant.InputModalities = caps.InputModalities
				variant.OutputModalities = caps.OutputModalities
				variant.ReasoningEfforts = caps.ReasoningEfforts
			}
			if rates, ok := prices[modelPriceKey(upstream, channel.Type)]; ok {
				variant.Prices = modelCatalogPrices(rates, channel.Type, upstream, entry.AllowFast)
			}
			encoded, err := json.Marshal(variant)
			if err != nil {
				return nil, err
			}
			key := variantKey{name, string(encoded)}
			if !seenVariants[key] {
				seenVariants[key] = true
				byAlias[name] = append(byAlias[name], variant)
			}
		}
	}

	for i, group := range groups {
		seenAliases := make(map[string]bool)
		for _, name := range group.ModelNames {
			if variants := byAlias[name]; len(variants) > 0 && !seenAliases[name] {
				seenAliases[name] = true
				catalog[i].Models = append(catalog[i].Models, ModelCatalogModel{Name: name, Variants: variants})
			}
		}
	}
	return catalog, nil
}

// modelCatalogPrices projects configured rates without advertising settings that
// are not applied on this binding. It does not calculate a charge.
func modelCatalogPrices(rates ModelPriceRates, channelType int, upstream string, allowFast bool) *ModelPriceRates {
	if channelType == channeltype.DeepL {
		if rates.TranslationPrice == nil {
			return nil
		}
		return &ModelPriceRates{TranslationPrice: rates.TranslationPrice}
	}

	hasRequestRate := rates.RequestPrice != nil
	rates.TranslationPrice = nil
	if !channeltype.SupportsRequestPricing(channelType) {
		rates.RequestPrice = nil
	}
	cacheType := channeltype.CachePricingType(channelType, upstream)
	rates.Cache = modelCatalogCache(rates.Cache, cacheType)
	if rates.Cache == nil {
		cacheType = ""
	}
	allowFast = allowFast && channeltype.SupportsFastPricing(channelType)
	if allowFast {
		rates.Fast = modelCatalogFast(rates.Fast, cacheType)
	} else {
		rates.Fast = nil
	}
	// The text relay uses context price intervals only without an active
	// per-request rate. Copy overrides so projection cannot change saved rates.
	if hasRequestRate || !channeltype.SupportsContextPricing(channelType) {
		rates.ContextTiers = nil
	} else if len(rates.ContextTiers) > 0 {
		rates.ContextTiers = append([]ContextPriceTier(nil), rates.ContextTiers...)
		for i := range rates.ContextTiers {
			tier := &rates.ContextTiers[i]
			tier.Cache = modelCatalogCache(tier.Cache, cacheType)
			if allowFast {
				tier.Fast = modelCatalogFast(tier.Fast, cacheType)
			} else {
				tier.Fast = nil
			}
		}
	}
	if !rates.hasBasePrices() {
		return nil
	}
	return &rates
}

func modelCatalogFast(prices *FastPrices, cacheType string) *FastPrices {
	if prices == nil {
		return nil
	}
	fast := *prices
	fast.Cache = modelCatalogCache(fast.Cache, cacheType)
	return &fast
}

func modelCatalogCache(prices *CachePrices, cacheType string) *CachePrices {
	if prices == nil || cacheType == "" {
		return nil
	}
	if cacheType == channeltype.CachePricingRead {
		return &CachePrices{ReadPrice: prices.ReadPrice}
	}
	return prices
}
