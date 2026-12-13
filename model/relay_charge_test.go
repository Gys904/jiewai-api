package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common/config"
	"jiewai-api/common/money"
)

const (
	ledgerRelayModel = "fixture-model"
	ledgerRelayToken = "fixture-token"
)

func (rows ledgerTestRows) dispatch(t *testing.T, ctx context.Context, hold *ChargeReservation) {
	t.Helper()
	if err := hold.MarkDispatched(ctx, rows.channel.Id, ledgerRelayModel, ledgerRelayToken); err != nil {
		t.Fatal(err)
	}
}

func (rows ledgerTestRows) relayCharge(t *testing.T) RelayCharge {
	t.Helper()
	var charge RelayCharge
	if err := DB.Take(&charge, "user_id = ? AND token_id = ?", rows.user.Id, rows.token.Id).Error; err != nil {
		t.Fatal(err)
	}
	return charge
}

func ledgerTestChargeByID(t *testing.T, id string) RelayCharge {
	t.Helper()
	var charge RelayCharge
	if err := DB.Take(&charge, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	return charge
}

func updateLedgerTestCharge(t *testing.T, charge RelayCharge, fields map[string]any) {
	t.Helper()
	if result := DB.Model(&RelayCharge{}).Where("id = ?", charge.ID).Updates(fields); result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("update relay charge %v affected %d rows: %v", charge.ID, result.RowsAffected, result.Error)
	}
}

