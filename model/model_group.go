package model

import (
	"context"
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"jiewai-api/relay/channeltype"
)

var (
	ErrInvalidModelGroupName    = errors.New("请输入不含控制字符的分组名称，最多 64 个字符。")
	ErrInvalidModelGroupVersion = errors.New("分组版本无效，请刷新后重试。")
	ErrInvalidModelGroupMembers = errors.New("所选模型无效或已移除，请刷新模型列表后重试。")
	ErrModelGroupNameExists     = errors.New("已存在同名模型分组。")
	ErrModelGroupNotFound       = errors.New("模型分组不存在。")
	ErrModelGroupChanged        = errors.New("模型分组已更新，请刷新后重试。")
)

// ModelGroup classifies public model aliases for the management UI.
// NameKey stores up to 64 folded runes as bytes so database collations do not affect uniqueness.
type ModelGroup struct {
	Id         int      `json:"id" gorm:"primaryKey"`
	Name       string   `json:"name" gorm:"size:64;not null"`
	NameKey    []byte   `json:"-" gorm:"size:256;not null;uniqueIndex"`
	Version    int      `json:"version" gorm:"not null;check:version > 0"`
	ModelNames []string `json:"model_names" gorm:"serializer:json;not null"`
}

func modelGroupDB(ctx context.Context) *gorm.DB {
	db := DB.Session(&gorm.Session{Context: ctx, Logger: gormlogger.Discard})
	// The session has its own configuration.
	db.Config.TranslateError = true
	return db
}

// ListManagedChannels selects the model catalog fields used by management and group validation.
func ListManagedChannels(ctx context.Context) ([]Channel, error) {
	var channels []Channel
	err := modelGroupDB(ctx).Select("id", "type", "status", "name", "models", "model_mapping", "draft_models", "model_settings", "config", "other", "system_prompt").
		Where("type <> ? OR type IS NULL", channeltype.Proxy).Order("id ASC").Find(&channels).Error
	return channels, err
}

func ListModelGroups(ctx context.Context) ([]ModelGroup, error) {
	groups := make([]ModelGroup, 0)
	if err := modelGroupDB(ctx).Order("id ASC").Find(&groups).Error; err != nil {
		return nil, err
	}
	for i := range groups {
		if groups[i].ModelNames == nil {
			groups[i].ModelNames = []string{}
		}
	}
	return groups, nil
}

func CreateModelGroup(ctx context.Context, name string, names []string) (ModelGroup, error) {
	group, err := prepareModelGroup(ctx, name, names)
	if err != nil {
		return ModelGroup{}, err
	}
	group.Version = 1
	if err := modelGroupWriteError(modelGroupDB(ctx).Create(&group).Error); err != nil {
		return ModelGroup{}, err
	}
	return group, nil
}

func UpdateModelGroup(ctx context.Context, id, expectedVersion int, name string, names []string) (ModelGroup, error) {
	if expectedVersion <= 0 || expectedVersion == math.MaxInt {
		return ModelGroup{}, ErrInvalidModelGroupVersion
	}
	group, err := prepareModelGroup(ctx, name, names)
	if err != nil {
		return ModelGroup{}, err
	}
	group.Id = id
	group.Version = expectedVersion + 1
	db := modelGroupDB(ctx)
	result := db.Model(&ModelGroup{}).Where("id = ? AND version = ?", id, expectedVersion).
		Select("name", "name_key", "version", "model_names").Updates(&group)
	if err := modelGroupChangeResult(db, result, id); err != nil {
		return ModelGroup{}, err
	}
	return group, nil
}

func DeleteModelGroup(ctx context.Context, id, expectedVersion int) error {
	if expectedVersion <= 0 {
		return ErrInvalidModelGroupVersion
	}
	db := modelGroupDB(ctx)
	result := db.Where("id = ? AND version = ?", id, expectedVersion).Delete(&ModelGroup{})
	return modelGroupChangeResult(db, result, id)
}

func modelGroupWriteError(err error) error {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrModelGroupNameExists
	}
	return err
}

func modelGroupChangeResult(db, result *gorm.DB, id int) error {
	if result.Error != nil {
		return modelGroupWriteError(result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var group ModelGroup
	if err := db.Select("id").Take(&group, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrModelGroupNotFound
		}
		return err
	}
	return ErrModelGroupChanged
}

func prepareModelGroup(ctx context.Context, name string, names []string) (ModelGroup, error) {
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ModelGroup{}, ErrInvalidModelGroupName
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return ModelGroup{}, ErrInvalidModelGroupName
	}

	group := ModelGroup{
		Name:       name,
		NameKey:    []byte(strings.Map(foldModelGroupNameRune, name)),
		ModelNames: make([]string, 0, len(names)),
	}
	requested := make(map[string]struct{}, len(names))
	for _, name := range names {
		if name == "" || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return ModelGroup{}, ErrInvalidModelGroupMembers
		}
		if _, exists := requested[name]; !exists {
			group.ModelNames = append(group.ModelNames, name)
			requested[name] = struct{}{}
		}
	}
	if err := checkModelGroupMembers(ctx, requested); err != nil {
		return ModelGroup{}, err
	}
	return group, nil
}

func foldModelGroupNameRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

func checkModelGroupMembers(ctx context.Context, requested map[string]struct{}) error {
	if len(requested) == 0 {
		return nil
	}
	channels, err := ListManagedChannels(ctx)
	if err != nil {
		return err
	}
	for i := range channels {
		models, err := channels[i].ManagedModels()
		if err != nil {
			return err
		}
		for _, entry := range models {
			delete(requested, entry.Name)
		}
		if len(requested) == 0 {
			return nil
		}
	}
	return ErrInvalidModelGroupMembers
}
