package billing

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/money"
	"jiewai-api/model"
)

func TestWalletReservationCancellationUsesSharedRefund(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.ToSlash(filepath.Join(t.TempDir(), "wallet.sqlite"))), &gorm.Config{Logger: gormlogger.Discard})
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
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&model.User{}, &model.RelayCharge{}); err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "wallet-fixture", Password: "fixture", Group: "wallet", Balance: 100}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}

	const held money.Amount = 25
	capture := &model.RelayLogCapture{}
	ctx, cancel := context.WithCancel(model.WithRelayLog(context.Background(), capture))
	defer cancel()
	for _, tokenID := range []int{0, -1} {
		if r, err := Reserve(ctx, user.Id, tokenID, held); r != nil || !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("token reservation with id %d returned %v, %v", tokenID, r, err)
		}
	}
	hold, err := ReserveWallet(ctx, user.Id, user.Group, held)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Refund(context.Background()) })
	if hold.Amount() != held || capture.Attempt.ReservedAmount != held {
		t.Fatal("wallet reservation failed to record its hold")
	}
	upstream, err := hold.Dispatch(1, "fixture-model", "")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if !errors.Is(upstream.Err(), context.Canceled) {
		t.Fatalf("outbound context was not canceled: %v", upstream.Err())
	}
	if err := hold.Refund(ctx); err != nil {
		t.Fatalf("canceled request did not confirm the wallet refund: %v", err)
	}
	if balance, err := model.GetUserBalance(user.Id); err != nil || balance != user.Balance {
		t.Fatalf("wallet balance after canceled request = %s, %v; want %s", balance, err, user.Balance)
	}
	if capture.Attempt.RefundedAmount != held || capture.Attempt.RefundFailed {
		t.Fatalf("wallet refund did not reach relay diagnostics: %+v", capture.Attempt)
	}
}
