package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/i18n"
	"jiewai-api/common/logger"
	"jiewai-api/model"
)

const modelGroupRequestLimit = 1 << 20

type modelGroupRequest struct {
	Name            string   `json:"name"`
	ModelNames      []string `json:"model_names"`
	ExpectedVersion int      `json:"expected_version"`
}

func CreateModelGroup(c *gin.Context) {
	input, ok := readModelGroupFields(c)
	if !ok {
		return
	}
	group, err := model.CreateModelGroup(c.Request.Context(), input.Name, input.ModelNames)
	if err != nil {
		writeModelGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": group})
}

func UpdateModelGroup(c *gin.Context) {
	id, ok := readModelGroupID(c)
	if !ok {
		return
	}
	input, ok := readModelGroupFields(c)
	if !ok {
		return
	}
	group, err := model.UpdateModelGroup(c.Request.Context(), id, input.ExpectedVersion, input.Name, input.ModelNames)
	if err != nil {
		writeModelGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": group})
}

func DeleteModelGroup(c *gin.Context) {
	id, ok := readModelGroupID(c)
	if !ok {
		return
	}
	var input struct {
		ExpectedVersion int `json:"expected_version"`
	}
	if !decodeModelManagementJSON(c, &input, modelGroupRequestLimit) {
		return
	}
	if err := model.DeleteModelGroup(c.Request.Context(), id, input.ExpectedVersion); err != nil {
		writeModelGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}

func readModelGroupID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": i18n.Translate(c, "invalid_parameter")})
		return 0, false
	}
	return id, true
}

func readModelGroupFields(c *gin.Context) (modelGroupRequest, bool) {
	var input modelGroupRequest
	if !decodeModelManagementJSON(c, &input, modelGroupRequestLimit) {
		return input, false
	}
	if input.ModelNames == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": i18n.Translate(c, "invalid_parameter")})
		return input, false
	}
	return input, true
}

func writeModelGroupError(c *gin.Context, err error) {
	var status int
	switch {
	case errors.Is(err, model.ErrInvalidModelGroupName), errors.Is(err, model.ErrInvalidModelGroupVersion), errors.Is(err, model.ErrInvalidModelGroupMembers):
		status = http.StatusBadRequest
	case errors.Is(err, model.ErrModelGroupNotFound):
		status = http.StatusNotFound
	case errors.Is(err, model.ErrModelGroupNameExists), errors.Is(err, model.ErrModelGroupChanged):
		status = http.StatusConflict
	default:
		logger.SysError(fmt.Sprintf("failed to modify model group (%s): %T", c.Request.Method, err))
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "无法处理模型分组，请稍后重试。"})
		return
	}
	c.JSON(status, gin.H{"success": false, "message": err.Error()})
}
