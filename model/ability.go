package model

import (
	"context"
	"sort"
	"strings"

	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/utils"
	"jiewai-api/relay/channeltype"
)

type Ability struct {
	Group     string `json:"group" gorm:"type:varchar(32);primaryKey;autoIncrement:false"`
	Model     string `json:"model" gorm:"primaryKey;autoIncrement:false"`
	ChannelId int    `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool   `json:"enabled"`
	Priority  *int64 `json:"priority" gorm:"bigint;default:0;index"`
}

func getSatisfiedChannels(group, model string, channelTypes []int) ([]*Channel, error) {
	if model == "" {
		return nil, nil
	}
	groupCol := "`group`"
	if common.UsingPostgreSQL {
		groupCol = `"group"`
	}
	channelIDs := DB.Model(&Ability{}).Select("channel_id").Where(groupCol+" = ? AND model = ? AND enabled = ?", group, model, true)
	query := DB.Where("id IN (?) AND status = ?", channelIDs, ChannelStatusEnabled)
	if len(channelTypes) > 0 {
		query = query.Where("type IN ?", channelTypes)
	}
	var channels []*Channel
	if err := query.Order("COALESCE(priority, 0) DESC").Find(&channels).Error; err != nil {
		return nil, err
	}
	valid := channels[:0]
	for _, channel := range channels {
		if channeltype.IsValid(channel.Type) {
			valid = append(valid, channel)
		}
	}
	return valid, nil
}

func (channel *Channel) addAbilities(tx *gorm.DB) error {
	models := splitChannelModels(channel.Models)
	if len(models) == 0 {
		return nil
	}
	groups := utils.DeDuplication(strings.Split(channel.Group, ","))
	abilities := make([]Ability, 0, len(models)*len(groups))
	for _, model := range models {
		for _, group := range groups {
			abilities = append(abilities, Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == ChannelStatusEnabled,
				Priority:  channel.Priority,
			})
		}
	}
	return tx.CreateInBatches(&abilities, 100).Error
}

func deleteChannelAbilities(tx *gorm.DB, channelIDs ...int) error {
	return tx.Where("channel_id IN ?", channelIDs).Delete(&Ability{}).Error
}

func (channel *Channel) updateAbilities(tx *gorm.DB) error {
	if err := deleteChannelAbilities(tx, channel.Id); err != nil {
		return err
	}
	return channel.addAbilities(tx)
}

func GetGroupModels(ctx context.Context, group string) ([]string, error) {
	groupCol := "`group`"
	if common.UsingPostgreSQL {
		groupCol = `"group"`
	}
	enabledChannels := DB.Model(&Channel{}).Select("id").Where("status = ?", ChannelStatusEnabled)
	var models []string
	err := DB.WithContext(ctx).Model(&Ability{}).Distinct("model").
		Where(groupCol+" = ? AND enabled = ? AND model <> ? AND channel_id IN (?)", group, true, "", enabledChannels).
		Pluck("model", &models).Error
	if err != nil {
		return nil, err
	}
	sort.Strings(models)
	return models, nil
}
