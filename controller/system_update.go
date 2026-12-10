package controller

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/internal/selfupdate"
	"jiewai-api/model"
)

var onlineUpdate *selfupdate.Manager

func SetOnlineUpdate(manager *selfupdate.Manager) {
	onlineUpdate = manager
}

func GetOnlineUpdate(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireCurrentRoot(c) {
		return
	}
	if onlineUpdate == nil || !config.IsMasterNode {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": selfupdate.View{CurrentVersion: common.Version}})
		return
	}
	view, err := onlineUpdate.Status(c.Request.Context(), c.Query("check") == "1")
	if err != nil {
		logger.Error(c.Request.Context(), "online update check: "+err.Error())
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "无法查询在线升级状态，请稍后重试。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": view})
}

func StartOnlineUpdate(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireCurrentRoot(c) {
		return
	}
	if onlineUpdate == nil || !config.IsMasterNode {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "当前部署方式未启用在线升级。"})
		return
	}
	var request struct {
		Version string `json:"version"`
	}
	contentType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if contentType != "application/json" || decoder.Decode(&request) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的升级请求。"})
		return
	}
	view, err := onlineUpdate.Start(request.Version)
	switch {
	case errors.Is(err, selfupdate.ErrUpdateInProgress):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "已有升级任务正在进行。"})
	case errors.Is(err, selfupdate.ErrInvalidTarget):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请选择高于当前版本的正式版。"})
	case err != nil:
		logger.Error(c.Request.Context(), "online update start: "+err.Error())
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "无法启动在线升级，请稍后重试。"})
	default:
		if err := model.RecordAuditLog(c.Request.Context(), &model.AuditLog{
			Category: model.AuditCategoryOperation, Action: "system_update_start", TargetType: "system_update", TargetID: request.Version,
			ActorID: c.GetInt(ctxkey.Id), Actor: c.GetString(ctxkey.Username), RootOnly: true, Result: model.AuditResultSuccess,
			Method: c.Request.Method, Route: c.FullPath(),
		}); err != nil {
			logger.Error(c.Request.Context(), "failed to audit the upgrade request")
		}
		c.JSON(http.StatusAccepted, gin.H{"success": true, "data": view})
	}
}
