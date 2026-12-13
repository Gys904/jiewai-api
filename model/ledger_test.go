package model

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/money"
)

type ledgerTestRows struct {
	user    User
	token   Token
	channel Channel
	dsn     string
}

type ledgerTestAmounts struct {
	balance, remaining, userSpent, tokenSpent, channelSpent money.Amount
	requests                                                int
}

func openLedgerTestDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil && strings.Contains(err.Error(), "go-sqlite3 requires cgo") {
		t.Skip("SQLite tests require CGO")
	}
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Exercise database locking across connections, not an in-process single-connection queue.
	conn.SetMaxOpenConns(8)
	return db
}

func newLedgerTestRows(t *testing.T, balance, remaining money.Amount, unlimited bool) ledgerTestRows {
	t.Helper()
	// Allow a competing writer to wait on both the production SQLite driver and
	// the pure-Go driver used by the isolated runner.
	dsn := filepath.ToSlash(filepath.Join(t.TempDir(), "ledger.sqlite")) + "?_busy_timeout=10000&_pragma=busy_timeout(10000)"
	db := openLedgerTestDB(t, dsn)
	previousDB, previousLogDB, previousConsume := DB, LOG_DB, config.LogConsumeEnabled
	DB, LOG_DB, config.LogConsumeEnabled = db, db, false
	t.Cleanup(func() {
		current := DB
		DB, LOG_DB, config.LogConsumeEnabled = previousDB, previousLogDB, previousConsume
		if current != nil {
			if err := closeDB(current); err != nil {
				t.Error(err)
			}
		}
	})
	ledgerTestExec(t, "PRAGMA journal_mode=WAL")
	if err := db.AutoMigrate(&User{}, &Token{}, &Channel{}, &Redemption{}, &Log{}, &RelayCharge{}); err != nil {
		t.Fatal(err)
	}
	rows := ledgerTestRows{user: User{Username: "ledger-fixture", Password: "fixture", Balance: balance}, dsn: dsn}
	if err := db.Create(&rows.user).Error; err != nil {
		t.Fatal(err)
	}
	rows.token = Token{UserId: rows.user.Id, Key: "ledger-key-fixture", RemainingAmount: remaining, UnlimitedQuota: unlimited}
	if err := db.Create(&rows.token).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&rows.channel).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func (rows ledgerTestRows) reopen(t *testing.T) {
	t.Helper()
	current := DB
	DB, LOG_DB = nil, nil
	if err := closeDB(current); err != nil {
		t.Fatal(err)
	}
	// Reopen the same file with a new connection pool, without reseeding or migrating it.
	db := openLedgerTestDB(t, rows.dsn)
	DB, LOG_DB = db, db
}

func ledgerTestExec(t *testing.T, query string) {
	t.Helper()
	if err := DB.Exec(query).Error; err != nil {
		t.Fatal(err)
	}
}

