package common

import (
	"jiewai-api/common/config"
	"jiewai-api/common/money"
)

func LogAmount(amount money.Amount) string {
	return amount.String() + " " + config.DisplayCurrencyLabel()
}
