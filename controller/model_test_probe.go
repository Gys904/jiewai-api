package controller

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"jiewai-api/common/logger"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func TestManagedModel(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	channelID := readManagedChannelID(c)
	var input struct {
		Name string `json:"name"`
	}
	if channelID == 0 || !decodeModelManagementJSON(c, &input, managedModelBodyLimit) {
		return
	}
	if input.Name == "" {
		writeManagedModelResult(c, model.ErrInvalidManagedModel)
		return
	}

	channel, entry, err := getManagedModelProbeTarget(channelID, input.Name)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeManagedModelResult(c, err)
		} else {
			logger.SysError("failed to load model test target: " + err.Error())
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法加载待测试的模型。"})
		}
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	result := probeChannelModel(ctx, channel, entry.Name, entry.Upstream, "manual", true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"success":    result.err == nil,
			"message":    result.responseMessage(),
			"elapsed_ms": result.log.ElapsedTime,
			"model_name": result.log.ModelName,
		},
	})
}

func getManagedModelProbeTarget(channelID int, name string) (*model.Channel, model.ManagedModel, error) {
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return nil, model.ManagedModel{}, err
	}
	if channel.Type == channeltype.Proxy {
		return nil, model.ManagedModel{}, gorm.ErrRecordNotFound
	}
	models, err := channel.ManagedModels()
	if err != nil {
		return nil, model.ManagedModel{}, err
	}
	for _, entry := range models {
		if entry.Name == name {
			return channel, entry, nil
		}
	}
	return nil, model.ManagedModel{}, gorm.ErrRecordNotFound
}
