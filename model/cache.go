package model

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/random"
	"jiewai-api/relay/channeltype"
)

var (
	UserId2GroupCacheSeconds  = config.SyncFrequency
	UserId2StatusCacheSeconds = config.SyncFrequency
	GroupModelsCacheSeconds   = config.SyncFrequency
)

func CacheGetUserGroup(id int) (group string, err error) {
	if !common.RedisEnabled {
		return GetUserGroup(id)
	}
	group, err = common.RedisGet(fmt.Sprintf("user_group:%d", id))
	if err != nil {
		group, err = GetUserGroup(id)
		if err != nil {
			return "", err
		}
		err = common.RedisSet(fmt.Sprintf("user_group:%d", id), group, time.Duration(UserId2GroupCacheSeconds)*time.Second)
		if err != nil {
			logger.SysError("Redis set user group error: " + err.Error())
		}
	}
	return group, err
}

func CacheIsUserEnabled(userId int) (bool, error) {
	if !common.RedisEnabled {
		return IsUserEnabled(userId)
	}
	enabled, err := common.RedisGet(fmt.Sprintf("user_enabled:%d", userId))
	if err == nil {
		return enabled == "1", nil
	}

	userEnabled, err := IsUserEnabled(userId)
	if err != nil {
		return false, err
	}
	enabled = "0"
	if userEnabled {
		enabled = "1"
	}
	err = common.RedisSet(fmt.Sprintf("user_enabled:%d", userId), enabled, time.Duration(UserId2StatusCacheSeconds)*time.Second)
	if err != nil {
		logger.SysError("Redis set user enabled error: " + err.Error())
	}
	return userEnabled, err
}

func CacheGetGroupModels(ctx context.Context, group string) ([]string, error) {
	if !common.RedisEnabled {
		return GetGroupModels(ctx, group)
	}
	modelsStr, err := common.RedisGet(fmt.Sprintf("group_models:%s", group))
	if err == nil {
		return splitChannelModels(modelsStr), nil
	}
	models, err := GetGroupModels(ctx, group)
	if err != nil {
		return nil, err
	}
	err = common.RedisSet(fmt.Sprintf("group_models:%s", group), strings.Join(models, ","), time.Duration(GroupModelsCacheSeconds)*time.Second)
	if err != nil {
		logger.SysError("Redis set group models error: " + err.Error())
	}
	return models, nil
}

var group2model2channels map[string]map[string][]*Channel
var channelSyncLock sync.RWMutex
var channelCacheLoadMu sync.Mutex

func InitChannelCache() {
	if err := LoadChannelCache(context.Background()); err != nil {
		logger.SysError(err.Error())
	}
}

// LoadChannelCache builds a routing snapshot with a single read. A failed read
// leaves the last snapshot in use and lets controlled startup withhold readiness.
func LoadChannelCache(ctx context.Context) error {
	channelCacheLoadMu.Lock()
	defer channelCacheLoadMu.Unlock()

	var channels []*Channel
	if err := credentialDB(DB).WithContext(ctx).Where("status = ?", ChannelStatusEnabled).Order("COALESCE(priority, 0) DESC").Find(&channels).Error; err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("failed to load routing cache: %w", ctx.Err())
		}
		// Do not log database errors containing channel credentials.
		return errors.New("failed to load enabled channels for routing cache")
	}
	next := make(map[string]map[string][]*Channel)
	for _, channel := range channels {
		models := splitChannelModels(channel.Models)
		for _, group := range strings.Split(channel.Group, ",") {
			if next[group] == nil {
				next[group] = make(map[string][]*Channel)
			}
			for _, name := range models {
				next[group][name] = append(next[group][name], channel)
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("failed to load routing cache: %w", err)
	}
	channelSyncLock.Lock()
	group2model2channels = next
	channelSyncLock.Unlock()
	logger.SysLog("channels synced from database")
	return nil
}

func RefreshChannelRouting(groups ...string) {
	if config.MemoryCacheEnabled {
		InitChannelCache()
	}
	if !common.RedisEnabled {
		return
	}
	seen := make(map[string]bool)
	for _, value := range groups {
		for _, group := range strings.Split(value, ",") {
			if !seen[group] {
				seen[group] = true
				if err := common.RedisDel("group_models:" + group); err != nil {
					logger.SysError("failed to invalidate group models: " + err.Error())
				}
			}
		}
	}
}

func SyncChannelCache(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		logger.SysLog("syncing channels from database")
		InitChannelCache()
	}
}

func CacheGetRandomSatisfiedChannel(group, model string, mode int, ignoreFirstPriority bool, reasoning *ChatReasoningRequest) (*Channel, error) {
	var channels []*Channel
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		cached := group2model2channels[group][model]
		channelSyncLock.RUnlock()
		for _, channel := range cached {
			if channeltype.SupportsRelayMode(mode, channel.Type) {
				channels = append(channels, channel)
			}
		}
	} else {
		var err error
		channels, err = getSatisfiedChannels(group, model, channeltype.RelayModeChannelTypes(mode))
		if err != nil {
			return nil, err
		}
	}
	if len(channels) == 0 {
		return nil, errors.New("channel not found")
	}
	modelPricesMu.RLock()
	prices := modelPrices
	modelPricesMu.RUnlock()
	priced := make([]*Channel, 0, len(channels))
	for _, channel := range channels {
		if channel.hasModelPrice(model, mode, prices) {
			priced = append(priced, channel)
		}
	}
	// Let the relay report missing prices if no compatible channel is priced.
	if len(priced) > 0 {
		channels = priced
	}
	channels, err := reasoning.filterChannels(channels, model)
	if err != nil {
		return nil, err
	}
	endIdx := len(channels)
	// choose by priority
	priority := channels[0].GetPriority()
	for i := 1; i < len(channels); i++ {
		if channels[i].GetPriority() != priority {
			endIdx = i
			break
		}
	}
	idx := rand.Intn(endIdx)
	if ignoreFirstPriority {
		if endIdx < len(channels) { // which means there are more than one priority
			idx = random.RandRange(endIdx, len(channels))
		}
	}
	return channels[idx], nil
}
