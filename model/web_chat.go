package model

import (
	"context"
	"database/sql"
	"errors"
	"math/rand"
	"sort"
	"strings"

	"gorm.io/gorm"

	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/relaymode"
)

var ErrNoWebChatChannel = errors.New("no eligible web chat channel")

// General Chat mode support is not proof that an adaptor emits compatible Chat SSE.
var webChatChannelTypes = []int{channeltype.OpenAI, channeltype.OpenAICompatible}

type webChatCandidate struct {
	alias   string
	channel *Channel
}

// IsWebChatModelAlias validates an alias as sent, without normalizing it.
func IsWebChatModelAlias(alias string) bool {
	return strings.TrimSpace(alias) == alias && validManagedModelAlias(alias)
}

// ListWebChatModels returns the distinct eligible aliases in the account's live group.
func ListWebChatModels(ctx context.Context, group string) ([]string, error) {
	candidates, err := findWebChatCandidates(ctx, group, "", 0)
	if err != nil {
		return nil, err
	}
	aliases := make([]string, 0)
	seen := make(map[string]bool)
	for _, candidate := range candidates {
		if !seen[candidate.alias] {
			seen[candidate.alias] = true
			aliases = append(aliases, candidate.alias)
		}
	}
	sort.Strings(aliases)
	return aliases, nil
}

// SelectWebChatChannel selects from the highest eligible priority, randomly among ties.
// For a retry, excludeID is the channel which just failed; zero excludes none.
func SelectWebChatChannel(ctx context.Context, group, alias string, excludeID int) (*Channel, error) {
	if !IsWebChatModelAlias(alias) {
		return nil, ErrNoWebChatChannel
	}
	candidates, err := findWebChatCandidates(ctx, group, alias, excludeID)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ErrNoWebChatChannel
	}
	priority := candidates[0].channel.GetPriority()
	end := 1
	for end < len(candidates) && candidates[end].channel.GetPriority() == priority {
		end++
	}
	return candidates[rand.Intn(end)].channel, nil
}

func findWebChatCandidates(ctx context.Context, group, alias string, excludeID int) ([]webChatCandidate, error) {
	if group == "" {
		return nil, nil
	}
	var abilities []Ability
	var channels []*Channel
	var prices map[string]ModelPriceRates
	// Read the Ability, channel and price rows from one live snapshot. Separate
	// queries avoid repeating the channel's settings JSON for every alias.
	err := credentialDB(DB).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		groupCol := tx.Statement.Quote("group")
		enabled := tx.Model(&Ability{}).Where(groupCol+" = ? AND enabled = ?", group, true)
		if alias != "" {
			enabled = enabled.Where("model = ?", alias)
		}
		if excludeID != 0 {
			enabled = enabled.Where("channel_id <> ?", excludeID)
		}
		if err := enabled.Session(&gorm.Session{}).Select("group", "model", "channel_id", "enabled").Find(&abilities).Error; err != nil || len(abilities) == 0 {
			return err
		}
		query := tx.Where("status = ? AND type IN ? AND id IN (?)", ChannelStatusEnabled, webChatChannelTypes, enabled.Select("channel_id"))
		if alias == "" {
			// The listing never needs the channel credentials or adaptor config.
			query = query.Select("id", "type", "status", "group", "models", "model_mapping", "model_settings")
		} else {
			query = query.Order("COALESCE(priority, 0) DESC")
		}
		if err := query.Find(&channels).Error; err != nil || len(channels) == 0 {
			return err
		}
		var err error
		prices, err = readConfiguredModelPrices(tx)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errors.New("failed to load web chat model eligibility")
	}

	// SQL equality can be case-insensitive. Verify the actual ability and
	// current channel membership byte-for-byte before trusting a candidate.
	enabledAliases := make(map[int]map[string]bool)
	for _, ability := range abilities {
		if !ability.Enabled || ability.Group != group || ability.Model == "" || (alias != "" && ability.Model != alias) {
			continue
		}
		if enabledAliases[ability.ChannelId] == nil {
			enabledAliases[ability.ChannelId] = make(map[string]bool)
		}
		enabledAliases[ability.ChannelId][ability.Model] = true
	}
	var candidates []webChatCandidate
	for _, channel := range channels {
		aliases := enabledAliases[channel.Id]
		if len(aliases) == 0 || !webChatContains(strings.Split(channel.Group, ","), group) {
			continue
		}
		settings, err := channel.readModelSettings()
		if err != nil || len(settings) == 0 {
			continue
		}
		mapping := channel.GetModelMapping()
		for _, name := range splitChannelModels(channel.Models) {
			if !aliases[name] || !IsWebChatModelAlias(name) {
				continue
			}
			upstream, _ := ResolveMappedModelName(name, mapping)
			caps := settings[name].Capabilities.forTarget(channel.Type, upstream)
			if caps == nil || !webChatContains(caps.InputModalities, "text") || !webChatContains(caps.OutputModalities, "text") {
				continue
			}
			if _, ok := webChatTextPrice(prices, upstream, channel.Type); ok {
				candidates = append(candidates, webChatCandidate{alias: name, channel: channel})
			}
		}
	}
	return candidates, nil
}

func webChatContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func webChatTextPrice(prices map[string]ModelPriceRates, mappedName string, channelType int) (ModelPriceRates, bool) {
	rates := prices[modelPriceKey(mappedName, channelType)]
	return rates, (rates.InputPrice != nil && rates.OutputPrice != nil) ||
		(rates.RequestPrice != nil && channeltype.SupportsTextRequestPrice(relaymode.ChatCompletions, channelType))
}

// GetWebChatModelPriceRates re-reads the same live price store before reserving
// wallet funds, so a stale relay cache cannot supply a deleted or old price.
func GetWebChatModelPriceRates(ctx context.Context, mappedName string, channelType int) (ModelPriceRates, error) {
	supported := false
	for _, allowed := range webChatChannelTypes {
		if channelType == allowed {
			supported = true
			break
		}
	}
	if !supported || mappedName == "" {
		return ModelPriceRates{}, ErrModelPriceNotConfigured
	}
	prices, err := readConfiguredModelPrices(credentialDB(DB).WithContext(ctx))
	if ctx.Err() != nil {
		return ModelPriceRates{}, ctx.Err()
	}
	if err != nil {
		return ModelPriceRates{}, ErrInvalidModelPrice
	}
	if rates, ok := webChatTextPrice(prices, mappedName, channelType); ok {
		return rates, nil
	}
	return ModelPriceRates{}, ErrModelPriceNotConfigured
}
