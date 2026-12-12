package model

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
)

const (
	TokenStatusEnabled   = 1 // don't use 0, 0 is the default value!
	TokenStatusDisabled  = 2 // also don't use 0
	TokenStatusExpired   = 3
	TokenStatusExhausted = 4
)

var errTokenExpired = errors.New("该令牌已过期")

type Token struct {
	Id              int          `json:"id"`
	UserId          int          `json:"user_id"`
	Key             string       `json:"key" gorm:"type:char(48);uniqueIndex"`
	Status          int          `json:"status" gorm:"default:1"`
	Name            string       `json:"name" gorm:"index" `
	CreatedTime     int64        `json:"created_time" gorm:"bigint"`
	AccessedTime    int64        `json:"accessed_time" gorm:"bigint"`
	ExpiredTime     int64        `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainingAmount money.Amount `json:"remaining_amount" gorm:"type:bigint;not null;default:0"`
	UnlimitedQuota  bool         `json:"unlimited_quota" gorm:"default:false"`
	SpentAmount     money.Amount `json:"spent_amount" gorm:"type:bigint;not null;default:0"`
	Models          *string      `json:"models" gorm:"type:text"` // allowed model aliases (a snapshot for group scope)
	ModelGroupIDs   []int        `json:"model_group_ids,omitempty" gorm:"serializer:json;type:text"`
	Subnet          *string      `json:"subnet" gorm:"default:''"` // allowed subnet
}

func orderUserTokens(query *gorm.DB, order string, direction string) *gorm.DB {
	sortDirection := "desc"
	if direction == "ascending" {
		sortDirection = "asc"
	}

	switch order {
	case "remaining_amount":
		return query.Order("unlimited_quota " + sortDirection + ", remaining_amount " + sortDirection + ", id desc")
	case "name", "spent_amount", "expired_time", "status", "accessed_time", "created_time":
		return query.Order(order + " " + sortDirection + ", id desc")
	default:
		return query.Order("id desc")
	}
}

func GetAllUserTokens(userId int, startIdx int, num int, order string, direction string) ([]*Token, error) {
	var tokens []*Token
	query := orderUserTokens(DB.Where("user_id = ?", userId), order, direction)
	err := query.Limit(num).Offset(startIdx).Find(&tokens).Error
	return tokens, err
}

func SearchUserTokens(userId int, keyword string, order string, direction string) (tokens []*Token, err error) {
	query := DB.Where("user_id = ?", userId).Where("name LIKE ?", keyword+"%")
	if order != "" {
		query = orderUserTokens(query, order, direction)
	}
	err = query.Find(&tokens).Error
	return tokens, err
}

func ValidateUserToken(key string) (*Token, error) {
	if key == "" {
		return nil, errors.New("未提供令牌")
	}
	var token Token
	// Authorization always sees current funds and status. Do not interpolate the secret in SQL logs.
	lookup := DB.Session(&gorm.Session{Logger: gormlogger.Discard})
	if err := lookup.Where(clause.Eq{Column: "key", Value: key}).Take(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("无效的令牌")
		}
		logger.SysError("token lookup failed: " + err.Error())
		return nil, errors.New("令牌验证失败")
	}
	if err := token.chargeStatus(helper.GetTimestamp()); err != nil {
		if errors.Is(err, errTokenExpired) && token.Status == TokenStatusEnabled {
			// An admin may have edited the token since this read.
			if err := DB.Model(&Token{}).Where("id = ? AND status = ? AND expired_time = ?", token.Id, token.Status, token.ExpiredTime).
				Update("status", TokenStatusExpired).Error; err != nil {
				logger.SysError("failed to update token status: " + err.Error())
			}
		}
		return nil, err
	}
	if !token.UnlimitedQuota && token.RemainingAmount <= 0 {
		// A temporary reservation may have used all available funds. A refund can make the key usable again.
		return nil, ErrInsufficientTokenAmount
	}
	if len(token.ModelGroupIDs) != 0 && (token.Models == nil || *token.Models == "") {
		// A missing snapshot must not make a group-scoped token unrestricted.
		return nil, errors.New("令牌模型权限无效")
	}
	return &token, nil
}

func (t *Token) chargeStatus(now int64) error {
	switch t.Status {
	case TokenStatusExhausted:
		return ErrInsufficientTokenAmount
	case TokenStatusExpired:
		return errTokenExpired
	case TokenStatusEnabled:
		if t.ExpiredTime != -1 && t.ExpiredTime < now {
			return errTokenExpired
		}
		return nil
	default:
		return errors.New("该令牌状态不可用")
	}
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	err := DB.First(&token, "id = ? and user_id = ?", id, userId).Error
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	token := Token{Id: id}
	err := DB.First(&token, "id = ?", id).Error
	return &token, err
}

func (t *Token) Insert() error {
	return DB.Create(t).Error
}

// Update preserves model permissions and only writes the remaining amount and limit mode when explicitly supplied.
func (t *Token) Update(remaining *money.Amount, unlimited *bool) error {
	return t.update(remaining, unlimited, false)
}

// UpdateWithModelScope writes the whitelist and group IDs together with the other edited fields.
func (t *Token) UpdateWithModelScope(remaining *money.Amount, unlimited *bool) error {
	return t.update(remaining, unlimited, true)
}

func (t *Token) update(remaining *money.Amount, unlimited *bool, writeModelScope bool) error {
	fields := []string{"name", "expired_time", "subnet"}
	if writeModelScope {
		fields = append(fields, "models", "model_group_ids")
	}
	if unlimited != nil {
		t.UnlimitedQuota = *unlimited
		fields = append(fields, "unlimited_quota")
	}
	if remaining == nil {
		return DB.Model(t).Select(fields).Updates(t).Error
	}
	requested := *remaining
	fields = append(fields, "remaining_amount")
	return walletTransaction(DB, func(tx *gorm.DB) error {
		// Match the relay's lock order when changing refundable funds.
		if _, err := readUserBalance(lockWalletRow(tx), t.UserId); err != nil {
			return err
		}
		token, err := lockChargeToken(tx, t.UserId, t.Id)
		if err != nil {
			return err
		}
		if token == nil {
			return gorm.ErrRecordNotFound
		}
		if err := checkRelayRefundHeadroom(tx, t.UserId, t.Id, requested); err != nil {
			return err
		}
		t.RemainingAmount = requested
		return tx.Model(t).Select(fields).Updates(t).Error
	})
}

// SelectUpdate updates only the status of the token.
func (t *Token) SelectUpdate() error {
	return DB.Model(t).Update("status", t.Status).Error
}

func (t *Token) Delete() error {
	return DB.Delete(t).Error
}

func DeleteTokenById(id int, userId int) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	err = DB.Where(token).First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}
