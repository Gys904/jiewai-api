package controller

import (
	"net/http"
	"regexp"
	"strconv"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/i18n"
	"jiewai-api/common/logger"
	"jiewai-api/model"
)

var auditActionPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func GetSecurityLogs(c *gin.Context) {
	getAuditLogs(c, false)
}

func GetAuditLogs(c *gin.Context) {
	getAuditLogs(c, true)
}

func getAuditLogs(c *gin.Context, admin bool) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	id := c.GetInt(ctxkey.Id)
	minRole := model.RoleCommonUser
	if admin {
		minRole = model.RoleAdminUser
	}
	// Session roles can predate an account change. Check the current DB role
	// before using the caller's privileges to read protected audit records.
	var user model.User
	if id <= 0 || model.DB == nil || model.DB.WithContext(ctx).Select("id", "role", "status").Take(&user, id).Error != nil ||
		user.Status != model.UserStatusEnabled || user.Role < minRole {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权查看这些日志。"})
		return
	}
	filter, ok := parseAuditFilter(c, admin)
	if !ok {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": i18n.Translate(c, "invalid_parameter")})
		return
	}
	var logs []model.AuditLog
	var err error
	if admin {
		logs, err = model.ListAdminAuditLogs(ctx, user.Role, filter)
	} else {
		logs, err = model.ListSecurityAuditLogs(ctx, id, filter)
	}
	if err != nil {
		logger.Error(ctx, "failed to list audit logs")
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法加载日志，请重试。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": logs})
}

func parseAuditFilter(c *gin.Context, admin bool) (model.AuditLogFilter, bool) {
	filter := model.AuditLogFilter{
		Category:  c.Query("category"),
		Action:    c.Query("action"),
		Result:    c.Query("result"),
		RequestID: c.Query("request_id"),
	}
	if admin {
		filter.Actor = c.Query("actor")
	}
	if filter.Category != "" && filter.Category != model.AuditCategorySecurity && (!admin || filter.Category != model.AuditCategoryOperation) {
		return filter, false
	}
	if filter.Result != "" && filter.Result != model.AuditResultSuccess && filter.Result != model.AuditResultFailed {
		return filter, false
	}
	if filter.Action != "" && (len(filter.Action) > 64 || !auditActionPattern.MatchString(filter.Action)) {
		return filter, false
	}
	if utf8.RuneCountInString(filter.Actor) > model.AuditActorMaxLength || len(filter.RequestID) > 64 {
		return filter, false
	}
	offset, limit, ok := parsePagination(c, true)
	if !ok {
		return filter, false
	}
	filter.Offset, filter.Limit = offset, limit
	var err error
	filter.StartTimestamp, err = strconv.ParseInt(c.DefaultQuery("start_timestamp", "0"), 10, 64)
	if err != nil || filter.StartTimestamp < 0 {
		return filter, false
	}
	filter.EndTimestamp, err = strconv.ParseInt(c.DefaultQuery("end_timestamp", "0"), 10, 64)
	if err != nil || filter.EndTimestamp < 0 || (filter.EndTimestamp > 0 && filter.EndTimestamp < filter.StartTimestamp) {
		return filter, false
	}
	return filter, true
}
