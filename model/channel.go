package model

import (
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
)

const (
	ChannelStatusUnknown          = 0
	ChannelStatusEnabled          = 1 // don't use 0, 0 is the default value!
	ChannelStatusManuallyDisabled = 2 // also don't use 0
	ChannelStatusAutoDisabled     = 3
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
	Other              *string      `json:"other"`   // DEPRECATED: please save config to field Config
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
	SystemPrompt       *string      `json:"system_prompt" gorm:"type:text"`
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
	AllowFast         bool   `json:"allow_fast,omitempty"`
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

// Update applies a legacy channel patch. An explicit models value may clear the allowlist.
func (channel *Channel) Update(models ...*string) error {
	patch := *channel
	var explicitModels *string
	if len(models) > 0 {
		explicitModels = models[0]
	}
	if explicitModels != nil {
		patch.Models = *explicitModels
	}

	var previousGroup string
	var updated Channel
	if err := channelWriteTransaction(DB, func(tx *gorm.DB) error {
		var previous Channel
		if err := lockChannels(tx).Select("id", "group").Take(&previous, "id = ?", patch.Id).Error; err != nil {
			return err
		}
		previousGroup = previous.Group
		if err := tx.Model(&previous).Omit("draft_models", "model_settings", "spent_amount").Updates(&patch).Error; err != nil {
			return err
		}
		if explicitModels != nil && patch.Models == "" {
			if err := tx.Model(&previous).Update("models", "").Error; err != nil {
				return err
			}
		}
		if err := tx.Take(&updated, "id = ?", patch.Id).Error; err != nil {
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

func DeleteChannelByStatus(status int64) (int64, error) {
	return deleteChannelsByStatus(status)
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
