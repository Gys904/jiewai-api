package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"jiewai-api/common/i18n"
	"jiewai-api/common/logger"
	"jiewai-api/model"

	"github.com/gin-gonic/gin"
)

func GetModelPrices(c *gin.Context) {
	var prices []model.ModelPrice
	var err error
	if c.Query("include_inactive") == "1" {
		prices, err = model.GetManagedModelPrices(c.Request.Context())
	} else {
		prices, err = model.GetModelPrices()
	}
	if err != nil {
		logger.SysError("failed to list model prices: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法加载模型价格。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": prices})
}

func UpdateModelPrice(c *gin.Context) {
	var input struct {
		ModelName       string          `json:"model_name"`
		ChannelType     *int            `json:"channel_type"`
		ChannelID       *int            `json:"channel_id"`
		ExpectedVersion *string         `json:"expected_version"`
		ContextTiers    json.RawMessage `json:"context_tiers"`
		model.ModelPriceRates
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	decoder := json.NewDecoder(body)
	err := decoder.Decode(&input)
	if err == nil && input.ContextTiers != nil {
		// An omitted array preserves the saved intervals. An empty array clears them.
		err = json.Unmarshal(input.ContextTiers, &input.ModelPriceRates.ContextTiers)
	}
	if err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF ||
		(input.ContextTiers != nil && input.ModelPriceRates.ContextTiers == nil) ||
		input.ModelName == "" || input.ChannelType == nil ||
		input.ChannelID != nil && (*input.ChannelID <= 0 || input.ExpectedVersion == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": i18n.Translate(c, "invalid_parameter")})
		return
	}
	row := model.ModelPrice{
		ModelName:       input.ModelName,
		ChannelType:     *input.ChannelType,
		ModelPriceRates: input.ModelPriceRates,
	}
	if input.ChannelID == nil {
		row, err = model.UpdateModelPrice(row, input.ExpectedVersion)
	} else {
		row, err = model.UpdateManagedModelPrice(c.Request.Context(), *input.ChannelID, row, input.ExpectedVersion)
	}
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": row})
	case errors.Is(err, model.ErrInvalidModelPrice), errors.Is(err, model.ErrUnsupportedPricing):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
	case errors.Is(err, model.ErrModelNotEnabled), errors.Is(err, model.ErrModelPriceChanged):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
	default:
		logger.SysError("failed to save model price: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法保存模型价格。"})
	}
}
