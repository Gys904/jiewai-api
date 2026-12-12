package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"

	"jiewai-api/common/logger"
	"jiewai-api/relay/channeltype"
)

const (
	maxManagedModelAlias    = 191
	maxManagedModelUpstream = 255
	maxManagedModelImport   = 2000
	maxChannelModelMapping  = 1024
)

var (
	ErrInvalidManagedModel         = errors.New("模型名称、上游模型或映射无效。")
	ErrManagedModelConflict        = errors.New("模型名称已存在或模型已更新，请重新加载后重试。")
	ErrManagedModelPriceRequired   = errors.New("请先为该上游模型配置价格。")
	ErrManagedModelFastUnsupported = errors.New("该渠道的协议不支持 Fast。")
)

type ModelSettings struct {
	AllowFast    bool   `json:"allow_fast"`
	SystemPrompt string `json:"system_prompt"`
}

type ManagedModel struct {
	ChannelID    int    `json:"channel_id"`
	Name         string `json:"name"`
	Upstream     string `json:"upstream"`
	Enabled      bool   `json:"enabled"`
	Version      string `json:"version"`
	Priced       bool   `json:"priced"`
	SupportsFast bool   `json:"supports_fast"`
	ModelSettings
	Capabilities        *ModelCapabilities `json:"capabilities,omitempty"`
	ChatReasoningLevels []string           `json:"chat_reasoning_levels,omitempty"`
}

type ManagedModelInput struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream"`
}

type ManagedModelUpdate struct {
	ManagedModelInput
	OriginalName    string          `json:"original_name"`
	Enabled         bool            `json:"enabled"`
	ExpectedVersion string          `json:"expected_version"`
	AllowFast       *bool           `json:"allow_fast"`
	SystemPrompt    *string         `json:"system_prompt"`
	Capabilities    json.RawMessage `json:"capabilities,omitempty"` // nil preserves; JSON null clears
}

type channelModelState struct {
	channelType int
	active      []string
	mapping     map[string]string
	drafts      map[string]string
	settings    map[string]storedModelSettings
}

func (channel *Channel) legacyModelSettings(config ChannelConfig) ModelSettings {
	settings := ModelSettings{AllowFast: config.AllowFast && channeltype.SupportsFastPricing(channel.Type)}
	if channel.SystemPrompt != nil {
		settings.SystemPrompt = *channel.SystemPrompt
	}
	return settings
}

func (channel *Channel) readModelSettings() (map[string]storedModelSettings, error) {
	settings := make(map[string]storedModelSettings)
	if channel.ModelSettingsJSON != "" {
		if err := json.Unmarshal([]byte(channel.ModelSettingsJSON), &settings); err != nil || settings == nil {
			return nil, errors.New("invalid stored model settings")
		}
	}
	return settings, nil
}

func (channel *Channel) GetModelSettings(name string, config ChannelConfig) ModelSettings {
	if name == "" || channel.Type == channeltype.Proxy {
		return ModelSettings{}
	}
	if channel.ModelSettingsJSON == "" {
		return channel.legacyModelSettings(config)
	}
	values, err := channel.readModelSettings()
	if err != nil {
		logger.SysError(fmt.Sprintf("invalid stored model settings for channel %d", channel.Id))
		return ModelSettings{}
	}
	settings := values[name].ModelSettings
	settings.AllowFast = settings.AllowFast && channeltype.SupportsFastPricing(channel.Type)
	return settings
}