func recoverLedgerTestCharges(t *testing.T, ctx context.Context) {
	t.Helper()
	if err := RecoverRelayCharges(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverWalletRelayChargeWithoutTokens(t *testing.T) {
	const (
		held        money.Amount = 50
		privateText              = "fixture-private-conversation"
		credential               = "fixture-credential-not-a-real-key"
	)
	for _, tc := range []struct {
		name       string
		dispatched bool
		status     string
		actual     money.Amount
	}{
		{"expired before dispatch", false, relayChargeRefunded, 0},
		{"expired after dispatch with no usage", true, relayChargeSettledUnknown, held},
		{"saved metering", true, relayChargeSettled, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithRelayLog(context.Background(), &RelayLogCapture{Log: Log{
				RequestedModel: "fixture-alias", Content: privateText, TokenName: credential,
				ErrorMessage: privateText, Group: "default",
			}})
			rows := newLedgerTestRows(t, 100, 5, false)
			config.LogConsumeEnabled = true
			restoreTokens := hideLedgerTestTokens(t)
			hold := rows.reserveWallet(t, ctx, held)
			if tc.dispatched {
				if err := hold.MarkDispatched(ctx, rows.channel.Id, ledgerRelayModel, credential); err != nil {
					t.Fatal(err)
				}
			}
			want := ledgerTestAmounts{balance: 100 - tc.actual, remaining: 5, userSpent: tc.actual, channelSpent: tc.actual}
			wantPrompt, wantCompletion := 0, 0
			if tc.status == relayChargeSettled {
				want.requests, wantPrompt, wantCompletion = 1, 7, 11
				if err := hold.PrepareSettlement(ctx, &Log{
					ChannelId: rows.channel.Id, ModelName: ledgerRelayModel, TokenName: credential,
					Amount: tc.actual, PromptTokens: wantPrompt, CompletionTokens: wantCompletion,
					Content: privateText, ErrorMessage: credential, Attempts: []LogAttempt{{ErrorMessage: privateText}},
				}); err != nil {
					t.Fatal(err)
				}
			}
			charge := ledgerTestChargeByID(t, hold.state.record.ID)
			if charge.TokenName != "" || strings.Contains(charge.Meter, privateText) || strings.Contains(charge.Meter, credential) {
				t.Fatal("wallet charge saved private text or credential metadata")
			}
			updateLedgerTestCharge(t, charge, map[string]any{"lease_until": 0})
			rows.reopen(t)
			recoverLedgerTestCharges(t, ctx)
			recoverLedgerTestCharges(t, ctx)
			if saved := ledgerTestChargeByID(t, charge.ID); saved.Status != tc.status || saved.TokenID != 0 || saved.Limited {
				t.Fatalf("recovered wallet charge: %+v, want %s and no token", saved, tc.status)
			}
			restoreTokens()
			rows.assertAmounts(t, want)

			var logs []Log
			if err := LOG_DB.Find(&logs).Error; err != nil {
				t.Fatal(err)
			}
			if tc.status == relayChargeRefunded {
				if len(logs) != 0 {
					t.Fatalf("recovered refund logged %d consumption rows", len(logs))
				}
				return
			}
			if len(logs) != 1 {
				t.Fatalf("recovered settlement logged %d rows, want one", len(logs))
			}
			log := logs[0]
			if log.Source != "web_chat" || log.Protocol != "openai_chat" || log.Endpoint != "/api/chat/completions" || log.TokenName != "" ||
				log.Type != LogTypeConsume || log.ModelName != ledgerRelayModel || log.Reference != charge.ID || log.Amount != tc.actual ||
				log.PromptTokens != wantPrompt || log.CompletionTokens != wantCompletion {
				t.Fatalf("recovered wallet usage does not match the payer and metering: %+v", log)
			}
			if log.Billing == nil || log.Billing.Status != tc.status || log.Billing.ReservedAmount != held || log.Billing.SettledAmount != tc.actual {
				t.Fatalf("unexpected recovered wallet billing: %+v", log.Billing)
			}
			encoded, err := json.Marshal(log)
			if err != nil || strings.Contains(string(encoded), privateText) || strings.Contains(string(encoded), credential) {
				t.Fatalf("recovered wallet log is not metadata-only: %v", err)
			}
		})
	}
}

func TestRecoverRelayChargesWithoutRecordedResult(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		dispatched, unlimited bool
		status                string
	}{
		{"unsent", false, false, "refunded"},
		{"dispatched with finite key", true, false, "settled_unknown"},
		{"dispatched with unlimited key", true, true, "settled_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const held money.Amount = 50
			rows := newLedgerTestRows(t, 100, 80, tc.unlimited)
			hold := rows.reserve(t, held)
			limited := !tc.unlimited
			remainingAtHold := money.Amount(80)
			if limited {
				remainingAtHold -= held
			}
			rows.assertAmounts(t, ledgerTestAmounts{balance: 100 - held, remaining: remainingAtHold})
			if tc.dispatched {
				config.LogConsumeEnabled = true
				rows.dispatch(t, ctx, hold)
			}
			charge := rows.relayCharge(t)
			if charge.Status != "held" || charge.HeldAmount != held || charge.Limited != limited || charge.Dispatched != tc.dispatched {
				t.Fatalf("before recovery: status %v, amount %s, limited %t, dispatched %t", charge.Status, charge.HeldAmount, charge.Limited, charge.Dispatched)
			}
			updateLedgerTestCharge(t, charge, map[string]any{"lease_until": 0})
			if !tc.dispatched {
				if err := hold.MarkDispatched(ctx, rows.channel.Id, ledgerRelayModel, ledgerRelayToken); err == nil {
					t.Fatal("expired unsent hold admitted a dispatch")
				}
			}
			rows.reopen(t)
			recoverLedgerTestCharges(t, ctx)
			recoverLedgerTestCharges(t, ctx)
			if charge := rows.relayCharge(t); charge.Status != tc.status {
				t.Fatalf("recovered status = %v, want %s", charge.Status, tc.status)
			}
			if !tc.dispatched {
				rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
				return
			}
			rows.assertAmounts(t, ledgerTestAmounts{
				balance: 100 - held, remaining: remainingAtHold,
				userSpent: held, tokenSpent: held, channelSpent: held,
			})
			var logs []Log
			if err := LOG_DB.Find(&logs).Error; err != nil || len(logs) != 1 {
				t.Fatalf("unknown settlement wrote %d logs, %v; want one", len(logs), err)
			}
			log := logs[0]
			if log.Type != LogTypeConsume || log.Outcome != "incomplete" || log.Amount != held || log.ChannelId != rows.channel.Id ||
				log.ModelName != ledgerRelayModel || log.TokenName != ledgerRelayToken {
				t.Fatalf("unknown settlement log = %+v", log)
			}
			billing := log.Billing
			if billing == nil || billing.Status != "settled_unknown" || billing.ReservedAmount != held || billing.SettledAmount != held ||
				billing.AdditionalAmount != 0 || billing.RefundedAmount != 0 {
				t.Fatalf("unknown settlement billing = %+v", billing)
			}
			if log.PromptTokens != 0 || log.CompletionTokens != 0 || billing.InputTokens != 0 || billing.OutputTokens != 0 || billing.Quantity != nil {
				t.Fatalf("unknown settlement invented usage: prompt %d, completion %d, billing %+v", log.PromptTokens, log.CompletionTokens, billing)
			}
		})
	}
}

