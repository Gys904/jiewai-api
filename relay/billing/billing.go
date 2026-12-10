package billing

import (
	"context"
	"errors"
	"time"

	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/model"
)

// Reservation owns the hold for one relay attempt, even when the amount is zero.
// The handler may refund it or transfer ownership to the settlement worker.
type Reservation struct {
	handle *model.ChargeReservation
	amount money.Amount
}

func Reserve(ctx context.Context, userID, tokenID int, amount money.Amount) (*Reservation, error) {
	handle, err := model.ReserveCharge(ctx, userID, tokenID, amount)
	if err != nil {
		return nil, err
	}
	model.NoteRelayReservation(ctx, amount)
	return &Reservation{handle: handle, amount: amount}, nil
}

func (r *Reservation) Amount() money.Amount { return r.amount }

// ScheduleSettlement moves the hold to the worker before dispatch, so the
// handler's deferred refund cannot race with a settlement or issue it twice.
func (r *Reservation) ScheduleSettlement(ctx context.Context, settle func(context.Context, *Reservation)) {
	if r.handle == nil {
		return
	}
	pending := *r
	r.handle = nil
	model.ScheduleRelaySettlement(ctx, func(ctx context.Context) {
		settle(ctx, &pending)
	})
}

func (r *Reservation) Settle(ctx context.Context, actual money.Amount, channelID int) error {
	if r.handle == nil {
		return errors.New("no relay reservation to settle")
	}
	work, cancel := context.WithCancel(detachedContext{ctx})
	defer cancel()
	if err := r.handle.Settle(work, actual, channelID); err != nil {
		return err
	}
	r.handle = nil
	return nil
}

// Refund reports whether releasing the hold succeeded or no hold was owned.
func (r *Reservation) Refund(ctx context.Context) bool {
	handle := r.handle
	if handle == nil {
		return true
	}
	r.handle = nil
	work, cancel := context.WithCancel(detachedContext{ctx})
	defer cancel()
	err := handle.Refund(work)
	if err != nil {
		logger.Error(ctx, "error refunding relay reservation: "+err.Error())
	}
	model.NoteRelayRefund(ctx, r.amount, err == nil)
	return err == nil
}

// Keep request and relay diagnostic values without inheriting the request's
// lifetime. The new cancel scope also keeps context.Cause local to the operation.
type detachedContext struct{ context.Context }

func (detachedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (detachedContext) Done() <-chan struct{}       { return nil }
func (detachedContext) Err() error                  { return nil }