func (rows ledgerTestRows) assertAmounts(t *testing.T, want ledgerTestAmounts) {
	t.Helper()
	user, err := GetUserById(rows.user.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := GetTokenById(rows.token.Id)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := GetChannelById(rows.channel.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	got := ledgerTestAmounts{
		balance: user.Balance, remaining: token.RemainingAmount,
		userSpent: user.SpentAmount, tokenSpent: token.SpentAmount, channelSpent: channel.SpentAmount,
		requests: user.RequestCount,
	}
	if got != want {
		t.Fatalf("wallet rows = %+v, want %+v", got, want)
	}
}

func (rows ledgerTestRows) reserve(t *testing.T, amount money.Amount) *ChargeReservation {
	t.Helper()
	r, err := ReserveCharge(context.Background(), rows.user.Id, rows.token.Id, amount)
	if err != nil || r == nil {
		t.Fatalf("reserve %s = %v, %v", amount, r, err)
	}
	return r
}

func TestReserveChargeSerializesCompetingFunds(t *testing.T) {
	for _, tt := range []struct {
		name          string
		balance       money.Amount
		remaining     money.Amount
		differentKeys bool
		insufficient  error
	}{
		{"same finite key", 100, 40, false, ErrInsufficientTokenAmount},
		{"shared account across keys", 40, 100, true, ErrInsufficientBalance},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows := newLedgerTestRows(t, tt.balance, tt.remaining, false)
			otherTokenID := rows.token.Id
			if tt.differentKeys {
				other := Token{UserId: rows.user.Id, Key: "another-ledger-key-fixture", RemainingAmount: tt.remaining}
				if err := DB.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
				otherTokenID = other.Id
			}
			const competitors = 8
			start := make(chan struct{})
			type result struct {
				hold *ChargeReservation
				err  error
			}
			results := make(chan result, competitors)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			for i := 0; i < competitors; i++ {
				tokenID := rows.token.Id
				if i%2 != 0 {
					tokenID = otherTokenID
				}
				go func(tokenID int) {
					<-start
					hold, err := ReserveCharge(ctx, rows.user.Id, tokenID, 30)
					results <- result{hold, err}
				}(tokenID)
			}
			close(start)
			var winner *ChargeReservation
			var accepted int
			for i := 0; i < competitors; i++ {
				got := <-results
				if got.err == nil && got.hold != nil {
					winner = got.hold
					accepted++
				} else if got.hold != nil || !errors.Is(got.err, tt.insufficient) {
					t.Errorf("reserve = %v, %v; want a hold or %v", got.hold, got.err, tt.insufficient)
				}
			}
			if accepted != 1 {
				t.Fatalf("accepted %d competing holds, want 1", accepted)
			}
			if balance, err := GetUserBalance(rows.user.Id); err != nil || balance != tt.balance-30 {
				t.Fatalf("account after hold = %s, %v", balance, err)
			}
			if err := winner.Refund(ctx); err != nil {
				t.Fatal(err)
			}
			rows.assertAmounts(t, ledgerTestAmounts{balance: tt.balance, remaining: tt.remaining})
		})
	}
}

func (rows ledgerTestRows) reserveWallet(t *testing.T, ctx context.Context, amount money.Amount) *ChargeReservation {
	t.Helper()
	hold, err := ReserveWalletCharge(ctx, rows.user.Id, rows.user.Group, amount)
	if err != nil || hold == nil {
		t.Fatalf("reserve wallet %s = %v, %v", amount, hold, err)
	}
	return hold
}

func hideLedgerTestTokens(t *testing.T) func() {
	t.Helper()
	// Even a lookup for id=0 would fail. Put the unrelated key back afterwards
	// to verify its amounts alongside the wallet and channel totals.
	ledgerTestExec(t, "ALTER TABLE tokens RENAME TO fixture_tokens")
	return func() { ledgerTestExec(t, "ALTER TABLE fixture_tokens RENAME TO tokens") }
}