func TestRecoverRelayChargesWithSavedActual(t *testing.T) {
	for _, tc := range []struct {
		name   string
		actual money.Amount
	}{
		{"recorded zero", 0},
		{"recorded overage after failed commit", 75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rows := newLedgerTestRows(t, 100, 80, false)
			config.LogConsumeEnabled = true
			hold := rows.reserve(t, 50)
			rows.dispatch(t, ctx, hold)
			if err := hold.PrepareSettlement(ctx, &Log{
				UserId: rows.user.Id, ChannelId: rows.channel.Id, ModelName: ledgerRelayModel, TokenName: ledgerRelayToken,
				Amount: tc.actual, PromptTokens: 7, CompletionTokens: 11,
			}); err != nil {
				t.Fatal(err)
			}
			if tc.actual > 0 {
				ledgerTestExec(t, `CREATE TRIGGER reject_channel BEFORE UPDATE OF spent_amount ON channels BEGIN SELECT RAISE(ABORT, 'fixture channel error'); END`)
				if applied, err := hold.CommitSettlement(ctx); applied || err == nil {
					t.Fatalf("commit with failed channel write = %t, %v; want a rollback", applied, err)
				}
				ledgerTestExec(t, "DROP TRIGGER reject_channel")
			}
			rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30})
			charge := rows.relayCharge(t)
			if charge.Status != "settlement_pending" || charge.ActualAmount != tc.actual {
				t.Fatalf("saved settlement = %v at %s, want settlement_pending at %s", charge.Status, charge.ActualAmount, tc.actual)
			}
			updateLedgerTestCharge(t, charge, map[string]any{"lease_until": 0, "next_attempt_at": 0})
			rows.reopen(t)
			recoverLedgerTestCharges(t, ctx)
			recoverLedgerTestCharges(t, ctx)
			if charge := rows.relayCharge(t); charge.Status != "settled" {
				t.Fatalf("recovered status = %v, want settled", charge.Status)
			}
			rows.assertAmounts(t, ledgerTestAmounts{
				balance: 100 - tc.actual, remaining: 80 - tc.actual,
				userSpent: tc.actual, tokenSpent: tc.actual, channelSpent: tc.actual, requests: 1,
			})
			var logs []Log
			if err := LOG_DB.Find(&logs).Error; err != nil || len(logs) != 1 {
				t.Fatalf("known settlement wrote %d logs, %v; want one", len(logs), err)
			}
			if log := logs[0]; log.Type != LogTypeConsume || log.Amount != tc.actual || log.PromptTokens != 7 || log.CompletionTokens != 11 {
				t.Fatalf("recovered log does not match saved amount %s and usage: %+v", tc.actual, log)
			}
		})
	}
}

func TestRecoverRelayChargesWithUnavailableSeparateLogDatabase(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	config.LogConsumeEnabled = true
	hold := rows.reserve(t, 50)
	rows.dispatch(t, ctx, hold)
	if err := hold.PrepareSettlement(ctx, &Log{ChannelId: rows.channel.Id, Amount: 30}); err != nil {
		t.Fatal(err)
	}

	logs, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "unavailable-logs.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := logs.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	oldLogs := LOG_DB
	LOG_DB = logs
	t.Cleanup(func() { LOG_DB = oldLogs })

	recoverLedgerTestCharges(t, ctx)
	recoverLedgerTestCharges(t, ctx)
	if saved := rows.relayCharge(t); saved.Status != relayChargeSettled {
		t.Fatalf("the log failure interfered with the wallet: %s", saved.Status)
	}
	rows.assertAmounts(t, ledgerTestAmounts{
		balance: 70, remaining: 50, userSpent: 30, tokenSpent: 30, channelSpent: 30, requests: 1,
	})
}

