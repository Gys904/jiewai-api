package model

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/message"
	"jiewai-api/common/money"
	"jiewai-api/common/random"
)

var (
	ErrInsufficientBalance     = errors.New("用户余额不足")
	ErrInsufficientTokenAmount = errors.New("令牌可用金额不足")
	ErrUserUnavailable         = errors.New("用户状态不可用")
	ErrWalletGroupMismatch     = errors.New("用户分组不可用，请刷新后重试")

	errNegativeAmount     = errors.New("金额不能为负数")
	errInvalidReservation = errors.New("无效的预扣记录")
	errChargeCompleted    = errors.New("预扣记录已结算或退还")
)

func walletTransaction(db *gorm.DB, update func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			// SQLite ignores FOR UPDATE. Acquire the write lock before reading, rather
			// than trying to upgrade a stale read after another writer commits.
			if err := tx.Exec("UPDATE users SET balance = balance WHERE 1 = 0").Error; err != nil {
				return err
			}
		}
		return update(tx)
	})
}

func lockWalletRow(tx *gorm.DB) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}

// requireWalletWrite is for writes that must change an already locked row.
func requireWalletWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("wallet write affected %d rows, expected 1", result.RowsAffected)
	}
	return nil
}

// ReserveCharge requires a real token belonging to the payer.
func ReserveCharge(ctx context.Context, userID, tokenID int, amount money.Amount) (*ChargeReservation, error) {
	return reserveCharge(ctx, userID, tokenID, nil, amount)
}

// ReserveWalletCharge reserves against the payer alone, rechecking the group
// used to authorize and price the request under the payer's row lock.
func ReserveWalletCharge(ctx context.Context, userID int, expectedGroup string, amount money.Amount) (*ChargeReservation, error) {
	return reserveCharge(ctx, userID, 0, &expectedGroup, amount)
}

// Commit the hold and its recovery record together, even when the estimate is
// zero. A nonnil expectedGroup selects wallet-only billing, never a missing token.
func reserveCharge(ctx context.Context, userID, tokenID int, expectedGroup *string, amount money.Amount) (*ChargeReservation, error) {
	if amount < 0 {
		return nil, errNegativeAmount
	}
	walletOnly := expectedGroup != nil
	if userID <= 0 || (!walletOnly && tokenID <= 0) || (walletOnly && tokenID != 0) {
		return nil, gorm.ErrRecordNotFound
	}
	fields := []string{"id", "status", "balance"}
	if walletOnly {
		if strings.TrimSpace(*expectedGroup) == "" {
			return nil, ErrWalletGroupMismatch
		}
		fields = append(fields, "group")
	}
	charge := RelayCharge{
		ID: random.GetUUID(), Owner: random.GetUUID(), UserID: userID, TokenID: tokenID,
		HeldAmount: amount, Status: relayChargeHeld, RequestID: helper.GetRequestID(ctx),
	}
	readyToCommit := false
	err := walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		var user User
		if err := lockWalletRow(tx).Select(fields).Take(&user, "id = ?", userID).Error; err != nil {
			return err
		}
		if user.Status != UserStatusEnabled {
			return ErrUserUnavailable
		}
		var token *Token
		if walletOnly {
			if user.Group != *expectedGroup {
				return ErrWalletGroupMismatch
			}
		} else {
			var err error
			token, err = lockChargeToken(tx, userID, tokenID)
			if err != nil {
				return err
			}
			if token == nil {
				return gorm.ErrRecordNotFound
			}
			if err := token.chargeStatus(helper.GetTimestamp()); err != nil {
				return err
			}
			charge.Limited = !token.UnlimitedQuota
		}
		if user.Balance < amount {
			return ErrInsufficientBalance
		}
		if charge.Limited && token.RemainingAmount < amount {
			return ErrInsufficientTokenAmount
		}
		if amount > 0 {
			if err := requireWalletWrite(tx.Model(&user).Update("balance", user.Balance-amount)); err != nil {
				return err
			}
			if charge.Limited {
				if err := requireWalletWrite(tx.Model(token).Update("remaining_amount", token.RemainingAmount-amount)); err != nil {
					return err
				}
			}
		}
		now, err := relayChargeNow(tx)
		if err != nil {
			return err
		}
		charge.LeaseUntil = now + int64(RelayChargeLease/time.Second)
		if err := tx.Create(&charge).Error; err != nil {
			return err
		}
		readyToCommit = true
		return nil
	})
	if err != nil {
		// A lost commit acknowledgment is not permission to issue another hold.
		// If we cannot confirm this exact attempt, it was never sent and recovery
		// will release it if it did commit.
		if !readyToCommit || ctx.Err() != nil {
			return nil, err
		}
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var saved RelayCharge
		if lookupErr := DB.WithContext(check).Take(&saved, "id = ? AND owner = ?", charge.ID, charge.Owner).Error; lookupErr != nil || saved.Status != relayChargeHeld {
			return nil, err
		}
		charge = saved
	}
	return &ChargeReservation{state: &chargeReservationState{record: charge}}, nil
}

