package model

import (
	"context"
	"fmt"
	"strconv"

	"gorm.io/gorm"

	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
)

type Log struct {
	Id                int          `json:"id"`
	UserId            int          `json:"user_id" gorm:"index"`
	CreatedAt         int64        `json:"created_at" gorm:"bigint;index:idx_created_at_type"`
	Type              int          `json:"type" gorm:"index:idx_created_at_type"`
	Content           string       `json:"content"`
	Username          string       `json:"username" gorm:"index:index_username_model_name,priority:2;default:''"`
	TokenName         string       `json:"token_name" gorm:"index;default:''"`
	ModelName         string       `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Amount            money.Amount `json:"amount" gorm:"type:bigint;not null;default:0"`
	PromptTokens      int          `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens  int          `json:"completion_tokens" gorm:"default:0"`
	ChannelId         int          `json:"channel" gorm:"index"`
	RequestId         string       `json:"request_id" gorm:"default:'';size:128;index"`
	ElapsedTime       int64        `json:"elapsed_time" gorm:"default:0"` // unit is ms
	IsStream          bool         `json:"is_stream" gorm:"default:false"`
	SystemPromptReset bool         `json:"system_prompt_reset" gorm:"default:false"`

	RequestedModel string       `json:"requested_model,omitempty" gorm:"size:255"`
	Protocol       string       `json:"protocol,omitempty" gorm:"size:32"`
	Endpoint       string       `json:"endpoint,omitempty" gorm:"size:255"`
	Outcome        string       `json:"outcome,omitempty" gorm:"size:16"`
	HTTPStatus     int          `json:"http_status,omitempty"`
	ErrorCode      string       `json:"error_code,omitempty" gorm:"size:64"`
	ErrorMessage   string       `json:"error_message,omitempty"`
	Group          string       `json:"group,omitempty"`
	Attempts       []LogAttempt `json:"attempts,omitempty" gorm:"serializer:json;type:text"`
	Billing        *LogBilling  `json:"billing,omitempty" gorm:"serializer:json;type:text"`

	Event        string        `json:"event,omitempty" gorm:"size:32"`
	ActorId      int           `json:"actor_id,omitempty"`
	Reference    string        `json:"reference,omitempty"`
	AmountBefore *money.Amount `json:"amount_before,omitempty" gorm:"type:bigint"`
	AmountAfter  *money.Amount `json:"amount_after,omitempty" gorm:"type:bigint"`
	Source       string        `json:"source,omitempty" gorm:"size:16"`
}

type LogAttempt struct {
	ChannelId      int          `json:"channel_id"`
	ChannelName    string       `json:"channel_name,omitempty"`
	ChannelType    int          `json:"channel_type,omitempty"`
	ModelName      string       `json:"model_name,omitempty"`
	Outcome        string       `json:"outcome"`
	HTTPStatus     int          `json:"http_status,omitempty"`
	ErrorCode      string       `json:"error_code,omitempty"`
	ErrorMessage   string       `json:"error_message,omitempty"`
	ElapsedTime    int64        `json:"elapsed_time"`
	ReservedAmount money.Amount `json:"reserved_amount,omitempty"`
	RefundedAmount money.Amount `json:"refunded_amount,omitempty"`
	RefundFailed   bool         `json:"refund_failed,omitempty"`
}