func TestRelayChargeLeaseFencesLateResults(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	hold := rows.reserve(t, 50)
	rows.dispatch(t, ctx, hold)
	charge := rows.relayCharge(t)
	shortLease := charge.LeaseUntil - 1
	updateLedgerTestCharge(t, charge, map[string]any{"lease_until": shortLease})
	if err := hold.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	charge = rows.relayCharge(t)
	if charge.LeaseUntil <= shortLease {
		t.Fatalf("renewed lease = %d, want it to extend beyond %d", charge.LeaseUntil, shortLease)
	}
	recoverLedgerTestCharges(t, ctx)
	if charge := rows.relayCharge(t); charge.Status != "held" {
		t.Fatalf("recovery processed a renewed hold: %v", charge.Status)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30})

	updateLedgerTestCharge(t, charge, map[string]any{"lease_until": 0})
	// Try a late result before renewal or recovery can alert the owner that the lease expired.
	if err := hold.PrepareSettlement(ctx, &Log{UserId: rows.user.Id, ChannelId: rows.channel.Id, Amount: 5}); err == nil {
		t.Fatal("expired hold could overwrite recovery with a late actual amount")
	}
	if err := hold.Refund(ctx); err == nil {
		t.Fatal("expired dispatched hold could overwrite recovery with a late refund")
	}
	if err := hold.Renew(ctx); err == nil {
		t.Fatal("expired hold could renew")
	}
	recoverLedgerTestCharges(t, ctx)
	if charge := rows.relayCharge(t); charge.Status != "settled_unknown" {
		t.Fatalf("stale owner influenced recovered status: %v", charge.Status)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30, userSpent: 50, tokenSpent: 50, channelSpent: 50})
}

func TestRecoverRelayChargesRetriesSavedRefund(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	hold := rows.reserve(t, 50)
	rows.dispatch(t, ctx, hold)
	other := rows
	other.token = Token{UserId: rows.user.Id, Key: "ledger-other-key", RemainingAmount: 80}
	if err := DB.Create(&other.token).Error; err != nil {
		t.Fatal(err)
	}
	other.reserve(t, 20)
	ledgerTestExec(t, fmt.Sprintf(`CREATE TRIGGER reject_refund BEFORE UPDATE OF remaining_amount ON tokens
		WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'fixture refund error'); END`, rows.token.Id))
	if err := hold.Refund(ctx); err == nil {
		t.Fatal("refund unexpectedly succeeded with a failed key write")
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 30, remaining: 30})
	charge := rows.relayCharge(t)
	if charge.Status != "refund_pending" {
		t.Fatalf("failed refund status = %v, want a durable refund decision", charge.Status)
	}
	updateLedgerTestCharge(t, charge, map[string]any{"lease_until": 0, "next_attempt_at": 0})
	// Both rows are due, but the broken refund comes first when ordered by due time.
	updateLedgerTestCharge(t, other.relayCharge(t), map[string]any{"lease_until": 1, "next_attempt_at": 1})
	rows.reopen(t)

	// One row's write failure must schedule a retry without stranding the other row.
	_ = RecoverRelayCharges(ctx)
	charge = rows.relayCharge(t)
	if charge.Status != "refund_pending" || charge.NextAttemptAt <= 0 {
		t.Fatalf("failed refund after recovery: status %v, next attempt %d", charge.Status, charge.NextAttemptAt)
	}
	if saved := other.relayCharge(t); saved.Status != "refunded" {
		t.Fatalf("one failed refund blocked recovery of another hold: %v", saved.Status)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30})
	other.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 80})

	ledgerTestExec(t, "DROP TRIGGER reject_refund")
	updateLedgerTestCharge(t, charge, map[string]any{"next_attempt_at": int64(math.MaxInt64)})
	recoverLedgerTestCharges(t, ctx)
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30})
	updateLedgerTestCharge(t, charge, map[string]any{"next_attempt_at": 0})
	recoverLedgerTestCharges(t, ctx)
	recoverLedgerTestCharges(t, ctx)
	if charge := rows.relayCharge(t); charge.Status != "refunded" {
		t.Fatalf("recovered saved refund status = %v, want refunded", charge.Status)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
}

func TestRecoverRelayChargesConcurrentPasses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows := newLedgerTestRows(t, 100, 80, false)
	hold := rows.reserve(t, 50)
	rows.dispatch(t, ctx, hold)
	if err := hold.PrepareSettlement(ctx, &Log{UserId: rows.user.Id, ChannelId: rows.channel.Id, Amount: 30}); err != nil {
		t.Fatal(err)
	}
	updateLedgerTestCharge(t, rows.relayCharge(t), map[string]any{"lease_until": 0, "next_attempt_at": 0})

	const workers = 8
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			results <- RecoverRelayCharges(ctx)
		}()
	}
	close(start)
	for i := 0; i < workers; i++ {
		if err := <-results; err != nil {
			t.Errorf("concurrent recovery: %v", err)
		}
	}
	if charge := rows.relayCharge(t); charge.Status != "settled" {
		t.Fatalf("concurrent recovery status = %v, want settled", charge.Status)
	}
	if applied, err := hold.CommitSettlement(ctx); applied || err != nil {
		t.Fatalf("commit replay after recovery = %t, %v; want already applied", applied, err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 70, remaining: 50, userSpent: 30, tokenSpent: 30, channelSpent: 30, requests: 1})
}

