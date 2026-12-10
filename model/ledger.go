package model

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/message"
	"jiewai-api/common/money"
)

var (
	ErrInsufficientBalance     = errors.New("用户余额不足")
	ErrInsufficientTokenAmount = errors.New("令牌可用金额不足")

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

// ChargeReservation is the handle for one committed hold. Copies share a single completion state.
type ChargeReservation struct {
	state *chargeReservationState
}

type chargeReservationState struct {
	mu        sync.Mutex
	completed bool
	userID    int
	tokenID   int
	amount    money.Amount
	limited   bool
}

// ReserveCharge checks and deducts from the account and any finite key in one transaction.
// Spend totals are not changed until settlement.
func ReserveCharge(ctx context.Context, userID, tokenID int, amount money.Amount) (*ChargeReservation, error) {
	if amount < 0 {
		return nil, errNegativeAmount
	}
	if userID <= 0 || tokenID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	state := &chargeReservationState{userID: userID, tokenID: tokenID, amount: amount}
	err := walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		// Acquiring account, key, and then (at settlement) channel locks in this
		// order serializes all holds on the same account, even across different keys.
		var user User
		if err := lockWalletRow(tx).Select("id", "status", "balance").Take(&user, "id = ?", userID).Error; err != nil {
			return err
		}
		if user.Status != UserStatusEnabled {
			return errors.New("用户状态不可用")
		}
		token, err := lockChargeToken(tx, userID, tokenID)
		if err != nil {
			return err
		}
		if token == nil {
			return gorm.ErrRecordNotFound
		}
		if err := token.chargeStatus(helper.GetTimestamp()); err != nil {
			return err
		}
		state.limited = !token.UnlimitedQuota
		if user.Balance < amount {
			return ErrInsufficientBalance
		}
		if state.limited && token.RemainingAmount < amount {
			return ErrInsufficientTokenAmount
		}
		if amount == 0 {
			return nil
		}
		// Both balances to be debited were checked against the nonnegative hold.
		if err := requireWalletWrite(tx.Model(&user).Update("balance", user.Balance-amount)); err != nil {
			return err
		}
		if !state.limited {
			return nil
		}
		return requireWalletWrite(tx.Model(token).Update("remaining_amount", token.RemainingAmount-amount))
	})
	if err != nil {
		return nil, err
	}
	return &ChargeReservation{state: state}, nil
}

// Settle records a successful request and applies the actual amount, allowing
// debt if actual exceeded the hold. Only a committed transaction closes the handle.
func (r *ChargeReservation) Settle(ctx context.Context, actual money.Amount, channelID int) error {
	if actual < 0 {
		return errNegativeAmount
	}
	return r.complete(ctx, actual, channelID, true)
}

// Refund returns the held amount without recording spend or a successful request.
func (r *ChargeReservation) Refund(ctx context.Context) error {
	return r.complete(ctx, 0, 0, false)
}

func (r *ChargeReservation) complete(ctx context.Context, actual money.Amount, channelID int, settle bool) error {
	if r == nil || r.state == nil {
		return errInvalidReservation
	}
	s := r.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.completed {
		return errChargeCompleted
	}
	if !settle && s.amount == 0 {
		s.completed = true
		return nil
	}
	// The hold and actual charge were both checked to be nonnegative.
	adjustment := s.amount - actual
	var notifyEmail string
	var balanceBefore, balanceAfter money.Amount
	err := walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		var user User
		if err := lockWalletRow(tx).Select("id", "balance", "spent_amount", "request_count", "email").Take(&user, "id = ?", s.userID).Error; err != nil {
			return err
		}
		var err error
		balanceAfter, err = money.Add(user.Balance, adjustment)
		if err != nil {
			return err
		}
		updates := make(map[string]any, 3)
		if adjustment != 0 {
			updates["balance"] = balanceAfter
		}
		if settle {
			spent, err := money.Add(user.SpentAmount, actual)
			if err != nil {
				return err
			}
			if user.RequestCount >= math.MaxInt32 { // request_count is an INT across dialects.
				return errors.New("请求次数超出范围")
			}
			updates["spent_amount"] = spent
			updates["request_count"] = user.RequestCount + 1
		}
		if settle && actual > 0 {
			notifyEmail, balanceBefore = user.Email, user.Balance
		}
		if len(updates) > 0 {
			if err := requireWalletWrite(tx.Model(&user).Updates(updates)); err != nil {
				return err
			}
		}
		if err := s.completeToken(tx, adjustment, actual, settle); err != nil {
			return err
		}
		if settle && channelID > 0 && actual > 0 {
			return addChannelSpend(tx, channelID, actual)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.completed = true
	if notifyEmail != "" && lowBalanceAfterCharge(balanceBefore, balanceAfter, s.amount) {
		config.OptionMapRWMutex.RLock()
		smtpEnabled, serverAddress := config.SMTPServer != "", config.ServerAddress
		config.OptionMapRWMutex.RUnlock()
		if smtpEnabled {
			go sendLowBalanceEmail(notifyEmail, serverAddress, balanceAfter)
		}
	}
	return nil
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

func (s *chargeReservationState) completeToken(tx *gorm.DB, adjustment, actual money.Amount, settle bool) error {
	if !settle && (!s.limited || adjustment == 0) {
		return nil
	}
	token, err := lockChargeToken(tx, s.userID, s.tokenID)
	if err != nil || token == nil {
		// A key deleted while the request was in flight must not strand the user's hold.
		return err
	}
	updates := make(map[string]any, 3)
	if s.limited && adjustment != 0 {
		remaining, err := money.Add(token.RemainingAmount, adjustment)
		if err != nil {
			return err
		}
		updates["remaining_amount"] = remaining
	}
	if settle {
		if actual > 0 {
			spent, err := money.Add(token.SpentAmount, actual)
			if err != nil {
				return err
			}
			updates["spent_amount"] = spent
		}
		if now := helper.GetTimestamp(); now > token.AccessedTime {
			updates["accessed_time"] = now
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return requireWalletWrite(tx.Model(token).Updates(updates))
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
