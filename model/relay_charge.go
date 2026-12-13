package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"gorm.io/gorm"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/relay/relaymode"
)

const (
	RelayChargeLease             = 2 * time.Minute
	relayChargeHeld              = "held"
	relayChargeRefundPending     = "refund_pending"
	relayChargeSettlementPending = "settlement_pending"
	relayChargeRefunded          = "refunded"
	relayChargeSettled           = "settled"
	relayChargeSettledUnknown    = "settled_unknown"
)

var errRelayChargeLeaseLost = errors.New("预扣租约已失效")

// RelayCharge keeps the financial decision in the wallet DB, independent of
// optional consume logs. ActualAmount is authoritative only for a saved settlement.
type RelayCharge struct {
	ID            string       `gorm:"primaryKey;size:36"`
	Owner         string       `gorm:"size:36;not null"`
	UserID        int          `gorm:"not null;index:idx_relay_charge_user_status,priority:1"`
	TokenID       int          `gorm:"not null;index:idx_relay_charge_token_status,priority:1"`
	ChannelID     int          `gorm:"not null;default:0"`
	HeldAmount    money.Amount `gorm:"type:bigint;not null"`
	ActualAmount  money.Amount `gorm:"type:bigint;not null;default:0"`
	Limited       bool         `gorm:"not null"`
	Status        string       `gorm:"size:24;not null;index:idx_relay_charge_user_status,priority:2;index:idx_relay_charge_token_status,priority:2;index:idx_relay_charge_due,priority:1"`
	LeaseUntil    int64        `gorm:"not null"`
	Dispatched    bool         `gorm:"not null;default:false"`
	NextAttemptAt int64        `gorm:"not null;default:0;index:idx_relay_charge_due,priority:2"`
	FailureCount  int          `gorm:"not null;default:0"`
	CompletedAt   int64        `gorm:"not null;default:0"`
	ModelName     string       `gorm:"type:text"`
	TokenName     string       `gorm:"size:64"`
	RequestID     string       `gorm:"size:128"`
	Meter         string       `gorm:"type:text"`
}

// ChargeReservation owns one attempt; copies share the zero-hold close guard.
type ChargeReservation struct {
	state *chargeReservationState
}

type chargeReservationState struct {
	record RelayCharge
	mu     sync.Mutex
	// A canceled refund of an uncommitted zero hold needs no funds write. It
	// must never report success after an attempt to save a settlement intent.
	settlementStarted bool
	zeroRefunded      bool
}

func relayChargeNow(db *gorm.DB) (int64, error) {
	query := "SELECT UNIX_TIMESTAMP()"
	switch db.Dialector.Name() {
	case "sqlite":
		query = "SELECT CAST(strftime('%s', 'now') AS INTEGER)"
	case "postgres":
		query = "SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::bigint"
	}
	var now int64
	err := db.Raw(query).Row().Scan(&now)
	return now, err
}

func (r *ChargeReservation) withRecord(ctx context.Context, work func(*gorm.DB, RelayCharge) error) error {
	if r == nil || r.state == nil {
		return errInvalidReservation
	}
	ref := r.state.record
	return walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		var charge RelayCharge
		if err := lockWalletRow(tx).Take(&charge, "id = ? AND owner = ?", ref.ID, ref.Owner).Error; err != nil {
			return err
		}
		return work(tx, charge)
	})
}

func heldLeaseTime(tx *gorm.DB, charge RelayCharge) (int64, error) {
	if charge.Status != relayChargeHeld {
		return 0, errChargeCompleted
	}
	// Read the clock after obtaining the record lock, not at transaction start.
	now, err := relayChargeNow(tx)
	if err != nil {
		return 0, err
	}
	if charge.LeaseUntil <= now {
		return 0, errRelayChargeLeaseLost
	}
	return now, nil
}

// MarkDispatched must commit before upstream I/O. If the process later loses
// the outcome, an expired dispatched attempt is charged only its original hold.
func (r *ChargeReservation) MarkDispatched(ctx context.Context, channelID int, modelName, tokenName string) error {
	return r.withRecord(ctx, func(tx *gorm.DB, charge RelayCharge) error {
		now, err := heldLeaseTime(tx, charge)
		if err != nil {
			return err
		}
		if charge.Dispatched {
			if charge.ChannelID != channelID {
				return errInvalidReservation
			}
			return nil
		}
		if charge.TokenID == 0 {
			tokenName = ""
		}
		return requireWalletWrite(tx.Model(&charge).Updates(map[string]any{
			"dispatched": true, "channel_id": channelID, "model_name": modelName,
			"token_name": tokenName, "lease_until": now + int64(RelayChargeLease/time.Second),
		}))
	})
}

