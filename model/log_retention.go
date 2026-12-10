package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
)

const LogRetentionOption = "LogRetention"

var logRetentionCategories = [...]string{"call", "quota", "channel", "security", "operation"}

func ValidLogRetentionCategory(category string) bool {
	for _, name := range logRetentionCategories {
		if category == name {
			return true
		}
	}
	return false
}

func parseLogRetention(value string) (map[string]int, error) {
	var values map[string]*int
	if err := json.Unmarshal([]byte(value), &values); err != nil || len(values) != len(logRetentionCategories) {
		return nil, errors.New("需要为每类日志设置保留期限")
	}
	retention := make(map[string]int, len(values))
	for _, name := range logRetentionCategories {
		days := values[name]
		if days == nil || *days < 0 || *days > 3650 {
			return nil, errors.New("日志保留期限须为 0 至 3650 天的整数")
		}
		retention[name] = *days
	}
	return retention, nil
}

func ValidateLogRetention(value string) error {
	_, err := parseLogRetention(value)
	return err
}

func GetLogRetention() map[string]int {
	config.OptionMapRWMutex.RLock()
	value := config.OptionMap[LogRetentionOption]
	config.OptionMapRWMutex.RUnlock()
	if retention, err := parseLogRetention(value); err == nil {
		return retention
	}
	retention := make(map[string]int, len(logRetentionCategories))
	for _, name := range logRetentionCategories {
		retention[name] = 0
	}
	return retention
}

func RunLogRetention() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for now := range ticker.C {
		pruneExpiredLogs(now.Unix())
	}
}

func pruneExpiredLogs(now int64) {
	retention := GetLogRetention()
	for _, category := range logRetentionCategories {
		days := int64(retention[category])
		if days == 0 {
			continue
		}
		cutoff := now - days*86400
		count, err := PurgeLogs(category, cutoff)
		if err != nil {
			logger.SysErrorf("failed to prune %s logs: %v", category, err)
			continue
		}
		if count > 0 {
			logger.SysLogf("pruned %d expired %s logs", count, category)
			if err := RecordAuditLog(context.Background(), &AuditLog{
				Category: AuditCategoryOperation, Action: "log_retention_cleanup", TargetType: "usage_log",
				TargetID: category, Result: AuditResultSuccess, RootOnly: true,
				After: &AuditSnapshot{Cutoff: &cutoff, Count: &count},
			}); err != nil {
				logger.SysError("failed to record log retention cleanup")
			}
		}
	}
}
