package controller

import (
	"encoding/json"
	"math/big"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/money"
	"jiewai-api/model"
	relaymodel "jiewai-api/relay/model"
)

func GetSubscription(c *gin.Context) {
	var remaining, spent money.Amount
	var err error
	var token *model.Token
	var expiredTime int64
	if config.DisplayTokenStatEnabled {
		token, err = model.GetTokenById(c.GetInt(ctxkey.TokenId))
		if err == nil {
			expiredTime = token.ExpiredTime
			remaining, spent = token.RemainingAmount, token.SpentAmount
		}
	} else {
		var user *model.User
		user, err = model.GetUserById(c.GetInt(ctxkey.Id), false)
		if err == nil {
			remaining, spent = user.Balance, user.SpentAmount
		}
	}
	if expiredTime <= 0 {
		expiredTime = 0
	}
	if err != nil {
		c.JSON(200, gin.H{"error": relaymodel.Error{Message: err.Error(), Type: "upstream_error"}})
		return
	}

	amount := json.Number("100000000") // legacy unlimited-token sentinel
	if token == nil || !token.UnlimitedQuota {
		// The displayed limit is not a ledger balance: both terms can fit in
		// money.Amount even if their sum cannot.
		totalAtoms := new(big.Int).Add(big.NewInt(int64(remaining)), big.NewInt(int64(spent)))
		amount = legacyBillingNumber(totalAtoms, money.Scale, 8)
	}
	c.JSON(200, gin.H{
		"object":                "billing_subscription",
		"has_payment_method":    true,
		"soft_limit_usd":        amount,
		"hard_limit_usd":        amount,
		"system_hard_limit_usd": amount,
		"access_until":          expiredTime,
	})
}

func GetUsage(c *gin.Context) {
	var spent money.Amount
	var err error
	if config.DisplayTokenStatEnabled {
		var token *model.Token
		token, err = model.GetTokenById(c.GetInt(ctxkey.TokenId))
		if err == nil {
			spent = token.SpentAmount
		}
	} else {
		spent, err = model.GetUserSpentAmount(c.GetInt(ctxkey.Id))
	}
	if err != nil {
		c.JSON(200, gin.H{"error": relaymodel.Error{Message: err.Error(), Type: "jiewai_api_error"}})
		return
	}
	c.JSON(200, gin.H{
		"object":      "list",
		"total_usage": legacyBillingNumber(big.NewInt(int64(spent)), money.Scale/100, 6),
	})
}

// Legacy OpenAI-shaped responses still emit exact JSON numbers. Dividing by
// a smaller scale for usage preserves its historical ×100 without overflowing.
func legacyBillingNumber(atoms *big.Int, scale int64, precision int) json.Number {
	return json.Number(new(big.Rat).SetFrac(atoms, big.NewInt(scale)).FloatString(precision))
}
