package billing

import (
	"context"
	"errors"
	"time"

	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/model"
)

const (
	leaseRenewInterval = model.RelayChargeLease / 3
	billingDBTimeout   = 2 * time.Second
	outcomeRetryDelay  = 50 * time.Millisecond
	outcomeAttempts    = 3
)

var ErrLeaseLost = errors.New("could not confirm relay billing lease")

// Reservation owns the hold for one relay attempt, even when the amount is zero.
// Only the request handler changes its handle; renewal uses its own reference.
type Reservation struct {
	handle *model.ChargeReservation
	amount money.Amount

	upstream       context.Context
	cancelUpstream context.CancelFunc
	stopRenewal    context.CancelFunc
	renewalDone    <-chan struct{}
	leaseLost      <-chan struct{}
}

func Reserve(ctx context.Context, userID, tokenID int, amount money.Amount) (*Reservation, error) {
	handle, err := model.ReserveCharge(ctx, userID, tokenID, amount)
	if err != nil {
		return nil, err
	}
	return newReservation(ctx, handle, amount), nil
}

// ReserveWallet charges the account directly using its authorized group.
func ReserveWallet(ctx context.Context, userID int, expectedGroup string, amount money.Amount) (*Reservation, error) {
	handle, err := model.ReserveWalletCharge(ctx, userID, expectedGroup, amount)
	if err != nil {
		return nil, err
	}
	return newReservation(ctx, handle, amount), nil
}

func newReservation(ctx context.Context, handle *model.ChargeReservation, amount money.Amount) *Reservation {
	model.NoteRelayReservation(ctx, amount)
	upstream, cancelUpstream := context.WithCancel(ctx)
	// Keep the lease until the handler has saved its outcome, even if the client
	// disconnects first. Only the upstream context follows client cancellation.
	renewal, stopRenewal := context.WithCancel(detachedContext{ctx})
	done, lost := make(chan struct{}), make(chan struct{})
	go renewLease(renewal, handle, cancelUpstream, done, lost)
	return &Reservation{
		handle: handle, amount: amount, upstream: upstream, cancelUpstream: cancelUpstream,
		stopRenewal: stopRenewal, renewalDone: done, leaseLost: lost,
	}
}

func renewLease(ctx context.Context, handle *model.ChargeReservation, cancelUpstream context.CancelFunc, done, lost chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			work, cancel := context.WithTimeout(ctx, billingDBTimeout)
			err := handle.Renew(work)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					close(lost)
					cancelUpstream()
					logger.Error(ctx, "error renewing relay charge lease: "+err.Error())
				}
				return
			}
		}
	}
}

func (r *Reservation) lostLease() bool {
	select {
	case <-r.leaseLost:
		return true
	default:
		return false
	}
}

func (r *Reservation) stop() {
	r.stopRenewal()
	r.cancelUpstream()
	<-r.renewalDone
}

func (r *Reservation) Amount() money.Amount { return r.amount }

// Dispatch confirms the write-ahead marker before returning the context for
// the outbound request and any follow-up reads, including streaming responses.
func (r *Reservation) Dispatch(channelID int, modelName, tokenName string) (context.Context, error) {
	work, cancel := context.WithTimeout(r.upstream, billingDBTimeout)
	defer cancel()
	if err := r.handle.MarkDispatched(work, channelID, modelName, tokenName); err != nil {
		return nil, err
	}
	if err := r.upstream.Err(); err != nil {
		return nil, err
	}
	return r.upstream, nil
}

// ScheduleSettlement saves the immutable amount and metering snapshot before
// queuing the funds transaction. A submitted decision, even if its write could
// not be confirmed, must never fall through to the handler's refund.
func (r *Reservation) ScheduleSettlement(ctx context.Context, log *model.Log) {
	handle := r.handle
	if handle == nil || r.lostLease() {
		return
	}
	r.handle = nil
	err := persistOutcome(ctx, func(work context.Context) error {
		return handle.PrepareSettlement(work, log)
	})
	r.stop()
	if err != nil {
		logger.Error(ctx, "error saving relay settlement: "+err.Error())
		model.ScheduleRelaySettlement(ctx, func(ctx context.Context) {
			recordPendingSettlement(ctx, log.Billing, "实际金额未确认保存，等待账务恢复")
		})
		return
	}
	model.ScheduleRelaySettlement(ctx, func(ctx context.Context) {
		work, cancel := context.WithTimeout(detachedContext{ctx}, billingDBTimeout)
		applied, err := handle.CommitSettlement(work)
		cancel()
		if err != nil {
			logger.Error(ctx, "error committing saved relay settlement: "+err.Error())
			recordPendingSettlement(ctx, log.Billing, "实际金额已保存，等待账务结算")
			return
		}
		if applied {
			model.RecordConsumeLog(ctx, log)
		}
	})
}

func recordPendingSettlement(ctx context.Context, billing *model.LogBilling, note string) {
	pending := *billing
	pending.Status = "pending"
	pending.SettledAmount, pending.AdditionalAmount, pending.RefundedAmount = 0, 0, 0
	if pending.Note != "" {
		pending.Note += "；"
	}
	pending.Note += note
	model.RecordRelaySettlementFailure(ctx, &pending, false)
}

// Refund confirms that the hold was released or that the handler has already
// handed off its outcome. Never allow another send on an unconfirmed refund.
func (r *Reservation) Refund(ctx context.Context) error {
	defer r.stop()
	handle := r.handle
	if handle == nil {
		return nil
	}
	r.handle = nil
	r.cancelUpstream()
	err := ErrLeaseLost
	if !r.lostLease() {
		err = persistOutcome(ctx, handle.Refund)
	}
	if err != nil {
		logger.Error(ctx, "could not confirm relay refund: "+err.Error())
	}
	model.NoteRelayRefund(ctx, r.amount, err == nil)
	return err
}

// Retry the same intent with a deadline independent of the HTTP request.
func persistOutcome(ctx context.Context, persist func(context.Context) error) error {
	work, cancel := context.WithTimeout(detachedContext{ctx}, billingDBTimeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		if err := work.Err(); err != nil {
			return err
		}
		err := persist(work)
		if err == nil {
			// Do not treat a result at the timeout boundary as confirmation.
			return work.Err()
		}
		if work.Err() != nil || attempt == outcomeAttempts {
			return err
		}
		timer := time.NewTimer(outcomeRetryDelay)
		select {
		case <-work.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}

// Keep request and relay diagnostic values without inheriting the request's
// lifetime. The new cancel scope also keeps context.Cause local to the operation.
type detachedContext struct{ context.Context }

func (detachedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (detachedContext) Done() <-chan struct{}       { return nil }
func (detachedContext) Err() error                  { return nil }
