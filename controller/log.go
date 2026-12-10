package controller

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/model"
)

func parseLogFilter(c *gin.Context, admin bool) (model.LogFilter, bool) {
	filter := model.LogFilter{
		Category: c.Query("category"), ModelName: c.Query("model_name"), TokenName: c.Query("token_name"),
		RequestId: strings.TrimSpace(c.Query("request_id")), Protocol: c.Query("protocol"), Outcome: c.Query("outcome"),
		Event: c.Query("event"), Source: c.Query("source"),
	}
	var err error
	filter.Type, err = strconv.Atoi(c.DefaultQuery("type", "0"))
	if err != nil || filter.Type < model.LogTypeUnknown || filter.Type > model.LogTypeCallResult || len(filter.RequestId) > 128 {
		return filter, false
	}
	switch filter.Category {
	case "":
	case "call":
		if filter.Type != 0 && filter.Type != model.LogTypeConsume && filter.Type != model.LogTypeCallResult {
			return filter, false
		}
	case "quota":
		if filter.Type != 0 && filter.Type != model.LogTypeTopup && filter.Type != model.LogTypeManage && filter.Type != model.LogTypeSystem {
			return filter, false
		}
	case "channel":
		if !admin || (filter.Type != 0 && filter.Type != model.LogTypeTest) {
			return filter, false
		}
	default:
		return filter, false
	}
	if admin {
		filter.Username = c.Query("username")
		filter.Channel, _ = strconv.Atoi(c.Query("channel"))
	}
	filter.StartTimestamp, _ = strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	filter.EndTimestamp, _ = strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	return filter, true
}

func GetAllLogs(c *gin.Context) {
	getLogs(c, nil)
}

func GetUserLogs(c *gin.Context) {
	userId := c.GetInt(ctxkey.Id)
	getLogs(c, &userId)
}

func getLogs(c *gin.Context, userId *int) {
	filter, validFilter := parseLogFilter(c, userId == nil)
	offset, limit, validPage := parsePagination(c, false)
	if !validFilter || !validPage {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "无效的日志筛选条件"})
		return
	}
	logs, err := model.ListLogs(filter, userId, offset, limit)
	writeLogResult(c, logs, err)
}

func SearchAllLogs(c *gin.Context) {
	logs, err := model.SearchAllLogs(c.Query("keyword"))
	writeLogResult(c, logs, err)
}

func SearchUserLogs(c *gin.Context) {
	logs, err := model.SearchUserLogs(c.GetInt(ctxkey.Id), c.Query("keyword"))
	writeLogResult(c, logs, err)
}

func GetLogsStat(c *gin.Context) {
	getLogStat(c, nil)
}

func GetLogsSelfStat(c *gin.Context) {
	userId := c.GetInt(ctxkey.Id)
	getLogStat(c, &userId)
}

func getLogStat(c *gin.Context, userId *int) {
	filter, ok := parseLogFilter(c, userId == nil)
	if !ok {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "无效的日志筛选条件"})
		return
	}
	if userId != nil && filter.Category == "" {
		// Keep the legacy self statistics filters for existing API clients.
		filter.Channel, _ = strconv.Atoi(c.Query("channel"))
	}
	amount, err := model.SumLogAmount(filter, userId)
	writeLogResult(c, gin.H{"amount": amount}, err)
}

func DeleteHistoryLogs(c *gin.Context) {
	if !requireCurrentRoot(c) {
		return
	}
	cutoff, _ := strconv.ParseInt(c.Query("target_timestamp"), 10, 64)
	category := c.Query("category")
	if cutoff <= 0 || !model.ValidLogRetentionCategory(category) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "请选择日志类别和有效的截止时间"})
		return
	}
	count, err := model.PurgeLogs(category, cutoff)
	writeLogResult(c, count, err)
}

func GetLogRetention(c *gin.Context) {
	if requireCurrentRoot(c) {
		writeLogResult(c, model.GetLogRetention(), nil)
	}
}

func SetLogRetention(c *gin.Context) {
	if !requireCurrentRoot(c) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil || model.ValidateLogRetention(string(body)) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "日志保留期限须为 0 至 3650 天的整数"})
		return
	}
	err = model.UpdateOption(model.LogRetentionOption, string(body))
	writeLogResult(c, model.GetLogRetention(), err)
}

func GetRuntimeLogs(c *gin.Context) {
	if !requireCurrentRoot(c) {
		return
	}
	requestId := strings.TrimSpace(c.Query("request_id"))
	if requestId == "" || len(requestId) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请输入有效的请求 ID"})
		return
	}
	logs, err := model.ListRuntimeLogs(requestId)
	writeLogResult(c, logs, err)
}

func requireCurrentRoot(c *gin.Context) bool {
	var user model.User
	if err := model.DB.WithContext(c.Request.Context()).Select("role", "status").Take(&user, c.GetInt(ctxkey.Id)).Error; err == nil &&
		user.Role >= model.RoleRootUser && user.Status == model.UserStatusEnabled {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "需要超级管理员权限"})
	return false
}

func writeLogResult(c *gin.Context, data any, err error) {
	c.Header("Cache-Control", "no-store")
	if err != nil {
		logger.Error(c.Request.Context(), "log operation failed: "+err.Error())
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "日志操作失败，请重试。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": data})
}