func TestReserveWalletChargeRequiresCurrentAccount(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	oldGroup := rows.user.Group
	const currentGroup = "wallet-chat"
	if err := DB.Model(&rows.user).UpdateColumn("group", currentGroup).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		group  string
		amount money.Amount
		want   error
	}{
		{"", 0, ErrWalletGroupMismatch},
		{" \t", 10, ErrWalletGroupMismatch},
		{oldGroup, 10, ErrWalletGroupMismatch},
		{"WALLET-CHAT", 0, ErrWalletGroupMismatch},
		{currentGroup, 101, ErrInsufficientBalance},
		{currentGroup, -1, errNegativeAmount},
	} {
		if got, err := ReserveWalletCharge(ctx, rows.user.Id, tc.group, tc.amount); got != nil || !errors.Is(err, tc.want) {
			t.Errorf("reserve with group %q and amount %s = %v, %v; want %v", tc.group, tc.amount, got, err, tc.want)
		}
	}
	if err := DB.Model(&rows.user).UpdateColumn("status", UserStatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if got, err := ReserveWalletCharge(ctx, rows.user.Id, currentGroup, 0); got != nil || !errors.Is(err, ErrUserUnavailable) {
		t.Fatalf("disabled account admitted a hold: %v, %v", got, err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
	var count int64
	if err := DB.Model(&RelayCharge{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rejected reservations left %d holds, %v; want none", count, err)
	}
}

func TestWalletChargeSettlementAndRefundWithoutTokens(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		balance, held, actual money.Amount
		settle                bool
	}{
		{"zero hold at zero balance", 0, 0, 1, true},
		{"positive hold with unused funds", 100, 50, 35, true},
		{"refund", 100, 50, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rows := newLedgerTestRows(t, tc.balance, 5, false)
			restoreTokens := hideLedgerTestTokens(t)
			hold := rows.reserveWallet(t, ctx, tc.held)
			charge := ledgerTestChargeByID(t, hold.state.record.ID)
			if charge.TokenID != 0 || charge.Limited || charge.HeldAmount != tc.held || charge.Status != relayChargeHeld || charge.Owner == "" {
				t.Fatalf("invalid wallet-only hold: %+v", charge)
			}
			if balance, err := GetUserBalance(rows.user.Id); err != nil || balance != tc.balance-tc.held {
				t.Fatalf("wallet after hold = %s, %v; want %s", balance, err, tc.balance-tc.held)
			}
			want := ledgerTestAmounts{balance: tc.balance, remaining: 5}
			if tc.settle {
				if err := hold.Settle(ctx, tc.actual, rows.channel.Id); err != nil {
					t.Fatal(err)
				}
				if applied, err := hold.CommitSettlement(ctx); applied || err != nil {
					t.Fatalf("settlement replay = %t, %v; want already applied", applied, err)
				}
				if err := hold.Refund(ctx); !errors.Is(err, errChargeCompleted) {
					t.Fatalf("refund after settlement = %v; want completed charge", err)
				}
				want.balance -= tc.actual
				want.userSpent, want.channelSpent, want.requests = tc.actual, tc.actual, 1
			} else {
				for i := 0; i < 2; i++ {
					if err := hold.Refund(ctx); err != nil {
						t.Fatal(err)
					}
				}
				if charge := ledgerTestChargeByID(t, charge.ID); charge.Status != relayChargeRefunded {
					t.Fatalf("wallet refund status = %s", charge.Status)
				}
			}
			restoreTokens()
			rows.assertAmounts(t, want)
		})
	}
}

func TestChargeReservationSettlesActualAmount(t *testing.T) {
	for _, tt := range []struct {
		name                         string
		balance, remaining, reserved money.Amount
		actual                       money.Amount
		unlimited, toggle            bool
	}{
		{name: "refund unused hold", balance: 100, remaining: 80, reserved: 60, actual: 35},
		{name: "overage becomes debt", balance: 40, remaining: 50, reserved: 30, actual: 70},
		{name: "unlimited key", balance: 100, remaining: 1, reserved: 60, actual: 65, unlimited: true},
		{name: "limited key becomes unlimited", balance: 100, remaining: 80, reserved: 60, actual: 35, toggle: true},
		{name: "unlimited key becomes limited", balance: 100, remaining: 1, reserved: 60, actual: 65, unlimited: true, toggle: true},
		{name: "zero hold and charge"},
		{name: "zero estimate with positive actual", actual: 1},
		{name: "settle a positive hold to zero", balance: 100, remaining: 80, reserved: 60},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows := newLedgerTestRows(t, tt.balance, tt.remaining, tt.unlimited)
			hold := rows.reserve(t, tt.reserved)
			remainingAtHold, remainingAfter := tt.remaining, tt.remaining
			if !tt.unlimited {
				remainingAtHold -= tt.reserved
				remainingAfter -= tt.actual
			}
			rows.assertAmounts(t, ledgerTestAmounts{balance: tt.balance - tt.reserved, remaining: remainingAtHold})
			if tt.toggle {
				unlimited := !tt.unlimited
				if err := rows.token.Update(nil, &unlimited); err != nil {
					t.Fatal(err)
				}
			}
			if err := hold.Settle(context.Background(), tt.actual, rows.channel.Id); err != nil {
				t.Fatal(err)
			}
			rows.assertAmounts(t, ledgerTestAmounts{
				balance: tt.balance - tt.actual, remaining: remainingAfter,
				userSpent: tt.actual, tokenSpent: tt.actual, channelSpent: tt.actual, requests: 1,
			})
			if tt.actual > tt.balance {
				if got, err := ReserveCharge(context.Background(), rows.user.Id, rows.token.Id, 0); got != nil || !errors.Is(err, ErrInsufficientBalance) {
					t.Fatalf("a negative account balance admitted another reservation: %v, %v", got, err)
				}
			}
		})
	}
}