func (r *ChargeReservation) Renew(ctx context.Context) error {
	return r.withRecord(ctx, func(tx *gorm.DB, charge RelayCharge) error {
		now, err := heldLeaseTime(tx, charge)
		if err != nil {
			return err
		}
		next := now + int64(RelayChargeLease/time.Second)
		if next <= charge.LeaseUntil {
			return nil
		}
		return requireWalletWrite(tx.Model(&charge).UpdateColumn("lease_until", next))
	})
}

// PrepareSettlement persists the exact amount before handing off to a worker.
// Neither a failed commit nor a price change can turn this intent into a refund.
func (r *ChargeReservation) PrepareSettlement(ctx context.Context, log *Log) error {
	if r == nil || r.state == nil || log == nil {
		return errInvalidReservation
	}
	if log.Amount < 0 {
		return errNegativeAmount
	}
	s := r.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.zeroRefunded {
		return errChargeCompleted
	}
	s.settlementStarted = true
	// Store meter fields, not a request snapshot or a response body.
	snapshot := Log{
		Amount: log.Amount, ChannelId: log.ChannelId, ModelName: log.ModelName, TokenName: log.TokenName,
		PromptTokens: log.PromptTokens, CompletionTokens: log.CompletionTokens,
		CreatedAt: log.CreatedAt, IsStream: log.IsStream, Outcome: log.Outcome,
		ElapsedTime: log.ElapsedTime, SystemPromptReset: log.SystemPromptReset, Billing: log.Billing,
	}
	if s.record.TokenID == 0 {
		snapshot.TokenName = ""
	}
	if capture := RelayLogFromContext(ctx); capture != nil {
		snapshot.RequestedModel, snapshot.Protocol, snapshot.Endpoint = capture.RequestedModel, capture.Protocol, capture.Endpoint
		snapshot.Group, snapshot.CreatedAt = capture.Group, capture.CreatedAt
	}
	meter, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return r.withRecord(ctx, func(tx *gorm.DB, charge RelayCharge) error {
		if charge.Status == relayChargeSettlementPending || charge.Status == relayChargeSettled {
			if charge.ActualAmount == log.Amount && charge.ChannelID == log.ChannelId {
				return nil
			}
			return errChargeCompleted
		}
		if _, err := heldLeaseTime(tx, charge); err != nil {
			return err
		}
		if charge.Dispatched && charge.ChannelID != log.ChannelId {
			return errInvalidReservation
		}
		return requireWalletWrite(tx.Model(&charge).Updates(map[string]any{
			"status": relayChargeSettlementPending, "actual_amount": log.Amount,
			"channel_id": log.ChannelId, "meter": string(meter),
		}))
	})
}

// Settle records and applies the same durable intent when a caller does not
// need asynchronous completion.
func (r *ChargeReservation) Settle(ctx context.Context, actual money.Amount, channelID int) error {
	if err := r.PrepareSettlement(ctx, &Log{Amount: actual, ChannelId: channelID}); err != nil {
		return err
	}
	_, err := r.CommitSettlement(ctx)
	return err
}

func (r *ChargeReservation) CommitSettlement(ctx context.Context) (bool, error) {
	if r == nil || r.state == nil {
		return false, errInvalidReservation
	}
	_, applied, err := finishRelayCharge(ctx, r.state.record, relayChargeSettled)
	return applied, err
}

func (r *ChargeReservation) Refund(ctx context.Context) error {
	if r == nil || r.state == nil {
		return errInvalidReservation
	}
	s := r.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.zeroRefunded || (s.record.HeldAmount == 0 && !s.settlementStarted && ctx.Err() != nil) {
		s.zeroRefunded = true
		return nil
	}
	if err := r.withRecord(ctx, func(tx *gorm.DB, charge RelayCharge) error {
		if charge.Status == relayChargeRefundPending || charge.Status == relayChargeRefunded {
			return nil
		}
		if _, err := heldLeaseTime(tx, charge); err != nil {
			return err
		}
		return requireWalletWrite(tx.Model(&charge).UpdateColumn("status", relayChargeRefundPending))
	}); err != nil {
		return err
	}
	_, _, err := finishRelayCharge(ctx, s.record, relayChargeRefunded)
	return err
}

