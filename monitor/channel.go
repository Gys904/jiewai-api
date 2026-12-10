package monitor

import (
	"context"
	"fmt"
	"html"
	"net/http"

	"gorm.io/gorm"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/message"
	"jiewai-api/model"
	relaymodel "jiewai-api/relay/model"
)

func notifyRootUser(subject string, content string) {
	if config.MessagePusherAddress != "" {
		err := message.SendMessage(subject, content, content)
		if err != nil {
			logger.SysError(fmt.Sprintf("failed to send message: %s", err.Error()))
		} else {
			return
		}
	}
	if config.RootUserEmail == "" {
		config.RootUserEmail = model.GetRootUserEmail()
	}
	err := message.SendEmail(subject, config.RootUserEmail, content)
	if err != nil {
		logger.SysError(fmt.Sprintf("failed to send email: %s", err.Error()))
	}
}

// DescribeUpstreamError only returns known error labels and safe summaries.
func DescribeUpstreamError(upstream *relaymodel.Error, status int) (code, reason string) {
	if upstream != nil {
		code, _ := upstream.Code.(string)
		for _, value := range []string{code, upstream.Type} {
			switch value {
			case "invalid_api_key", "authentication_error", "invalid_auth":
				return value, "上游认证失败"
			case "permission_error", "forbidden", "account_deactivated":
				return value, "上游拒绝访问"
			case "insufficient_quota", "billing_error":
				return value, "上游余额或额度不足"
			case "rate_limit_error", "overloaded_error":
				return value, "上游当前负载过高或已限流"
			case "invalid_request_error", "not_found_error":
				return value, "上游拒绝请求或未找到模型"
			}
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error", "上游认证失败"
	case http.StatusForbidden:
		return "forbidden", "上游拒绝访问"
	case http.StatusTooManyRequests:
		return "rate_limit_error", "上游已限流"
	}
	if status >= 300 && status < 600 {
		return "bad_response_status_code", fmt.Sprintf("上游返回 HTTP %d", status)
	}
	return "upstream_error", "上游返回错误"
}

func updateAutomaticChannelStatus(channelId int, status int) bool {
	previousStatus := model.ChannelStatusEnabled
	if status == model.ChannelStatusEnabled {
		previousStatus = model.ChannelStatusAutoDisabled
	}
	var changed bool
	var channel model.Channel
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.Channel{}).Where("id = ? AND status = ?", channelId, previousStatus).Update("status", status)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		changed = true
		if err := tx.Select("group").Take(&channel, channelId).Error; err != nil {
			return err
		}
		return tx.Model(&model.Ability{}).Where("channel_id = ?", channelId).Update("enabled", status == model.ChannelStatusEnabled).Error
	})
	if err != nil {
		logger.SysError(fmt.Sprintf("failed to update automatic status for channel #%d: %s", channelId, err.Error()))
		return false
	}
	if changed {
		model.RefreshChannelRouting(channel.Group)
	}
	return changed
}

// DisableChannel handles the background balance check.
func DisableChannel(channelId int, channelName string, reason string) {
	code, summary := "automatic_disable", "触发渠道自动禁用策略"
	if reason == "余额不足" {
		code, summary = "insufficient_balance", reason
	}
	disableChannel(context.Background(), channelId, channelName, code, summary, 0)
}

func DisableChannelWithContext(ctx context.Context, channelId int, channelName string, upstream *relaymodel.Error, status int) {
	code, reason := DescribeUpstreamError(upstream, status)
	disableChannel(ctx, channelId, channelName, code, reason, status)
}

func DisableSlowChannel(ctx context.Context, channelId int, channelName string, reason string, status int) {
	disableChannel(ctx, channelId, channelName, "latency_threshold_exceeded", reason, status)
}

func disableChannel(ctx context.Context, channelId int, channelName string, code string, reason string, status int) {
	if !updateAutomaticChannelStatus(channelId, model.ChannelStatusAutoDisabled) {
		return
	}
	model.RecordTestLog(ctx, &model.Log{
		ChannelId:    channelId,
		Event:        "channel_disabled",
		Source:       "automatic",
		Outcome:      "succeeded",
		HTTPStatus:   status,
		ErrorCode:    code,
		ErrorMessage: reason,
		Content:      fmt.Sprintf("渠道 #%d 已自动禁用：%s", channelId, reason),
	})
	logger.SysLog(fmt.Sprintf("channel #%d has been disabled: %s", channelId, reason))
	subject := "渠道状态变更提醒"
	channelLabel := fmt.Sprintf("渠道 #%d", channelId)
	if channelName != "" {
		channelLabel = fmt.Sprintf("渠道「<strong>%s</strong>」（#%d）", html.EscapeString(channelName), channelId)
	}
	content := message.EmailTemplate(
		subject,
		fmt.Sprintf(`
			<p>您好！</p>
			<p>%s 已被系统自动禁用。</p>
			<p>禁用原因：</p>
			<p style="background-color: #f8f8f8; padding: 10px; border-radius: 4px;">%s</p>
		`, channelLabel, html.EscapeString(reason)),
	)
	notifyRootUser(subject, content)
}

func MetricDisableChannel(channelId int, successRate float64) {
	reason := fmt.Sprintf("最近 %d 次调用成功率 %.2f%%，低于阈值 %.2f%%", config.MetricQueueSize, successRate*100, config.MetricSuccessRateThreshold*100)
	disableChannel(context.Background(), channelId, "", "low_success_rate", reason, 0)
}

func EnableChannel(channelId int, channelName string) {
	EnableChannelWithContext(context.Background(), channelId, channelName, 0)
}

func EnableChannelWithContext(ctx context.Context, channelId int, channelName string, status int) {
	if !updateAutomaticChannelStatus(channelId, model.ChannelStatusEnabled) {
		return
	}
	model.RecordTestLog(ctx, &model.Log{
		ChannelId:  channelId,
		Event:      "channel_enabled",
		Source:     "automatic",
		Outcome:    "succeeded",
		HTTPStatus: status,
		Content:    fmt.Sprintf("渠道 #%d 测试成功，已自动恢复", channelId),
	})
	logger.SysLog(fmt.Sprintf("channel #%d has been enabled", channelId))
	subject := "渠道状态变更提醒"
	content := message.EmailTemplate(
		subject,
		fmt.Sprintf(`
			<p>您好！</p>
			<p>渠道「<strong>%s</strong>」（#%d）已被重新启用。</p>
			<p>您现在可以继续使用该渠道了。</p>
		`, html.EscapeString(channelName), channelId),
	)
	notifyRootUser(subject, content)
}
