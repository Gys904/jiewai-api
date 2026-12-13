package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/relay/channeltype"
)

const (
	ChannelStatusUnknown          = 0
	ChannelStatusEnabled          = 1 // don't use 0, 0 is the default value!
	ChannelStatusManuallyDisabled = 2 // also don't use 0
	ChannelStatusAutoDisabled     = 3
)

var (
	ErrInvalidChannelType       = errors.New("无效的渠道类型。")
	ErrInvalidChannelBaseURL    = errors.New("请输入不含用户信息、查询参数或片段的有效 HTTP(S) 上游地址。")
	ErrChannelTypePriceRequired = errors.New("请先为已启用的上游模型配置目标渠道类型的价格，或停用这些模型后再切换渠道类型。")
)

type Channel struct {
	Id                 int          `json:"id"`
	Type               int          `json:"type" gorm:"default:0"`
	Key                string       `json:"key" gorm:"type:text"`
	Status             int          `json:"status" gorm:"default:1"`
	Name               string       `json:"name" gorm:"index"`
	Weight             *uint        `json:"weight" gorm:"default:0"`
	CreatedTime        int64        `json:"created_time" gorm:"bigint"`
	TestTime           int64        `json:"test_time" gorm:"bigint"`
	ResponseTime       int          `json:"response_time"` // in milliseconds
	BaseURL            *string      `json:"base_url" gorm:"column:base_url;default:''"`
	Balance            float64      `json:"balance"` // in USD
	BalanceUpdatedTime int64        `json:"balance_updated_time" gorm:"bigint"`
	Models             string       `json:"models"`
	DraftModels        string       `json:"-" gorm:"column:draft_models;type:text"`
	ModelSettingsJSON  string       `json:"-" gorm:"column:model_settings"`
	Group              string       `json:"group" gorm:"type:varchar(32);default:'default'"`
	SpentAmount        money.Amount `json:"spent_amount" gorm:"type:bigint;not null;default:0"`
	ModelMapping       *string      `json:"model_mapping" gorm:"type:varchar(1024);default:''"`
	Priority           *int64       `json:"priority" gorm:"bigint;default:0"`
	Config             string       `json:"config"`
}

type ChannelConfig struct {
	Region            string `json:"region,omitempty"`
	SK                string `json:"sk,omitempty"`
	AK                string `json:"ak,omitempty"`
	UserID            string `json:"user_id,omitempty"`
	APIVersion        string `json:"api_version,omitempty"`
	LibraryID         string `json:"library_id,omitempty"`
	Plugin            string `json:"plugin,omitempty"`
	VertexAIProjectID string `json:"vertex_ai_project_id,omitempty"`
	VertexAIADC       string `json:"vertex_ai_adc,omitempty"`
	AllowFast         bool   `json:"-"` // Set from the selected model at relay time.
}

func GetAllChannels(startIdx int, num int, scope string) ([]*Channel, error) {
	var channels []*Channel
	var err error
	switch scope {
	case "all":
		err = DB.Order("id desc").Find(&channels).Error
	case "disabled":
		err = DB.Order("id desc").Where("status = ? or status = ?", ChannelStatusAutoDisabled, ChannelStatusManuallyDisabled).Find(&channels).Error
	default:
		err = DB.Order("id desc").Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	}
	return channels, err
}

func SearchChannels(keyword string) (channels []*Channel, err error) {
	err = DB.Omit("key").Where("id = ? or name LIKE ?", helper.String2Int(keyword), keyword+"%").Find(&channels).Error
	return channels, err
}

func GetChannelById(id int, selectAll bool) (*Channel, error) {
	channel := Channel{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(&channel, "id = ?", id).Error
	} else {
		err = DB.Omit("key").First(&channel, "id = ?", id).Error
	}
	return &channel, err
}

func BatchInsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return gorm.ErrEmptySlice
	}
	created := append([]Channel(nil), channels...)
	for i := range created {
		channel := &created[i]
		if !channeltype.IsValid(channel.Type) {
			return ErrInvalidChannelType
		}
		if err := channel.validateConfig(); err != nil {
			return err
		}
		if err := channel.prepareBaseURL(channel.Type, ""); err != nil {
			return err
		}
	}
	groups := make([]string, 0, len(created))
	if err := DB.Transaction(func(tx *gorm.DB) error {
		// Bound the number of SQL parameters for a multi-key channel insert.
		if err := tx.CreateInBatches(&created, 40).Error; err != nil {
			return err
		}
		for i := range created {
			if err := created[i].addAbilities(tx); err != nil {
				return err
			}
			groups = append(groups, created[i].Group)
		}
		return nil
	}); err != nil {
		return err
	}
	copy(channels, created)
	RefreshChannelRouting(groups...)
	return nil
}