func lockChargeToken(tx *gorm.DB, userID, tokenID int) (*Token, error) {
	var token Token
	result := lockWalletRow(tx).Select("id", "status", "expired_time", "remaining_amount", "unlimited_quota", "spent_amount", "accessed_time").
		Find(&token, "id = ? AND user_id = ?", tokenID, userID)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &token, nil
}

func applyRelayCharge(tx *gorm.DB, user *User, token *Token, charge RelayCharge, actual money.Amount, countSuccess bool, now int64) (money.Amount, error) {
	// Both amounts are nonnegative. Only the difference moves available funds.
	adjustment := charge.HeldAmount - actual
	balance, err := money.Add(user.Balance, adjustment)
	if err != nil {
		return 0, err
	}
	updates := make(map[string]any, 3)
	if adjustment != 0 {
		updates["balance"] = balance
	}
	if actual > 0 {
		spent, err := money.Add(user.SpentAmount, actual)
		if err != nil {
			return 0, err
		}
		updates["spent_amount"] = spent
	}
	if countSuccess {
		if user.RequestCount >= math.MaxInt32 { // request_count is an INT across dialects.
			return 0, errors.New("请求次数超出范围")
		}
		updates["request_count"] = user.RequestCount + 1
	}
	if len(updates) > 0 {
		if err := requireWalletWrite(tx.Model(user).Updates(updates)); err != nil {
			return 0, err
		}
	}
	// A wallet-only charge or a deleted key has no key ledger to update.
	if token != nil {
		updates := make(map[string]any, 3)
		if charge.Limited && adjustment != 0 {
			remaining, err := money.Add(token.RemainingAmount, adjustment)
			if err != nil {
				return 0, err
			}
			updates["remaining_amount"] = remaining
		}
		if actual > 0 {
			spent, err := money.Add(token.SpentAmount, actual)
			if err != nil {
				return 0, err
			}
			updates["spent_amount"] = spent
		}
		if (countSuccess || actual > 0) && now > token.AccessedTime {
			updates["accessed_time"] = now
		}
		if len(updates) > 0 {
			if err := requireWalletWrite(tx.Model(token).Updates(updates)); err != nil {
				return 0, err
			}
		}
	}
	if actual > 0 && charge.ChannelID > 0 {
		if err := addChannelSpend(tx, charge.ChannelID, actual); err != nil {
			return 0, err
		}
	}
	return balance, nil
}

func notifyRelayLowBalance(email string, before, after, held money.Amount) {
	if email == "" || !lowBalanceAfterCharge(before, after, held) {
		return
	}
	config.OptionMapRWMutex.RLock()
	smtpEnabled, serverAddress := config.SMTPServer != "", config.ServerAddress
	config.OptionMapRWMutex.RUnlock()
	if smtpEnabled {
		go sendLowBalanceEmail(email, serverAddress, after)
	}
}

func addChannelSpend(tx *gorm.DB, id int, amount money.Amount) error {
	var channel Channel
	result := lockWalletRow(tx).Select("id", "spent_amount").Find(&channel, "id = ?", id)
	if result.Error != nil || result.RowsAffected == 0 {
		// An ephemeral or deleted channel has no spend total to update.
		return result.Error
	}
	spent, err := money.Add(channel.SpentAmount, amount)
	if err != nil {
		return err
	}
	return requireWalletWrite(tx.Model(&channel).Update("spent_amount", spent))
}

func lowBalanceAfterCharge(current, after, held money.Amount) bool {
	_, _, _, threshold, _ := config.LedgerOptions()
	// The current balance already reflects this request's hold. An overflowing
	// notional balance before this charge is higher than any representable threshold.
	before, overflow := money.Add(current, held)
	return (after <= 0 && (overflow != nil || before >= 0)) ||
		(after < threshold && (overflow != nil || before >= threshold))
}

func sendLowBalanceEmail(email, serverAddress string, balance money.Amount) {
	const subject = "余额提醒"
	text := "您的余额即将用尽"
	if balance <= 0 {
		text = "您的余额已用尽"
	}
	topUpLink := html.EscapeString(serverAddress + "/topup")
	content := message.EmailTemplate(subject, fmt.Sprintf(`
		<p>您好！</p>
		<p>%s，当前余额为 <strong>%s</strong>。</p>
		<p>为了不影响您的使用，请及时充值。</p>
		<p><a href="%s">立即充值</a></p>
		<p>如果按钮无法点击，请复制以下链接到浏览器中打开：%s</p>
	`, text, html.EscapeString(common.LogAmount(balance)), topUpLink, topUpLink))
	if err := message.SendEmail(subject, email, content); err != nil {
		logger.SysError("failed to send low balance email: " + err.Error())
	}
}
