package controller

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"jiewai-api/common/logger"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

const managedModelBodyLimit = 512 << 10

func GetModelManagement(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	catalog, err := model.GetModelManagement(c.Request.Context())
	if err != nil {
		logger.SysError("failed to load models: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法加载模型管理。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": catalog})
}

func FetchManagedUpstreamModels(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	channelID := readManagedChannelID(c)
	if channelID == 0 {
		return
	}
	saved, err := model.GetChannelById(channelID, true)
	if err != nil {
		writeManagedModelResult(c, err)
		return
	}
	if saved.Type == channeltype.Proxy {
		writeManagedModelResult(c, gorm.ErrRecordNotFound)
		return
	}
	input := channelModelRequest{ID: saved.Id, Type: saved.Type, BaseURL: saved.GetBaseURL()}
	endpoint, key, err := resolveChannelModelTarget(input, func(int) (*model.Channel, error) { return saved, nil })
	if err == nil {
		var names []string
		names, err = discoverChannelModels(c.Request.Context(), endpoint, saved.Type, key)
		if err == nil {
			c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": names})
			return
		}
	}
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, errChannelModelUnsupported), errors.Is(err, model.ErrInvalidChannelType),
		errors.Is(err, model.ErrInvalidChannelBaseURL), errors.Is(err, errChannelModelVersion),
		errors.Is(err, errChannelModelKey), errors.Is(err, errChannelModelSaved):
		status = http.StatusBadRequest
	}
	c.JSON(status, gin.H{"success": false, "message": err.Error()})
}

func ImportManagedModels(c *gin.Context) {
	channelID := readManagedChannelID(c)
	var input struct {
		Models []model.ManagedModelInput `json:"models"`
	}
	if channelID == 0 || !decodeModelManagementJSON(c, &input, managedModelBodyLimit) {
		return
	}
	writeManagedModelResult(c, model.ImportManagedModels(c.Request.Context(), channelID, input.Models))
}

func UpdateManagedModel(c *gin.Context) {
	channelID := readManagedChannelID(c)
	var input struct {
		model.ManagedModelUpdate
		Enabled *bool `json:"enabled"`
	}
	if channelID == 0 || !decodeModelManagementJSON(c, &input, managedModelBodyLimit) {
		return
	}
	if input.Enabled == nil {
		writeManagedModelResult(c, model.ErrInvalidManagedModel)
		return
	}
	update := input.ManagedModelUpdate
	update.Enabled = *input.Enabled
	writeManagedModelResult(c, model.UpdateManagedModel(c.Request.Context(), channelID, update))
}

func DeleteManagedModel(c *gin.Context) {
	channelID := readManagedChannelID(c)
	var input struct {
		Name            string `json:"name"`
		ExpectedVersion string `json:"expected_version"`
	}
	if channelID == 0 || !decodeModelManagementJSON(c, &input, managedModelBodyLimit) {
		return
	}
	writeManagedModelResult(c, model.DeleteManagedModel(c.Request.Context(), channelID, input.Name, input.ExpectedVersion))
}

func readManagedChannelID(c *gin.Context) int {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的渠道 ID。"})
		return 0
	}
	return id
}

func decodeModelManagementJSON(c *gin.Context, input any, limit int64) bool {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if len(c.Request.Header.Values("Content-Type")) != 1 || err != nil || mediaType != "application/json" {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"success": false, "message": "请求参数无效。"})
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err := decoder.Decode(input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数无效。"})
		return false
	}
	return true
}

func writeManagedModelResult(c *gin.Context, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
	case errors.Is(err, model.ErrInvalidManagedModel), errors.Is(err, model.ErrInvalidModelCapabilities),
		errors.Is(err, model.ErrManagedModelPriceRequired), errors.Is(err, model.ErrManagedModelFastUnsupported):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
	case errors.Is(err, model.ErrManagedModelConflict):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "渠道或模型已移除。"})
	default:
		logger.SysError("failed to update model: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法保存模型设置。"})
	}
}