func (channel *Channel) readManagedModels() (channelModelState, error) {
	settings, err := channel.readModelSettings()
	if err != nil {
		return channelModelState{}, err
	}
	state := channelModelState{
		channelType: channel.Type,
		active:      splitChannelModels(channel.Models),
		mapping:     channel.GetModelMapping(),
		settings:    settings,
	}
	if channel.DraftModels != "" {
		if err := json.Unmarshal([]byte(channel.DraftModels), &state.drafts); err != nil {
			return channelModelState{}, errors.New("invalid stored draft models")
		}
	}
	if state.mapping == nil {
		state.mapping = make(map[string]string)
	}
	if state.drafts == nil {
		state.drafts = make(map[string]string)
	}
	delete(state.mapping, "")
	delete(state.drafts, "")
	if channel.ModelSettingsJSON == "" {
		// Copy legacy defaults to existing models on the first managed write.
		config, _ := channel.LoadConfig()
		defaults := channel.legacyModelSettings(config)
		if defaults != (ModelSettings{}) {
			for name := range state.entries() {
				state.settings[name] = storedModelSettings{ModelSettings: defaults}
			}
		}
	}
	return state, nil
}

func (state channelModelState) entries() map[string]ManagedModel {
	entries := make(map[string]ManagedModel, len(state.active)+len(state.mapping)+len(state.drafts))
	for name := range state.mapping {
		upstream, _ := ResolveMappedModelName(name, state.mapping)
		entries[name] = ManagedModel{Name: name, Upstream: upstream}
	}
	for name := range state.drafts {
		upstream, _ := ResolveMappedModelName(name, state.drafts)
		entries[name] = ManagedModel{Name: name, Upstream: upstream}
	}
	for _, name := range state.active {
		upstream, _ := ResolveMappedModelName(name, state.mapping)
		entries[name] = ManagedModel{Name: name, Upstream: upstream, Enabled: true}
	}
	for name, entry := range entries {
		settings := state.settings[name]
		entry.ModelSettings = settings.ModelSettings
		entry.Capabilities = settings.Capabilities.forTarget(state.channelType, entry.Upstream)
		entries[name] = entry
	}
	return entries
}

// ManagedModels reports per-channel model intent. The catalog fills pricing from its price snapshot.
func (channel *Channel) ManagedModels() ([]ManagedModel, error) {
	state, err := channel.readManagedModels()
	if err != nil {
		return nil, err
	}
	entries := state.entries()
	models := make([]ManagedModel, 0, len(entries))
	for _, entry := range entries {
		entry.ChannelID = channel.Id
		entry.SupportsFast = channeltype.SupportsFastPricing(channel.Type)
		entry.ChatReasoningLevels = channel.verifiedChatReasoningLevels(entry.Upstream)
		entry.Version = channel.managedModelVersion(entry)
		models = append(models, entry)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })
	return models, nil
}