func TestZeroHoldRefundDoesNotNeedDatabase(t *testing.T) {
	rows := newLedgerTestRows(t, 100, 80, false)
	hold := rows.reserve(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hold.Refund(ctx); err != nil {
		t.Fatalf("refund of a zero hold needs no database operation: %v", err)
	}
	if err := hold.Settle(context.Background(), 0, rows.channel.Id); !errors.Is(err, errChargeCompleted) {
		t.Fatalf("settlement after zero refund = %v, want a completed hold", err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
}

func TestChargeReservationRollsBackAndCanRetry(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	for _, fault := range []struct{ name, target string }{
		{"reject_token", "BEFORE UPDATE OF remaining_amount ON tokens"},
		{"reject_hold", "BEFORE INSERT ON relay_charges"},
	} {
		ledgerTestExec(t, "CREATE TRIGGER "+fault.name+" "+fault.target+" BEGIN SELECT RAISE(ABORT, 'fixture reservation error'); END")
		if hold, err := ReserveCharge(ctx, rows.user.Id, rows.token.Id, 50); err == nil || hold != nil {
			t.Fatalf("%s: failed reservation returned %v, %v", fault.name, hold, err)
		}
		rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
		var count int64
		if err := DB.Model(&RelayCharge{}).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%s: durable holds = %d, %v; want none", fault.name, count, err)
		}
		ledgerTestExec(t, "DROP TRIGGER "+fault.name)
	}
	hold := rows.reserve(t, 50)
	ledgerTestExec(t, `CREATE TRIGGER reject_channel BEFORE UPDATE OF spent_amount ON channels BEGIN SELECT RAISE(ABORT, 'fixture channel error'); END`)
	if err := hold.Settle(ctx, 30, rows.channel.Id); err == nil {
		t.Fatal("expected channel write to reject settlement")
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 30})
	ledgerTestExec(t, "DROP TRIGGER reject_channel")
	if err := hold.Settle(ctx, 30, rows.channel.Id); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 70, remaining: 50, userSpent: 30, tokenSpent: 30, channelSpent: 30, requests: 1})
}

func TestChargeReservationCompletesOnce(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	hold := rows.reserve(t, 50)
	copied := *hold
	start := make(chan struct{})
	settled, refunded := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		settled <- hold.Settle(ctx, 30, rows.channel.Id)
	}()
	go func() {
		<-start
		refunded <- copied.Refund(ctx)
	}()
	close(start)
	settleErr, refundErr := <-settled, <-refunded
	switch {
	case settleErr == nil && errors.Is(refundErr, errChargeCompleted):
		rows.assertAmounts(t, ledgerTestAmounts{balance: 70, remaining: 50, userSpent: 30, tokenSpent: 30, channelSpent: 30, requests: 1})
	case refundErr == nil && errors.Is(settleErr, errChargeCompleted):
		rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
	default:
		t.Fatalf("settle error = %v, refund error = %v; exactly one must succeed", settleErr, refundErr)
	}
}

func TestChargeReservationHandlesDeletedToken(t *testing.T) {
	for _, settle := range []bool{false, true} {
		name := "refund"
		if settle {
			name = "settle"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rows := newLedgerTestRows(t, 100, 80, false)
			hold := rows.reserve(t, 50)
			if err := rows.token.Delete(); err != nil {
				t.Fatal(err)
			}
			balance, spent, requests := money.Amount(100), money.Amount(0), 0
			if settle {
				if err := hold.Settle(ctx, 35, rows.channel.Id+1); err != nil { // no stored channel
					t.Fatal(err)
				}
				balance, spent, requests = 65, 35, 1
			} else if err := hold.Refund(ctx); err != nil {
				t.Fatal(err)
			}
			user, err := GetUserById(rows.user.Id, true)
			if err != nil || user.Balance != balance || user.SpentAmount != spent || user.RequestCount != requests {
				t.Fatalf("account after %s with deleted key = %+v, %v", name, user, err)
			}
		})
	}
}

func TestTokenAuthorizationAndEditsUseCurrentFunds(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 50, false)
	oldRedis := common.RedisEnabled
	common.RedisEnabled = true // No Redis client: key auth must not use it, even when enabled.
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	stale, err := ValidateUserToken(rows.token.Key)
	if err != nil {
		t.Fatal(err)
	}
	hold := rows.reserve(t, 50)
	if _, err := ValidateUserToken(rows.token.Key); !errors.Is(err, ErrInsufficientTokenAmount) {
		t.Fatalf("expected auth to see current held funds: %v", err)
	}
	stale.Name = "updated"
	if err := stale.Update(nil, nil); err != nil {
		t.Fatal(err)
	}
	stale.Status = TokenStatusDisabled
	if err := stale.SelectUpdate(); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 50, remaining: 0})
	if other, err := ReserveCharge(ctx, rows.user.Id, rows.token.Id, 0); err == nil || other != nil {
		t.Fatalf("disabled key admitted a hold: %v, %v", other, err)
	}
	if err := hold.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	stale.Status = TokenStatusEnabled
	if err := stale.SelectUpdate(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateUserToken(rows.token.Key); err != nil {
		t.Fatalf("refunded key should be usable again: %v", err)
	}
	zero := money.Amount(0)
	if err := stale.Update(&zero, nil); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 0})
	stale.ExpiredTime = helper.GetTimestamp() - 60
	if err := stale.Update(nil, nil); err != nil {
		t.Fatal(err)
	}
	if other, err := ReserveCharge(ctx, rows.user.Id, rows.token.Id, 0); other != nil || !errors.Is(err, errTokenExpired) {
		t.Fatalf("expired key admitted a hold: %v, %v", other, err)
	}
}