type LogBilling struct {
	Status               string       `json:"status"`
	Mode                 string       `json:"mode,omitempty"`
	UsageSource          string       `json:"usage_source,omitempty"`
	Quantity             *int64       `json:"quantity,omitempty"`
	InputTokens          int          `json:"input_tokens"`
	OutputTokens         int          `json:"output_tokens"`
	CacheReadTokens      *int64       `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens     *int64       `json:"cache_write_tokens,omitempty"`
	CacheLongWriteTokens *int64       `json:"cache_long_write_tokens,omitempty"`
	CacheLongWriteTTL    string       `json:"cache_long_write_ttl,omitempty"`
	OutboundTier         string       `json:"outbound_tier,omitempty"`
	UpstreamTier         string       `json:"upstream_tier,omitempty"`
	BilledTier           string       `json:"billed_tier,omitempty"`
	ReservedAmount       money.Amount `json:"reserved_amount"`
	AdditionalAmount     money.Amount `json:"additional_amount"`
	RefundedAmount       money.Amount `json:"refunded_amount"`
	SettledAmount        money.Amount `json:"settled_amount"`
	Prices               *LogPrices   `json:"prices,omitempty"`
	Note                 string       `json:"note,omitempty"`
}

type LogPrices struct {
	InputPrice          *float64 `json:"input_price,omitempty"`
	OutputPrice         *float64 `json:"output_price,omitempty"`
	RequestPrice        *float64 `json:"request_price,omitempty"`
	UnitPrice           *float64 `json:"unit_price,omitempty"`
	Unit                string   `json:"unit,omitempty"`
	CacheReadPrice      *float64 `json:"cache_read_price,omitempty"`
	CacheWritePrice     *float64 `json:"cache_write_price,omitempty"`
	CacheLongWritePrice *float64 `json:"cache_long_write_price,omitempty"`
	GroupRatio          *float64 `json:"group_ratio,omitempty"`
	ModelRatio          *float64 `json:"model_ratio,omitempty"`
	CompletionRatio     *float64 `json:"completion_ratio,omitempty"`
	Version             string   `json:"version,omitempty"`
	Currency            string   `json:"currency,omitempty"`
}

const (
	LogTypeUnknown = iota
	LogTypeTopup
	LogTypeConsume
	LogTypeManage
	LogTypeSystem
	LogTypeTest
	LogTypeCallResult // Calls without a consumption record, including failed attempts.
)

func recordLogHelper(ctx context.Context, log *Log) {
	requestId := helper.GetRequestID(ctx)
	log.RequestId = requestId
	err := LOG_DB.Create(log).Error
	if err != nil {
		logger.Error(ctx, "failed to record log: "+err.Error())
		return
	}
	logger.Debugf(ctx, "recorded log #%d (type %d)", log.Id, log.Type)
}

func RecordAmountLog(ctx context.Context, log *Log) {
	log.Username = GetUsernameById(log.UserId)
	log.CreatedAt = helper.GetTimestamp()
	recordLogHelper(ctx, log)
}

func RecordConsumeLog(ctx context.Context, log *Log) {
	if !config.LogConsumeEnabled {
		return
	}
	fillRelayLog(ctx, log)
	log.Username = GetUsernameById(log.UserId)
	if log.CreatedAt == 0 {
		log.CreatedAt = helper.GetTimestamp()
	}
	log.Type = LogTypeConsume
	recordLogHelper(ctx, log)
}

func RecordTestLog(ctx context.Context, log *Log) {
	log.CreatedAt = helper.GetTimestamp()
	log.Type = LogTypeTest
	recordLogHelper(ctx, log)
}

type LogFilter struct {
	Type                           int
	Category                       string
	StartTimestamp, EndTimestamp   int64
	ModelName, Username, TokenName string
	Channel                        int
	RequestId, Protocol, Outcome   string
	Event, Source                  string
}

func (filter LogFilter) query(userId *int) *gorm.DB {
	tx := LOG_DB.Model(&Log{})
	switch filter.Category {
	case "call":
		tx = tx.Where("type IN ?", []int{LogTypeConsume, LogTypeCallResult})
	case "quota":
		tx = tx.Where("type IN ?", []int{LogTypeTopup, LogTypeManage, LogTypeSystem})
	case "channel":
		tx = tx.Where("type = ?", LogTypeTest)
	}
	if filter.Type != LogTypeUnknown {
		tx = tx.Where("type = ?", filter.Type)
	}
	if userId != nil {
		tx = tx.Where("user_id = ?", *userId)
	}
	if filter.ModelName != "" {
		if userId == nil {
			tx = tx.Where("(model_name = ? OR requested_model = ?)", filter.ModelName, filter.ModelName)
		} else {
			tx = tx.Where("COALESCE(NULLIF(requested_model, ''), model_name) = ?", filter.ModelName)
		}
	}
	if filter.StartTimestamp != 0 {
		tx = tx.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp != 0 {
		tx = tx.Where("created_at <= ?", filter.EndTimestamp)
	}
	if filter.Channel != 0 {
		tx = tx.Where("channel_id = ?", filter.Channel)
	}
	for _, field := range []struct{ predicate, value string }{
		{"username = ?", filter.Username}, {"token_name = ?", filter.TokenName},
		{"request_id = ?", filter.RequestId}, {"protocol = ?", filter.Protocol},
		{"outcome = ?", filter.Outcome}, {"event = ?", filter.Event}, {"source = ?", filter.Source},
	} {
		if field.value != "" {
			tx = tx.Where(field.predicate, field.value)
		}
	}
	return tx
}

func ListLogs(filter LogFilter, userId *int, offset, limit int) (logs []*Log, err error) {
	tx := filter.query(userId).Order("id desc").Limit(limit).Offset(offset)
	if userId != nil {
		tx = tx.Omit("id", "attempts", "group", "channel_id", "actor_id")
	}
	err = tx.Find(&logs).Error
	if userId != nil {
		for _, log := range logs {
			if log.RequestedModel != "" {
				log.ModelName = log.RequestedModel
			}
		}
	}
	return logs, err
}

func SearchAllLogs(keyword string) (logs []*Log, err error) {
	err = LOG_DB.Where("type = ? or content LIKE ?", keyword, keyword+"%").Order("id desc").Limit(config.MaxRecentItems).Find(&logs).Error
	return logs, err
}

func SearchUserLogs(userId int, keyword string) ([]*Log, error) {
	logType, err := strconv.Atoi(keyword)
	if err != nil || logType == LogTypeUnknown {
		return nil, nil
	}
	return ListLogs(LogFilter{Type: logType}, &userId, 0, config.MaxRecentItems)
}

func SumLogAmount(filter LogFilter, userId *int) (money.Amount, error) {
	// Statistics only count successfully applied charges, even if the caller
	// queries a different log type in the list. Sum integer atoms in SQL and
	// scan into int64 so an out-of-range result is an error, not a rounded sum.
	filter.Type, filter.Category = LogTypeConsume, ""
	var atoms int64
	if err := filter.query(userId).Select("COALESCE(SUM(amount), 0)").Scan(&atoms).Error; err != nil {
		return 0, err
	}
	return money.Amount(atoms), nil
}

func SumUsedToken(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int) {
	tx := LOG_DB.Table("logs").Select("COALESCE(SUM(prompt_tokens), 0) + COALESCE(SUM(completion_tokens), 0)")
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}
	tx.Where("type = ?", LogTypeConsume).Scan(&token)
	return token
}

func ListRuntimeLogs(requestId string) ([]*Log, error) {
	logs, err := ListLogs(LogFilter{Category: "call", RequestId: requestId}, nil, 0, config.MaxRecentItems)
	if err != nil {
		return nil, err
	}
	matched := make([]*Log, 0, len(logs))
	for _, log := range logs {
		hasError := log.ErrorCode != ""
		for _, attempt := range log.Attempts {
			hasError = hasError || attempt.ErrorCode != ""
		}
		if hasError {
			log.Content, log.TokenName = "", ""
			log.Billing = nil
			matched = append(matched, log)
		}
	}
	return matched, nil
}

func PurgeLogs(category string, cutoff int64) (int64, error) {
	if cutoff <= 0 {
		return 0, fmt.Errorf("invalid log cutoff")
	}
	switch category {
	case "call", "quota", "channel":
		filter := LogFilter{Category: category}
		result := filter.query(nil).Where("created_at < ?", cutoff).Delete(&Log{})
		return result.RowsAffected, result.Error
	case "security", "operation":
		return PurgeAuditLogs(category, cutoff)
	default:
		return 0, fmt.Errorf("invalid log category")
	}
}

type LogStatistic struct {
	Day              string       `gorm:"column:day"`
	ModelName        string       `gorm:"column:model_name"`
	RequestCount     int          `gorm:"column:request_count"`
	Amount           money.Amount `json:"amount" gorm:"column:amount"`
	PromptTokens     int          `gorm:"column:prompt_tokens"`
	CompletionTokens int          `gorm:"column:completion_tokens"`
}

func SearchLogsByDayAndModel(userId, start, end int) ([]*LogStatistic, error) {
	var groupSelect string
	switch LOG_DB.Dialector.Name() {
	case "sqlite":
		groupSelect = "strftime('%Y-%m-%d', datetime(created_at, 'unixepoch')) as day"
	case "postgres":
		groupSelect = "TO_CHAR(to_timestamp(created_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD') as day"
	default:
		groupSelect = "DATE_FORMAT(DATE_ADD('1970-01-01 00:00:00', INTERVAL created_at SECOND), '%Y-%m-%d') as day"
	}

	var statistics []*LogStatistic
	err := LOG_DB.Raw(`
		SELECT `+groupSelect+`,
		model_name, count(1) as request_count,
		sum(amount) as amount,
		sum(prompt_tokens) as prompt_tokens,
		sum(completion_tokens) as completion_tokens
		FROM logs
		WHERE type = ?
		AND user_id = ?
		AND created_at BETWEEN ? AND ?
		GROUP BY day, model_name
		ORDER BY day, model_name
	`, LogTypeConsume, userId, start, end).Scan(&statistics).Error
	if err != nil {
		return nil, err
	}
	return statistics, nil
}