func (channel *Channel) managedModelVersion(entry ManagedModel) string {
	value := fmt.Sprintf("%d/%d/%t/%q/%q/%t/%q", channel.Id, channel.Type, entry.Enabled, entry.Name, entry.Upstream,
		entry.AllowFast, entry.SystemPrompt)
	if entry.Capabilities != nil {
		encoded, _ := json.Marshal(entry.Capabilities)
		value += "/" + string(encoded)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func (channel *Channel) expectedManagedModel(entries map[string]ManagedModel, name, version string) (ManagedModel, error) {
	entry, exists := entries[name]
	if !exists {
		return ManagedModel{}, gorm.ErrRecordNotFound
	}
	if version != channel.managedModelVersion(entry) {
		return ManagedModel{}, ErrManagedModelConflict
	}
	return entry, nil
}

func validManagedModelAlias(name string) bool {
	return !strings.Contains(name, ",") && validManagedModelName(name, maxManagedModelAlias)
}

func validManagedModelName(name string, limit int) bool {
	return strings.TrimSpace(name) != "" && utf8.ValidString(name) &&
		utf8.RuneCountInString(name) <= limit && strings.IndexFunc(name, unicode.IsControl) < 0
}

func ImportManagedModels(ctx context.Context, channelID int, inputs []ManagedModelInput) error {
	if len(inputs) == 0 || len(inputs) > maxManagedModelImport {
		return ErrInvalidManagedModel
	}
	return writeManagedModels(ctx, channelID, func(_ *gorm.DB, _ *Channel, state *channelModelState) error {
		entries := state.entries()
		for _, input := range inputs {
			name := strings.TrimSpace(input.Name)
			upstream := strings.TrimSpace(input.Upstream)
			if entry, exists := entries[name]; exists {
				if entry.Upstream != upstream {
					return ErrManagedModelConflict
				}
				continue
			}
			if !validManagedModelAlias(name) || !validManagedModelName(upstream, maxManagedModelUpstream) {
				return ErrInvalidManagedModel
			}
			state.drafts[name] = upstream
			state.clearCapabilities(name) // A legacy allowlist edit may have left orphaned settings.
			entries[name] = ManagedModel{Name: name, Upstream: upstream}
		}
		return nil
	})
}

func UpdateManagedModel(ctx context.Context, channelID int, update ManagedModelUpdate) error {
	if update.OriginalName == "" || update.ExpectedVersion == "" {
		return ErrInvalidManagedModel
	}
	return writeManagedModels(ctx, channelID, func(tx *gorm.DB, channel *Channel, state *channelModelState) error {
		entries := state.entries()
		current, err := channel.expectedManagedModel(entries, update.OriginalName, update.ExpectedVersion)
		if err != nil {
			return err
		}
		next := current
		next.Name, next.Upstream, next.Enabled = update.Name, update.Upstream, update.Enabled
		if update.AllowFast != nil {
			if *update.AllowFast && !channeltype.SupportsFastPricing(channel.Type) {
				return ErrManagedModelFastUnsupported
			}
			next.AllowFast = *update.AllowFast
		}
		if update.SystemPrompt != nil {
			next.SystemPrompt = *update.SystemPrompt
		}
		// Preserve exact legacy names when the corresponding field was left alone.
		if next.Name != current.Name {
			next.Name = strings.TrimSpace(next.Name)
		}
		if next.Upstream != current.Upstream {
			next.Upstream = strings.TrimSpace(next.Upstream)
		}
		retargeting := next.Upstream != current.Upstream
		if update.Capabilities != nil {
			next.Capabilities, err = parseModelCapabilities(update.Capabilities, channel, next.Upstream)
			if err != nil {
				return err
			}
		} else if retargeting {
			next.Capabilities = nil
		}
		if reflect.DeepEqual(next, current) {
			if update.Capabilities != nil && next.Capabilities == nil {
				// A clear must also remove an old declaration hidden by a stale binding.
				state.clearCapabilities(current.Name)
			}
			return nil
		}

		enabling := next.Enabled && !current.Enabled
		if (enabling || next.Name != current.Name) && !validManagedModelAlias(next.Name) {
			return ErrInvalidManagedModel
		}
		if retargeting && !validManagedModelName(next.Upstream, maxManagedModelUpstream) {
			return ErrInvalidManagedModel
		}
		if _, exists := entries[next.Name]; exists && next.Name != current.Name {
			return ErrManagedModelConflict
		}
		if next.Enabled && (enabling || retargeting) {
			prices, err := readConfiguredModelPrices(tx)
			if err != nil {
				return err
			}
			if _, configured := prices[modelPriceKey(next.Upstream, channel.Type)]; !configured {
				return ErrManagedModelPriceRequired
			}
		}
		state.replace(current, next)
		return nil
	})
}

func DeleteManagedModel(ctx context.Context, channelID int, name, expectedVersion string) error {
	if name == "" || expectedVersion == "" {
		return ErrInvalidManagedModel
	}
	return writeManagedModels(ctx, channelID, func(_ *gorm.DB, channel *Channel, state *channelModelState) error {
		current, err := channel.expectedManagedModel(state.entries(), name, expectedVersion)
		if err != nil {
			return err
		}
		state.replace(current, ManagedModel{})
		return nil
	})
}

func (state *channelModelState) clearCapabilities(name string) {
	settings := state.settings[name]
	if settings.Capabilities == nil {
		return
	}
	settings.Capabilities = nil
	if settings.ModelSettings == (ModelSettings{}) {
		delete(state.settings, name)
	} else {
		state.settings[name] = settings
	}
}

func (state *channelModelState) replace(current, next ManagedModel) {
	delete(state.mapping, current.Name)
	delete(state.drafts, current.Name)
	delete(state.settings, current.Name)
	if next.Name != "" {
		settings := storedModelSettings{ModelSettings: next.ModelSettings}
		if next.Capabilities != nil {
			settings.Capabilities = &boundModelCapabilities{
				ModelCapabilities: *next.Capabilities,
				ChannelType:       state.channelType,
				Upstream:          next.Upstream,
			}
		}
		if settings != (storedModelSettings{}) {
			state.settings[next.Name] = settings
		} else {
			state.clearCapabilities(next.Name)
		}
	}
	if current.Enabled {
		for i, name := range state.active {
			if name == current.Name {
				if next.Enabled {
					state.active[i] = next.Name
				} else {
					state.active = append(state.active[:i], state.active[i+1:]...)
				}
				break
			}
		}
	} else if next.Enabled {
		state.active = append(state.active, next.Name)
	}
	if next.Enabled {
		if next.Name != next.Upstream {
			state.mapping[next.Name] = next.Upstream
		}
	} else if next.Name != "" {
		state.drafts[next.Name] = next.Upstream
	}
}

type storedManagedModels struct {
	active   string
	mapping  string
	drafts   string
	settings string
}

func (state channelModelState) encode() storedManagedModels {
	settings, _ := json.Marshal(state.settings)
	return storedManagedModels{
		active:   strings.Join(state.active, ","),
		mapping:  encodeManagedModelMap(state.mapping),
		drafts:   encodeManagedModelMap(state.drafts),
		settings: string(settings),
	}
}

func encodeManagedModelMap(models map[string]string) string {
	if len(models) == 0 {
		return ""
	}
	encoded, _ := json.Marshal(models)
	return string(encoded)
}

func writeManagedModels(ctx context.Context, channelID int, change func(*gorm.DB, *Channel, *channelModelState) error) error {
	var channel Channel
	var routingChanged bool
	if err := channelWriteTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		if err := lockChannels(tx).Select("id", "type", "status", "group", "priority", "models", "model_mapping", "draft_models", "model_settings", "config", "other", "system_prompt").
			Take(&channel, "id = ?", channelID).Error; err != nil {
			return err
		}
		if channel.Type == channeltype.Proxy {
			return gorm.ErrRecordNotFound
		}
		state, err := channel.readManagedModels()
		if err != nil {
			return err
		}
		before := state.encode()
		if err := change(tx, &channel, &state); err != nil {
			return err
		}
		after := state.encode()
		if after == before {
			return nil
		}

		empty := after.active == "" && after.mapping == "" && after.drafts == ""
		activeChanged := empty || before.active != after.active
		mappingChanged := empty || before.mapping != after.mapping
		settingsChanged := channel.ModelSettingsJSON == "" || before.settings != after.settings
		updates := make(map[string]any, 4)
		if activeChanged {
			updates["models"] = after.active
		}
		if mappingChanged {
			if utf8.RuneCountInString(after.mapping) > maxChannelModelMapping {
				return ErrInvalidManagedModel
			}
			updates["model_mapping"] = after.mapping
		}
		if empty || before.drafts != after.drafts {
			updates["draft_models"] = after.drafts
		}
		if settingsChanged {
			updates["model_settings"] = after.settings
		}
		if err := tx.Model(&channel).Updates(updates).Error; err != nil {
			return err
		}
		if activeChanged {
			channel.Models = after.active
			if err := channel.updateAbilities(tx); err != nil {
				return err
			}
		}
		routingChanged = activeChanged || mappingChanged || settingsChanged
		return nil
	}); err != nil {
		return err
	}
	if routingChanged {
		RefreshChannelRouting(channel.Group)
	}
	return nil
}
