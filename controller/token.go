package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/common/money"
	"jiewai-api/common/network"
	"jiewai-api/common/random"
	"jiewai-api/model"
)

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt(ctxkey.Id)
	offset, limit, ok := parsePagination(c, false)
	if !ok {
		writeInvalidPagination(c)
		return
	}

	order := c.Query("order")
	direction := c.Query("direction")
	tokens, err := model.GetAllUserTokens(userId, offset, limit, order, direction)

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
		"data":    tokens,
	})
	return
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt(ctxkey.Id)
	keyword := c.Query("keyword")
	order := c.Query("order")
	direction := c.Query("direction")
	tokens, err := model.SearchUserTokens(userId, keyword, order, direction)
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
		"data":    tokens,
	})
	return
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt(ctxkey.Id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	token, err := model.GetTokenByIds(id, userId)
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
		"data":    token,
	})
	return
}

type tokenWriteRequest struct {
	model.Token
	RemainingAmount optionalAmount                    `json:"remaining_amount"`
	UnlimitedQuota  *bool                             `json:"unlimited_quota"`
	RemainQuota     json.RawMessage                   `json:"remain_quota"`
	UsedQuota       json.RawMessage                   `json:"used_quota"`
	ModelScope      optionalTokenScopeField[string]   `json:"model_scope"`
	Models          optionalTokenScopeField[*string]  `json:"models"`
	ModelGroupIDs   optionalTokenScopeField[[]int]    `json:"model_group_ids"`
	ExpectedModels  optionalTokenScopeField[[]string] `json:"expected_models"`
}

func validateToken(token tokenWriteRequest) (tokenModelScopeEdit, error) {
	if token.RemainQuota != nil || token.UsedQuota != nil {
		return tokenModelScopeEdit{}, fmt.Errorf("请使用 remaining_amount 设置令牌剩余金额")
	}
	if token.RemainingAmount.value != nil && *token.RemainingAmount.value < 0 {
		return tokenModelScopeEdit{}, fmt.Errorf("令牌剩余金额不能为负数")
	}
	if len(token.Name) > 30 {
		return tokenModelScopeEdit{}, fmt.Errorf("令牌名称过长")
	}
	if token.Subnet != nil && *token.Subnet != "" {
		err := network.IsValidSubnets(*token.Subnet)
		if err != nil {
			return tokenModelScopeEdit{}, fmt.Errorf("无效的网段：%s", err.Error())
		}
	}
	return token.parseModelScope()
}

func AddToken(c *gin.Context) {
	var token tokenWriteRequest
	if err := c.ShouldBindJSON(&token); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	scope, err := validateToken(token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("参数错误：%s", err.Error()),
		})
		return
	}
	unlimited := token.UnlimitedQuota != nil && *token.UnlimitedQuota
	var remaining money.Amount
	if token.RemainingAmount.value != nil {
		remaining = *token.RemainingAmount.value
	} else if !unlimited {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "有限金额的令牌必须提供 remaining_amount"})
		return
	}

	cleanToken := model.Token{
		UserId:          c.GetInt(ctxkey.Id),
		Name:            token.Name,
		Key:             random.GenerateKey(),
		CreatedTime:     helper.GetTimestamp(),
		AccessedTime:    helper.GetTimestamp(),
		ExpiredTime:     token.ExpiredTime,
		RemainingAmount: remaining,
		UnlimitedQuota:  unlimited,
		Subnet:          token.Subnet,
	}
	if _, err := scope.apply(c.Request.Context(), &cleanToken); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	if err := cleanToken.Insert(); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    cleanToken,
	})
	return
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt(ctxkey.Id)
	err := model.DeleteTokenById(id, userId)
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

func UpdateToken(c *gin.Context) {
	userId := c.GetInt(ctxkey.Id)
	statusOnly := c.Query("status_only") != ""
	var token tokenWriteRequest
	if err := c.ShouldBindJSON(&token); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	scope, err := validateToken(token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("参数错误：%s", err.Error()),
		})
		return
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if statusOnly && token.Status == model.TokenStatusEnabled {
		if cleanToken.Status == model.TokenStatusExpired && cleanToken.ExpiredTime <= helper.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "令牌已过期，无法启用，请先修改令牌过期时间，或者设置为永不过期",
			})
			return
		}
		if cleanToken.Status == model.TokenStatusExhausted && cleanToken.RemainingAmount <= 0 && !cleanToken.UnlimitedQuota {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "令牌剩余金额已用尽，无法启用，请先补充令牌剩余金额，或者设置为不限制金额",
			})
			return
		}
	}
	if statusOnly {
		cleanToken.Status = token.Status
		err = cleanToken.SelectUpdate()
	} else {
		scopeChanged, scopeErr := scope.apply(c.Request.Context(), cleanToken)
		if scopeErr != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": scopeErr.Error()})
			return
		}
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.Subnet = token.Subnet
		update := cleanToken.Update
		if scopeChanged {
			update = cleanToken.UpdateWithModelScope
		}
		err = update(token.RemainingAmount.value, token.UnlimitedQuota)
	}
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
		"data":    cleanToken,
	})
	return
}
