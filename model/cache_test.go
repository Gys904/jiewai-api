package model

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestChannelCacheStartupAndRefreshHandleReadFailure(t *testing.T) {
	db := openLedgerTestDB(t, filepath.ToSlash(filepath.Join(t.TempDir(), "channels.sqlite")))
	previousDB := DB
	channelSyncLock.RLock()
	previousCache := group2model2channels
	channelSyncLock.RUnlock()
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		channelSyncLock.Lock()
		group2model2channels = previousCache
		channelSyncLock.Unlock()
		if err := closeDB(db); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&Channel{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := LoadChannelCache(ctx); err != nil {
		t.Fatalf("empty enabled-channel set was rejected: %v", err)
	}
	channels := []Channel{
		{Status: ChannelStatusEnabled, Group: "default,paid", Models: "fixture"},
		{Status: ChannelStatusManuallyDisabled, Group: "default", Models: "disabled"},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	if err := LoadChannelCache(ctx); err != nil {
		t.Fatal(err)
	}
	assertCached := func() {
		t.Helper()
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		for _, group := range []string{"default", "paid"} {
			got := group2model2channels[group]["fixture"]
			if len(got) != 1 || got[0].Id != channels[0].Id {
				t.Errorf("valid enabled route for %s was not cached", group)
			}
		}
		if len(group2model2channels["default"]["disabled"]) != 0 {
			t.Error("disabled channel was cached")
		}
	}
	assertCached()

	// The table and its columns still exist, but scanning the row must fail.
	if err := db.Exec("UPDATE channels SET priority = ? WHERE id = ?", "invalid-priority", channels[0].Id).Error; err != nil {
		t.Fatal(err)
	}
	if err := LoadChannelCache(ctx); err == nil || !strings.Contains(err.Error(), "routing cache") {
		t.Fatalf("startup did not reject a failed cache read: %v", err)
	}
	assertCached()
	InitChannelCache()
	assertCached()
}
