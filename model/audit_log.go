package model

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/helper"
	"jiewai-api/common/money"
)

const (
	AuditCategoryOperation = "operation"
	AuditCategorySecurity  = "security"
	AuditResultSuccess     = "success"
	AuditResultFailed      = "failed"
	AuditActorMaxLength    = 191
)

// AuditSnapshot is the allowlist of values an audit producer may persist.
// The snapshot never contains complete users, channels, options, or credentials.
type AuditSnapshot struct {
	Group          string              `json:"group,omitempty"`
	Role           *int                `json:"role,omitempty"`
	Status         *int                `json:"status,omitempty"`
	Amount         *money.Amount       `json:"amount,omitempty"`
	AmountDelta    *money.Amount       `json:"amount_delta,omitempty"`
	ChannelType    *int                `json:"channel_type,omitempty"`
	AllowFast      *bool               `json:"allow_fast,omitempty"`
	Priority       *int64              `json:"priority,omitempty"`
	Weight         *uint               `json:"weight,omitempty"`
	Prices         *ModelPriceRates    `json:"prices,omitempty"`
	ExpiredTime    *int64              `json:"expired_time,omitempty"`
	UnlimitedQuota *bool               `json:"unlimited_quota,omitempty"`
	Enabled        *bool               `json:"enabled,omitempty"`
	IntegerValue   *int64              `json:"integer_value,omitempty"`
	NumberValue    *float64            `json:"number_value,omitempty"`
	Cutoff         *int64              `json:"cutoff,omitempty"`
	Count          *int64              `json:"count,omitempty"`
	RetentionDays  *AuditRetentionDays `json:"retention_days,omitempty"`
}

type AuditRetentionDays struct {
	Call      int `json:"call"`
	Quota     int `json:"quota"`
	Channel   int `json:"channel"`
	Security  int `json:"security"`
	Operation int `json:"operation"`
}

// AuditLog stores administrative operations and account security events in LOG_DB.
// OwnerID identifies the account the security event belongs to, which may differ
// from the actor (for example, during a failed login).
type AuditLog struct {
	ID          int64          `json:"id" gorm:"primaryKey"`
	CreatedTime int64          `json:"created_time" gorm:"not null;index;index:idx_audit_category_time,priority:2;index:idx_audit_owner_time,priority:2"`
	Category    string         `json:"category" gorm:"size:16;not null;index:idx_audit_category_time,priority:1"`
	Action      string         `json:"action" gorm:"size:64;not null;index"`
	ActorID     int            `json:"actor_id" gorm:"not null;index"`
	Actor       string         `json:"actor" gorm:"size:191;not null;index"`
	TargetType  string         `json:"target_type" gorm:"size:32;not null"`
	TargetID    string         `json:"target_id" gorm:"size:192;not null"`
	Result      string         `json:"result" gorm:"size:16;not null"`
	RequestID   string         `json:"request_id" gorm:"size:64;not null;index"`
	Method      string         `json:"method" gorm:"size:16;not null"`
	Route       string         `json:"route" gorm:"size:192;not null"`
	Before      *AuditSnapshot `json:"before,omitempty" gorm:"column:before_snapshot;serializer:json;type:text"`
	After       *AuditSnapshot `json:"after,omitempty" gorm:"column:after_snapshot;serializer:json;type:text"`
	OwnerID     int            `json:"-" gorm:"not null;index:idx_audit_owner_time,priority:1"`
	RootOnly    bool           `json:"-" gorm:"not null"`
}

type AuditLogFilter struct {
	Category       string
	Action         string
	Result         string
	Actor          string
	RequestID      string
	StartTimestamp int64
	EndTimestamp   int64
	Offset         int
	Limit          int
}

func validAuditCategory(category string) bool {
	return category == AuditCategoryOperation || category == AuditCategorySecurity
}

func RecordAuditLog(ctx context.Context, log *AuditLog) error {
	if LOG_DB == nil {
		return errors.New("audit database is unavailable")
	}
	if log == nil || !validAuditCategory(log.Category) || log.Action == "" ||
		(log.Result != AuditResultSuccess && log.Result != AuditResultFailed) {
		return errors.New("invalid audit event")
	}
	if log.CreatedTime == 0 {
		log.CreatedTime = helper.GetTimestamp()
	}
	if log.RequestID == "" {
		log.RequestID = helper.GetRequestID(ctx)
	}
	if utf8.RuneCountInString(log.Actor) > AuditActorMaxLength {
		log.Actor = ""
	}
	// The handler may have committed its change before the client disconnected.
	writeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return auditDB(writeCtx).Create(log).Error
}

func auditDB(ctx context.Context) *gorm.DB {
	// Audit query filters and values never go to the SQL logger.
	return LOG_DB.WithContext(ctx).Session(&gorm.Session{Logger: gormlogger.Discard})
}

func ListAdminAuditLogs(ctx context.Context, role int, filter AuditLogFilter) ([]AuditLog, error) {
	if role < RoleAdminUser || LOG_DB == nil {
		return nil, errors.New("admin audit logs are unavailable")
	}
	query := auditDB(ctx).Model(&AuditLog{})
	if role < RoleRootUser {
		query = query.Where("root_only = ?", false)
	}
	return listAuditLogs(query, filter)
}

func ListSecurityAuditLogs(ctx context.Context, ownerID int, filter AuditLogFilter) ([]AuditLog, error) {
	if ownerID <= 0 || LOG_DB == nil {
		return nil, errors.New("account security logs are unavailable")
	}
	filter.Category = AuditCategorySecurity
	filter.Actor = ""
	query := auditDB(ctx).Model(&AuditLog{}).Where("owner_id = ?", ownerID)
	logs, err := listAuditLogs(query, filter)
	if err != nil {
		return nil, err
	}
	for i := range logs {
		if logs[i].ActorID != ownerID {
			logs[i].ActorID, logs[i].Actor = 0, ""
			logs[i].Before, logs[i].After = nil, nil
		}
	}
	return logs, nil
}

func listAuditLogs(query *gorm.DB, filter AuditLogFilter) ([]AuditLog, error) {
	if filter.Offset < 0 || filter.Limit <= 0 {
		return nil, errors.New("invalid audit pagination")
	}
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.Result != "" {
		query = query.Where("result = ?", filter.Result)
	}
	if filter.Actor != "" {
		query = query.Where("actor = ?", filter.Actor)
	}
	if filter.RequestID != "" {
		query = query.Where("request_id = ?", filter.RequestID)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_time >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_time <= ?", filter.EndTimestamp)
	}
	logs := make([]AuditLog, 0)
	err := query.Order("created_time DESC, id DESC").Limit(filter.Limit).Offset(filter.Offset).Find(&logs).Error
	return logs, err
}

// PurgeAuditLogs removes rows in one category strictly before cutoff (Unix seconds).
func PurgeAuditLogs(category string, cutoff int64) (int64, error) {
	if !validAuditCategory(category) || cutoff <= 0 || LOG_DB == nil {
		return 0, errors.New("invalid audit cleanup scope")
	}
	result := LOG_DB.Where("category = ? AND created_time < ?", category, cutoff).Delete(&AuditLog{})
	return result.RowsAffected, result.Error
}
