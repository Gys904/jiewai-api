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

func systemReleaseNotice(c *gin.Context) (selfupdate.ReleaseSnapshot, error) {
	if c.Query("check") == "1" {
		return selfupdate.CheckReleaseNotice(c.Request.Context(), common.Version)
	}
	return selfupdate.CachedReleaseNotice(common.Version), nil
}

func systemReleaseCheckMessage(c *gin.Context, err error) string {
	if err == nil {
		return ""
	}
	logger.Error(c.Request.Context(), "online release check: "+err.Error())
	return "检查更新失败，请稍后重试。"
}

// GetSystemReleases exposes publisher information, never installer or job state.
func GetSystemReleases(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	snapshot, err := systemReleaseNotice(c)
	c.JSON(http.StatusOK, gin.H{
		"success": true, "message": systemReleaseCheckMessage(c, err),
		"data": gin.H{
			"current_version": common.Version,
			"published":       snapshot.Published,
			"checked_at":      snapshot.CheckedAt,
			"release_status":  snapshot.ReleaseStatus,
		},
	})
}

func GetOnlineUpdate(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireCurrentRoot(c) {
		return
	}
	if onlineUpdate == nil || !config.IsMasterNode {
		snapshot, err := systemReleaseNotice(c)
		view := selfupdate.View{
			CurrentVersion: common.Version, Published: snapshot.Published,
			CheckedAt: snapshot.CheckedAt, ReleaseStatus: snapshot.ReleaseStatus, UnavailableReason: "unmanaged",
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": systemReleaseCheckMessage(c, err), "data": view})
		return
	}
	view, err := onlineUpdate.Status(c.Request.Context(), c.Query("check") == "1")
	var message string
	if view.UnavailableReason == "state_unavailable" {
		if err != nil {
			logger.Error(c.Request.Context(), "online update status: "+err.Error())
		}
		message = "升级任务状态暂不可用，请稍后重新查询。"
	} else {
		message = systemReleaseCheckMessage(c, err)
	}
	// Unavailable reads are not evidence that a previously accepted job vanished.
	c.JSON(http.StatusOK, gin.H{"success": true, "message": message, "data": view})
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
		Version       string  `json:"version"`
		RequestID     string  `json:"request_id"`
		PreviousJobID *string `json:"previous_job_id"`
	}
	const invalidRequest = "无效的升级请求。"
	contentType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if contentType != "application/json" || decoder.Decode(&request) != nil || request.PreviousJobID == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": invalidRequest})
		return
	}
	view, created, err := onlineUpdate.Start(request.Version, request.RequestID, *request.PreviousJobID)
	switch {
	case errors.Is(err, selfupdate.ErrUpdateInProgress):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "已有升级任务正在进行。"})
	case errors.Is(err, selfupdate.ErrStaleJob):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "升级状态已变化，请重新检查后再确认。"})
	case errors.Is(err, selfupdate.ErrInvalidRequest):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": invalidRequest})
	case errors.Is(err, selfupdate.ErrInvalidTarget):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "所选版本当前不可安装，请重新检查更新。"})
	case err != nil:
		logger.Error(c.Request.Context(), "online update start: "+err.Error())
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "无法启动在线升级，请稍后重试。"})
	default:
		if created {
			if err := model.RecordAuditLog(c.Request.Context(), &model.AuditLog{
				Category: model.AuditCategoryOperation, Action: "system_update_start", TargetType: "system_update", TargetID: request.Version,
				ActorID: c.GetInt(ctxkey.Id), Actor: c.GetString(ctxkey.Username), RootOnly: true, Result: model.AuditResultSuccess,
				Method: c.Request.Method, Route: c.FullPath(),
			}); err != nil {
				logger.Error(c.Request.Context(), "failed to audit the upgrade request")
			}
		}
		c.JSON(http.StatusAccepted, gin.H{"success": true, "data": view})
	}
}