func channelWriteTransaction(db *gorm.DB, write func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			// SQLite ignores FOR UPDATE. Take the write lock before reading the channel.
			if err := tx.Exec("UPDATE channels SET id = id WHERE 1 = 0").Error; err != nil {
				return err
			}
		}
		return write(tx)
	})
}

func lockChannels(tx *gorm.DB) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}

func splitChannelModels(value string) []string {
	models := strings.Split(value, ",")
	unique := models[:0]
	seen := make(map[string]bool, len(models))
	for _, name := range models {
		if name != "" && !seen[name] {
			unique = append(unique, name)
			seen[name] = true
		}
	}
	return unique
}

func (channel *Channel) GetPriority() int64 {
	if channel.Priority == nil {
		return 0
	}
	return *channel.Priority
}

func (channel *Channel) GetBaseURL() string {
	if channel.BaseURL == nil {
		return ""
	}
	return *channel.BaseURL
}

// ParseChannelBaseURL resolves the default and validates the HTTP(S) upstream prefix.
func ParseChannelBaseURL(channelType int, baseURL string) (*url.URL, error) {
	if !channeltype.IsValid(channelType) {
		return nil, ErrInvalidChannelType
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = channeltype.ChannelBaseURLs[channelType]
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || strings.Contains(baseURL, "#") {
		return nil, ErrInvalidChannelBaseURL
	}
	return base, nil
}

func (patch *Channel) prepareBaseURL(channelType int, retainedBaseURL string) error {
	if channelType != channeltype.OpenAICompatible && channelType != channeltype.GeminiOpenAICompatible {
		return nil
	}
	baseURL := retainedBaseURL
	if patch.BaseURL != nil {
		baseURL = *patch.BaseURL
	}
	if _, err := ParseChannelBaseURL(channelType, baseURL); err != nil {
		return err
	}
	// Store the trimmed prefix used for validation, but leave implicit defaults empty.
	if trimmed := strings.TrimSpace(baseURL); trimmed != baseURL {
		patch.BaseURL = &trimmed
	}
	return nil
}

func (channel *Channel) GetModelMapping() map[string]string {
	if channel.ModelMapping == nil || *channel.ModelMapping == "" || *channel.ModelMapping == "{}" {
		return nil
	}
	modelMapping := make(map[string]string)
	err := json.Unmarshal([]byte(*channel.ModelMapping), &modelMapping)
	if err != nil {
		logger.SysError(fmt.Sprintf("failed to unmarshal model mapping for channel %d, error: %s", channel.Id, err.Error()))
		return nil
	}
	return modelMapping
}

func ResolveMappedModelName(name string, mapping map[string]string) (string, bool) {
	if mapped := mapping[name]; mapped != "" {
		return mapped, true
	}
	return name, false
}

func (channel *Channel) Insert() error {
	channels := []Channel{*channel}
	if err := BatchInsertChannels(channels); err != nil {
		return err
	}
	*channel = channels[0]
	return nil
}

// Update only patches channel metadata. Model bindings are managed separately.
func (channel *Channel) Update() error {
	patch := Channel{
		Type: channel.Type, Key: channel.Key, Status: channel.Status, Name: channel.Name,
		Weight: channel.Weight, BaseURL: channel.BaseURL, Group: channel.Group,
		Priority: channel.Priority, Config: channel.Config,
	}
	if err := patch.validateConfig(); err != nil {
		return err
	}

	var previousGroup string
	var updated Channel
	if err := channelWriteTransaction(DB, func(tx *gorm.DB) error {
		var previous Channel
		if err := lockChannels(tx).Select("id", "group", "type", "base_url", "models", "model_mapping").Take(&previous, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		previousGroup = previous.Group
		channelType := patch.Type
		if channelType == channeltype.Unknown {
			channelType = previous.Type
		}
		if !channeltype.IsValid(channelType) {
			return ErrInvalidChannelType
		}
		typeChanged := channelType != previous.Type
		if typeChanged || patch.BaseURL != nil {
			if err := patch.prepareBaseURL(channelType, previous.GetBaseURL()); err != nil {
				return err
			}
		}
		if typeChanged {
			if err := previous.requireModelPricesForType(tx, channelType); err != nil {
				return err
			}
		}
		if err := tx.Model(&previous).Updates(&patch).Error; err != nil {
			return err
		}
		if err := tx.Take(&updated, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		return updated.updateAbilities(tx)
	}); err != nil {
		return err
	}
	*channel = updated
	RefreshChannelRouting(previousGroup, updated.Group)
	return nil
}

func (channel *Channel) requireModelPricesForType(tx *gorm.DB, channelType int) error {
	if channelType == channeltype.Proxy {
		return nil
	}
	aliases := splitChannelModels(channel.Models)
	if len(aliases) == 0 {
		return nil
	}
	prices, err := readConfiguredModelPrices(tx)
	if err != nil {
		return err
	}
	mapping := channel.GetModelMapping()
	for _, alias := range aliases {
		upstream, _ := ResolveMappedModelName(alias, mapping)
		if _, configured := prices[modelPriceKey(upstream, channelType)]; !configured {
			return ErrChannelTypePriceRequired
		}
	}
	return nil
}

func (channel *Channel) UpdateResponseTime(responseTime int64) error {
	channel.TestTime = helper.GetTimestamp()
	channel.ResponseTime = int(responseTime)
	return DB.Model(channel).Select("response_time", "test_time").Updates(channel).Error
}

func (channel *Channel) UpdateBalance(balance float64) {
	err := DB.Model(channel).Select("balance_updated_time", "balance").Updates(Channel{
		BalanceUpdatedTime: helper.GetTimestamp(),
		Balance:            balance,
	}).Error
	if err != nil {
		logger.SysError("failed to update balance: " + err.Error())
	}
}

func (channel *Channel) Delete() error {
	if channel.Id == 0 {
		return gorm.ErrMissingWhereClause
	}
	var previous Channel
	if err := channelWriteTransaction(DB, func(tx *gorm.DB) error {
		if err := lockChannels(tx).Select("id", "group").Find(&previous, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		if err := deleteChannelAbilities(tx, channel.Id); err != nil {
			return err
		}
		return tx.Delete(channel).Error
	}); err != nil {
		return err
	}
	RefreshChannelRouting(previous.Group)
	return nil
}

// Relay decoding and write validation share the known keys from ChannelConfig.
var channelConfigKeys = func() []string {
	typ := reflect.TypeOf(ChannelConfig{})
	keys := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}()

func (channel *Channel) validateConfig() error {
	if channel.Config == "" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(channel.Config), &fields); err != nil || fields == nil {
		return errors.New("渠道配置必须是 JSON 对象。")
	}
	for key := range fields {
		if strings.EqualFold(key, "allow_fast") {
			return errors.New("请在模型管理中设置 Fast。")
		}
		for _, name := range channelConfigKeys {
			if key != name && strings.EqualFold(key, name) {
				return fmt.Errorf("渠道配置键必须写为 %q。", name)
			}
		}
	}
	// Leave the JSON untouched so opaque provider settings are preserved.
	if _, err := channel.LoadConfig(); err != nil {
		return errors.New("渠道配置字段无效。")
	}
	return nil
}

func (channel *Channel) LoadConfig() (ChannelConfig, error) {
	var cfg ChannelConfig
	if channel.Config == "" {
		return cfg, nil
	}
	err := json.Unmarshal([]byte(channel.Config), &cfg)
	if err != nil {
		return cfg, err
	}
	return cfg, nil
}

func DeleteDisabledChannel() (int64, error) {
	return deleteChannelsByStatus(ChannelStatusAutoDisabled, ChannelStatusManuallyDisabled)
}

func deleteChannelsByStatus(statuses ...int64) (int64, error) {
	var groups []string
	var count int64
	if err := channelWriteTransaction(DB, func(tx *gorm.DB) error {
		var channels []Channel
		if err := lockChannels(tx).Select("id", "group").Where("status IN ?", statuses).Order("id").Find(&channels).Error; err != nil {
			return err
		}
		if len(channels) == 0 {
			return nil
		}

		groups = make([]string, 0, len(channels))
		ids := make([]int, 0, len(channels))
		for _, channel := range channels {
			ids = append(ids, channel.Id)
			groups = append(groups, channel.Group)
		}
		// Keep the batch within each database's parameter limit.
		for len(ids) != 0 {
			size := len(ids)
			if size > 500 {
				size = 500
			}
			batch := ids[:size]
			if err := deleteChannelAbilities(tx, batch...); err != nil {
				return err
			}
			result := tx.Where("id IN ?", batch).Delete(&Channel{})
			if result.Error != nil {
				return result.Error
			}
			count += result.RowsAffected
			ids = ids[size:]
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if count > 0 {
		RefreshChannelRouting(groups...)
	}
	return count, nil
}
