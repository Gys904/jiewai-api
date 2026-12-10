package controller

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"

	"jiewai-api/common/helper"
	"jiewai-api/common/money"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/billing"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
)

type unitCharge struct {
	*billing.Reservation
	content  string
	snapshot *model.LogBilling
}

func reserveUnitCharge(ctx context.Context, meta *meta.Meta, rate *float64, version, unit string, quantity int64) (*unitCharge, *relaymodel.ErrorWithStatusCode) {
	if rate == nil {
		return nil, modelPriceError(model.ErrModelPriceNotConfigured)
	}
	unitPrice := *rate
	if !validRate(unitPrice) {
		return nil, modelPriceError(model.ErrInvalidModelPrice)
	}
	if quantity < 0 {
		return nil, openai.ErrorWrapper(errors.New("billing quantity cannot be negative"), "quota_out_of_range", http.StatusBadRequest)
	}

	scale, prices, err := newPriceScale(meta, version)
	if err != nil {
		return nil, modelPriceError(err)
	}
	var mode, rateUnit, quantityUnit string
	switch unit {
	case "image":
		mode, rateUnit, quantityUnit = "images", "张", "张"
	case "million_characters":
		mode, rateUnit, quantityUnit = "characters", "百万字符", "字符"
		scale.Quo(scale, big.NewRat(1_000_000, 1))
	case "request":
		mode, rateUnit, quantityUnit = "request", "次", "次"
	default:
		return nil, modelPriceError(model.ErrInvalidModelPrice)
	}
	scale.Mul(scale, decimalRat(unitPrice))
	amount, err := money.Ceil(tokenCost(quantity, scale))
	if err != nil {
		return nil, openai.ErrorWrapper(err, "quota_out_of_range", http.StatusBadRequest)
	}
	reservation, relayErr := reserveCharge(ctx, meta, amount)
	if relayErr != nil {
		return nil, relayErr
	}
	prices.UnitPrice, prices.Unit = &unitPrice, unit
	return &unitCharge{
		Reservation: reservation,
		content:     fmt.Sprintf("单价 %g %s / %s，用量 %d %s，分组倍率 %g，价格版本 %.12s", unitPrice, prices.Currency, rateUnit, quantity, quantityUnit, *prices.GroupRatio, prices.Version),
		snapshot:    &model.LogBilling{Mode: mode, Quantity: &quantity, ReservedAmount: amount, Prices: &prices},
	}, nil
}

func (charge *unitCharge) settle(ctx context.Context, meta *meta.Meta) {
	if ctx.Err() != nil {
		return
	}
	log := model.Log{
		UserId: meta.UserId, ChannelId: meta.ChannelId, ModelName: meta.ActualModelName, TokenName: meta.TokenName,
		Amount: charge.Amount(), Content: charge.content, IsStream: meta.IsStream,
		ElapsedTime: helper.CalcElapsedTime(meta.StartTime), Billing: charge.snapshot,
	}
	charge.ScheduleSettlement(ctx, func(ctx context.Context, reservation *billing.Reservation) {
		settleCharge(ctx, reservation, &log)
	})
}