func checkRelayRefundHeadroom(tx *gorm.DB, userID, tokenID int, available money.Amount) error {
	query := lockWalletRow(tx).Model(&RelayCharge{}).Where("user_id = ? AND held_amount > 0 AND status IN ?", userID,
		[]string{relayChargeHeld, relayChargeSettlementPending, relayChargeRefundPending})
	// Account credits must leave room for all its holds; key edits only need
	// headroom for this key's finite holds.
	if tokenID != 0 {
		query = query.Where("token_id = ? AND limited = ?", tokenID, true)
	}
	var holds []money.Amount
	if err := query.Pluck("held_amount", &holds).Error; err != nil {
		return err
	}
	// The nonnegative distance to MaxInt64 fits uint64, even for a wallet in
	// debt. Check each hold rather than summing into a possibly overflowing SQL int.
	capacity := uint64(math.MaxInt64) - uint64(available)
	for _, held := range holds {
		if uint64(held) > capacity {
			return errors.New("金额超出范围，请为未结算预扣预留退回空间")
		}
		capacity -= uint64(held)
	}
	return nil
}

// An empty expected state denotes recovery, not an action from the old owner.
func finishRelayCharge(ctx context.Context, ref RelayCharge, expected string) (charge RelayCharge, applied bool, err error) {
	var payer User
	var before, balance, actual money.Amount
	err = walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		// Keep the order shared with balance edits: payer, optional key, attempt, then channel.
		if err := lockWalletRow(tx).Select("id", "balance", "spent_amount", "request_count", "email").Take(&payer, "id = ?", ref.UserID).Error; err != nil {
			return err
		}
		var token *Token
		if ref.TokenID != 0 {
			var err error
			token, err = lockChargeToken(tx, ref.UserID, ref.TokenID)
			if err != nil {
				return err
			}
		}
		if err := lockWalletRow(tx).Take(&charge, "id = ? AND user_id = ? AND token_id = ?", ref.ID, ref.UserID, ref.TokenID).Error; err != nil {
			return err
		}
		if expected != "" && charge.Owner != ref.Owner {
			return errInvalidReservation
		}
		now, err := relayChargeNow(tx)
		if err != nil {
			return err
		}
		if expected == "" && charge.NextAttemptAt > now {
			return nil
		}
		var terminal string
		switch charge.Status {
		case relayChargeSettlementPending:
			terminal, actual = relayChargeSettled, charge.ActualAmount
		case relayChargeRefundPending:
			terminal = relayChargeRefunded
		case relayChargeHeld:
			if expected != "" {
				return errInvalidReservation
			}
			if charge.LeaseUntil > now {
				return nil
			}
			terminal = relayChargeRefunded
			if charge.Dispatched {
				terminal, actual = relayChargeSettledUnknown, charge.HeldAmount
			}
		default:
			if expected != "" && charge.Status != expected {
				return errChargeCompleted
			}
			return nil
		}
		if expected != "" && terminal != expected {
			return errChargeCompleted
		}
		before = payer.Balance
		balance, err = applyRelayCharge(tx, &payer, token, charge, actual, terminal == relayChargeSettled, now)
		if err != nil {
			return err
		}
		if err := requireWalletWrite(tx.Model(&charge).Updates(map[string]any{"status": terminal, "completed_at": now})); err != nil {
			return err
		}
		charge.Status, charge.CompletedAt, applied = terminal, now, true
		return nil
	})
	if err != nil {
		if applied && ctx.Err() == nil {
			// The transaction body finished, but Commit did not acknowledge it.
			// A confirmed terminal record is safe to return, without writing a log twice.
			var saved RelayCharge
			if DB.WithContext(ctx).Take(&saved, "id = ?", ref.ID).Error == nil && saved.Status == charge.Status {
				return saved, false, nil
			}
		}
		return charge, false, err
	}
	if applied && actual > 0 {
		notifyRelayLowBalance(payer.Email, before, balance, charge.HeldAmount)
	}
	return charge, applied, nil
}