func TestWalletEditsAndCreditsLeaveRoomForRefunds(t *testing.T) {
	ctx := context.Background()
	const limit money.Amount = math.MaxInt64
	rows := newLedgerTestRows(t, limit-10, limit-10, false)
	first := rows.reserve(t, 30)
	second := rows.reserve(t, 20)
	const available = limit - 60
	tooHigh := limit - 49 // Available by itself, but a refund of both holds would overflow.
	patch := User{Id: rows.user.Id, DisplayName: "must not persist"}
	if _, _, err := patch.UpdateAsAdmin(false, &tooHigh); err == nil {
		t.Fatal("admin balance change filled refund headroom")
	}
	user, err := GetUserById(rows.user.Id, true)
	if err != nil || user.DisplayName != "" {
		t.Fatalf("rejected admin edit also touched the profile: %+v, %v", user, err)
	}

	unlimited := true
	if err := rows.token.Update(nil, &unlimited); err != nil {
		t.Fatal(err)
	}
	if err := rows.token.Update(&tooHigh, nil); err == nil {
		t.Fatal("remaining amount change filled refund headroom after the finite key became unlimited")
	}
	if err := CreditUserWithLog(ctx, 11, &Log{UserId: rows.user.Id, Type: LogTypeTopup}); err == nil {
		t.Fatal("credit filled refund headroom")
	}
	code := Redemption{Key: "refund-headroom-fixture", Amount: 11}
	if err := code.Insert(); err != nil {
		t.Fatal(err)
	}
	if got, err := Redeem(ctx, code.Key, rows.user.Id); got != 0 || err == nil {
		t.Fatalf("redemption filled refund headroom: amount %s, error %v", got, err)
	}
	stored, err := GetRedemptionById(code.Id)
	if err != nil || stored.Status != RedemptionCodeStatusEnabled || stored.RedeemedTime != 0 {
		t.Fatalf("rejected credit changed the redemption code: %+v, %v", stored, err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: available, remaining: available})

	canSet := limit - 51
	patch.DisplayName = "accepted"
	if before, after, err := patch.UpdateAsAdmin(false, &canSet); err != nil || before != available || after != canSet {
		t.Fatalf("balance edit within headroom = %s to %s, %v", before, after, err)
	}
	if err := CreditUserWithLog(ctx, 1, &Log{UserId: rows.user.Id, Type: LogTypeTopup}); err != nil {
		t.Fatal(err)
	}
	maxAvailable := limit - 50
	if err := rows.token.Update(&maxAvailable, nil); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: maxAvailable, remaining: maxAvailable})
	if err := first.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	if err := second.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: limit, remaining: limit})
}

func TestWalletAndKeyHoldsUseSeparateRefundHeadroom(t *testing.T) {
	ctx := context.Background()
	const limit money.Amount = math.MaxInt64
	rows := newLedgerTestRows(t, limit, limit, false)
	wallet := rows.reserveWallet(t, ctx, 30)
	key := rows.reserve(t, 20)
	rows.assertAmounts(t, ledgerTestAmounts{balance: limit - 50, remaining: limit - 20})

	// The user refund space covers both holds, not just the finite key's hold.
	if err := CreditUserWithLog(ctx, 1, &Log{UserId: rows.user.Id, Type: LogTypeTopup}); err == nil {
		t.Fatal("credit left insufficient headroom for the combined wallet and key holds")
	}
	if tooHigh := limit - 19; rows.token.Update(&tooHigh, nil) == nil {
		t.Fatal("key edit left insufficient headroom for its finite hold")
	}
	keyCapacity := limit - 20
	if err := rows.token.Update(&keyCapacity, nil); err != nil {
		t.Fatalf("wallet-only hold reduced key headroom: %v", err)
	}
	if err := wallet.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: limit - 20, remaining: limit - 20})
	if err := key.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: limit, remaining: limit})
}

func TestUnlimitedHoldDoesNotReserveTokenRefundHeadroom(t *testing.T) {
	const limit money.Amount = math.MaxInt64
	rows := newLedgerTestRows(t, 100, 80, true)
	hold := rows.reserve(t, 50)
	finite := false
	maxRemaining := limit
	if err := rows.token.Update(&maxRemaining, &finite); err != nil {
		t.Fatalf("a previously unlimited hold should not reduce editable key headroom: %v", err)
	}
	if err := hold.Refund(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: limit})
}
