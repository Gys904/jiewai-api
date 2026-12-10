package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common"
	"jiewai-api/common/helper"
	"jiewai-api/common/money"
)

const (
	RedemptionCodeStatusEnabled  = 1 // don't use 0, 0 is the default value!
	RedemptionCodeStatusDisabled = 2 // also don't use 0
	RedemptionCodeStatusUsed     = 3 // also don't use 0
)

type Redemption struct {
	Id           int          `json:"id"`
	UserId       int          `json:"user_id"`
	Key          string       `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status       int          `json:"status" gorm:"default:1"`
	Name         string       `json:"name" gorm:"index"`
	Amount       money.Amount `json:"amount" gorm:"type:bigint;not null;default:0"`
	CreatedTime  int64        `json:"created_time" gorm:"bigint"`
	RedeemedTime int64        `json:"redeemed_time" gorm:"bigint"`
	Count        int          `json:"count" gorm:"-:all"` // only for api request
}

func GetAllRedemptions(startIdx int, num int) ([]*Redemption, error) {
	var redemptions []*Redemption
	var err error
	err = DB.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	return redemptions, err
}

func SearchRedemptions(keyword string) (redemptions []*Redemption, err error) {
	err = DB.Where("id = ? or name LIKE ?", keyword, keyword+"%").Find(&redemptions).Error
	return redemptions, err
}

func GetRedemptionById(id int) (*Redemption, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	var err error = nil
	err = DB.First(&redemption, "id = ?", id).Error
	return &redemption, err
}

func Redeem(ctx context.Context, key string, userId int) (money.Amount, error) {
	if key == "" {
		return 0, errors.New("未提供兑换码")
	}
	if userId == 0 {
		return 0, errors.New("无效的 user id")
	}
	var redemption Redemption
	var change userBalanceChange
	err := walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		// The SQL diagnostic logger can interpolate query parameters.
		lookup := lockWalletRow(tx.Session(&gorm.Session{Logger: gormlogger.Discard})).Select("id", "status", "amount")
		if err := lookup.Where(clause.Eq{Column: "key", Value: key}).Take(&redemption).Error; err != nil {
			return errors.New("无效的兑换码")
		}
		if redemption.Status != RedemptionCodeStatusEnabled {
			return errors.New("该兑换码已被使用")
		}
		if redemption.Amount <= 0 {
			return errors.New("兑换码金额必须大于零")
		}
		var err error
		change, err = creditUserBalance(tx, userId, redemption.Amount)
		if err != nil {
			return err
		}
		redemption.RedeemedTime = helper.GetTimestamp()
		redemption.Status = RedemptionCodeStatusUsed
		return requireWalletWrite(tx.Model(&redemption).Select("redeemed_time", "status").Updates(&redemption))
	})
	if err != nil {
		return 0, fmt.Errorf("兑换失败，%w", err)
	}
	change.record(ctx, &Log{
		UserId:    userId,
		Type:      LogTypeTopup,
		Event:     "redemption",
		Content:   fmt.Sprintf("通过兑换码充值 %s", common.LogAmount(redemption.Amount)),
		Reference: strconv.Itoa(redemption.Id),
	})
	return redemption.Amount, nil
}

func (redemption *Redemption) Insert() error {
	var err error
	err = DB.Create(redemption).Error
	return err
}

// SelectUpdate changes status without reactivating a code that has been redeemed.
func (redemption *Redemption) SelectUpdate() error {
	result := DB.Model(&Redemption{}).Where("id = ? AND status <> ?", redemption.Id, RedemptionCodeStatusUsed).Update("status", redemption.Status)
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	// Some databases report zero affected rows when the supplied status already matches.
	var current Redemption
	if err := DB.Select("status").Take(&current, "id = ?", redemption.Id).Error; err != nil {
		return err
	}
	if current.Status == RedemptionCodeStatusUsed {
		return errors.New("该兑换码已被使用")
	}
	return nil
}

// Update changes the editable fields without disturbing redemption state.
func (redemption *Redemption) Update() error {
	return DB.Model(redemption).Select("name", "amount").Updates(redemption).Error
}

func (redemption *Redemption) Delete() error {
	var err error
	err = DB.Delete(redemption).Error
	return err
}

func DeleteRedemptionById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	err = DB.Where(redemption).First(&redemption).Error
	if err != nil {
		return err
	}
	return redemption.Delete()
}