func TestTokenEditOmittingLimitModePreservesLatestValue(t *testing.T) {
	rows := newLedgerTestRows(t, 100, 50, false)
	stale := rows.token
	unlimited := true
	if err := rows.token.Update(nil, &unlimited); err != nil {
		t.Fatal(err)
	}
	stale.Name = "renamed"
	if err := stale.Update(nil, nil); err != nil {
		t.Fatal(err)
	}
	saved, err := GetTokenById(rows.token.Id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Name != stale.Name || !saved.UnlimitedQuota || saved.RemainingAmount != 50 {
		t.Fatalf("name-only edit saved name %q, unlimited %t, remaining %s", saved.Name, saved.UnlimitedQuota, saved.RemainingAmount)
	}
	unlimited = false
	if err := saved.Update(nil, &unlimited); err != nil {
		t.Fatal(err)
	}
	saved, err = GetTokenById(rows.token.Id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.UnlimitedQuota {
		t.Fatal("explicit false did not switch the token back to finite mode")
	}
}

func TestWalletMathRejectsOverflow(t *testing.T) {
	ctx := context.Background()
	rows := newLedgerTestRows(t, 100, 80, false)
	if err := DB.Model(&rows.channel).Update("spent_amount", money.Amount(math.MaxInt64)).Error; err != nil {
		t.Fatal(err)
	}
	hold := rows.reserve(t, 10)
	if err := hold.Settle(ctx, 12, rows.channel.Id); err == nil {
		t.Fatal("expected channel total overflow to reject settlement")
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 90, remaining: 70, channelSpent: math.MaxInt64})
	if err := hold.Refund(ctx); err == nil {
		t.Fatal("failed settlement with a saved actual amount must not change to a refund")
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 90, remaining: 70, channelSpent: math.MaxInt64})
	if err := DB.Model(&rows.channel).Update("spent_amount", money.Amount(0)).Error; err != nil {
		t.Fatal(err)
	}
	if err := hold.Settle(ctx, 12, rows.channel.Id); err != nil {
		t.Fatal(err)
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 88, remaining: 68, userSpent: 12, tokenSpent: 12, channelSpent: 12, requests: 1})

	patch := User{Id: rows.user.Id, DisplayName: "overflow patch"}
	min := money.Amount(math.MinInt64)
	if _, _, err := patch.UpdateAsAdmin(false, &min); err == nil {
		t.Fatal("expected an unrepresentable adjustment delta to reject the entire edit")
	}
	user, err := GetUserById(rows.user.Id, true)
	if err != nil || user.Balance != 88 || user.DisplayName != "" {
		t.Fatalf("account after failed admin edit = %+v, %v", user, err)
	}
}

func TestRedeemRejectsNonpositiveAmounts(t *testing.T) {
	rows := newLedgerTestRows(t, 100, 80, false)
	for _, code := range []Redemption{{Key: "zero-fixture"}, {Key: "negative-fixture", Amount: -1}} {
		if err := code.Insert(); err != nil {
			t.Fatal(err)
		}
		if amount, err := Redeem(context.Background(), code.Key, rows.user.Id); amount != 0 || err == nil {
			t.Fatalf("redeeming nonpositive amount %s returned %s, %v", code.Amount, amount, err)
		}
		stored, err := GetRedemptionById(code.Id)
		if err != nil || stored.Amount != code.Amount || stored.Status != RedemptionCodeStatusEnabled {
			t.Fatalf("nonpositive code changed after failed redemption: %+v, %v", stored, err)
		}
	}
	rows.assertAmounts(t, ledgerTestAmounts{balance: 100, remaining: 80})
}
