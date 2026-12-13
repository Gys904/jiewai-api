package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/helper"
	"jiewai-api/model"
	"jiewai-api/relay/channeltype"
)

func GetAllChannels(c *gin.Context) {
	offset, limit, ok := parsePagination(c, false)
	if !ok {
		writeInvalidPagination(c)
		return
	}
	channels, err := model.GetAllChannels(offset, limit, "limited")
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channels,
	})
	return
}

func SearchChannels(c *gin.Context) {
	keyword := c.Query("keyword")
	channels, err := model.SearchChannels(keyword)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channels,
	})
	return
}

func GetChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	channel, err := model.GetChannelById(id, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channel,
	})
	return
}

func readChannelMetadata(body io.Reader, creating bool) (model.Channel, error) {
	var input struct {
		ID       int             `json:"id"`
		Type     json.RawMessage `json:"type"`
		Key      string          `json:"key"`
		Status   int             `json:"status"`
		Name     string          `json:"name"`
		Weight   *uint           `json:"weight"`
		BaseURL  *string         `json:"base_url"`
		Group    string          `json:"group"`
		Priority *int64          `json:"priority"`
		Config   string          `json:"config"`
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return model.Channel{}, err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return model.Channel{}, errors.New("无效的渠道请求参数。")
	}
	if creating && input.ID != 0 || !creating && input.ID <= 0 {
		return model.Channel{}, errors.New("无效的渠道 ID。")
	}

	var channelType int
	if creating || input.Type != nil {
		if err := json.Unmarshal(input.Type, &channelType); err != nil || !channeltype.IsValid(channelType) {
			return model.Channel{}, model.ErrInvalidChannelType
		}
	}
	return model.Channel{
		Id: input.ID, Type: channelType, Key: input.Key, Status: input.Status, Name: input.Name,
		Weight: input.Weight, BaseURL: input.BaseURL, Group: input.Group, Priority: input.Priority, Config: input.Config,
	}, nil
}

func AddChannel(c *gin.Context) {
	channel, err := readChannelMetadata(c.Request.Body, true)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	channel.CreatedTime = helper.GetTimestamp()
	keys := strings.Split(channel.Key, "\n")
	channels := make([]model.Channel, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		localChannel := channel
		localChannel.Key = key
		channels = append(channels, localChannel)
	}
	err = model.BatchInsertChannels(channels)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func DeleteChannel(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	channel := model.Channel{Id: id}
	err := channel.Delete()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func DeleteDisabledChannel(c *gin.Context) {
	rows, err := model.DeleteDisabledChannel()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    rows,
	})
	return
}

func UpdateChannel(c *gin.Context) {
	channel, err := readChannelMetadata(c.Request.Body, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	err = channel.Update()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channel,
	})
	return
}