// RecoverRelayCharges checks a bounded batch. The wallet transaction rechecks
// lease/state after locking, so concurrent scanners can never double-apply it.
func RecoverRelayCharges(ctx context.Context) error {
	scan, cancel := context.WithTimeout(ctx, 5*time.Second)
	var due []RelayCharge
	now, err := relayChargeNow(DB.WithContext(scan))
	if err == nil {
		err = DB.WithContext(scan).Where("next_attempt_at <= ? AND ((status = ? AND lease_until <= ?) OR status IN ?)",
			now, relayChargeHeld, now, []string{relayChargeSettlementPending, relayChargeRefundPending}).
			Order("next_attempt_at, lease_until, id").Limit(32).Find(&due).Error
	}
	cancel()
	if err != nil {
		return err
	}
	var failed []error
	for _, attempt := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		apply, cancel := context.WithTimeout(ctx, 5*time.Second)
		charge, applied, err := finishRelayCharge(apply, attempt, "")
		cancel()
		if err != nil {
			failed = append(failed, fmt.Errorf("relay charge %s: %w", attempt.ID, err))
			failures := attempt.FailureCount
			if failures > 6 {
				failures = 6
			}
			wait := int64(5) << failures
			retry, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := DB.WithContext(retry).Model(&RelayCharge{}).
				Where("id = ? AND status = ? AND next_attempt_at <= ?", attempt.ID, attempt.Status, now).
				Updates(map[string]any{"next_attempt_at": now + wait, "failure_count": gorm.Expr("failure_count + 1")}).Error
			cancel()
			if err != nil {
				failed = append(failed, fmt.Errorf("delay relay charge %s: %w", attempt.ID, err))
			}
			continue
		}
		if applied {
			logCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			recordRecoveredRelayCharge(logCtx, charge)
			cancel()
		}
	}
	return errors.Join(failed...)
}

func recordRecoveredRelayCharge(ctx context.Context, charge RelayCharge) {
	logger.SysLogf("recovered relay charge %s: %s", charge.ID, charge.Status)
	if charge.Status == relayChargeRefunded {
		return
	}
	config.OptionMapRWMutex.RLock()
	logEnabled := config.LogConsumeEnabled
	config.OptionMapRWMutex.RUnlock()
	if !logEnabled {
		return
	}
	log := Log{ModelName: charge.ModelName, TokenName: charge.TokenName, Amount: charge.ActualAmount}
	if charge.Status == relayChargeSettledUnknown {
		log.Amount = charge.HeldAmount
		log.Outcome = "incomplete"
		log.Content = "结果未知，按预扣结算"
		log.Billing = &LogBilling{Status: relayChargeSettledUnknown, Note: log.Content}
	} else {
		if err := json.Unmarshal([]byte(charge.Meter), &log); err != nil {
			logger.SysErrorf("read recovered relay charge meter %s: %v", charge.ID, err)
		}
		log.Amount = charge.ActualAmount
		log.Content = "恢复已保存的结算"
	}
	// The payer type is durable even when no metering was saved.
	if charge.TokenID == 0 {
		log.Source, log.TokenName = WebChatLogSource, ""
		if log.Protocol == "" {
			log.Protocol = "openai_chat"
		}
		if log.Endpoint == "" {
			log.Endpoint = relaymode.WebChatCompletionsPath
		}
	}
	if log.Billing == nil {
		log.Billing = &LogBilling{}
	}
	if log.Billing.Status == "" {
		log.Billing.Status = "settled"
	}
	log.Billing.ReservedAmount, log.Billing.SettledAmount = charge.HeldAmount, log.Amount
	if delta := log.Amount - charge.HeldAmount; delta > 0 {
		log.Billing.AdditionalAmount = delta
	} else if delta < 0 {
		log.Billing.RefundedAmount = -delta
	}
	log.Type, log.UserId, log.ChannelId = LogTypeConsume, charge.UserID, charge.ChannelID
	log.Reference, log.RequestId = charge.ID, charge.RequestID
	if log.CreatedAt == 0 {
		log.CreatedAt = charge.CompletedAt
	}
	if err := DB.WithContext(ctx).Model(&User{}).Where("id = ?", charge.UserID).Select("username").Scan(&log.Username).Error; err != nil {
		logger.SysErrorf("read recovered relay charge user %s: %v", charge.ID, err)
		return
	}
	if err := LOG_DB.WithContext(ctx).Create(&log).Error; err != nil {
		logger.SysErrorf("record recovered relay charge %s: %v", charge.ID, err)
	}
}
