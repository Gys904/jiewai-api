package model

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"jiewai-api/common/blacklist"
)

func useOAuthTestDB(t *testing.T) {
	t.Helper()
	dsn := filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.sqlite")) + "?_busy_timeout=10000&_pragma=busy_timeout(10000)"
	db := openLedgerTestDB(t, dsn)
	oldDB, oldLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogDB
		if err := closeDB(db); err != nil {
			t.Error(err)
		}
	})
	ledgerTestExec(t, "PRAGMA journal_mode=WAL")
	if err := db.AutoMigrate(&User{}, &Log{}, &OAuthAttempt{}); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthNullableUniqueLinks(t *testing.T) {
	useOAuthTestDB(t)
	ctx := context.Background()
	unlinked := []User{{Username: "unlinked-a", AffCode: "fixture-a"}, {Username: "unlinked-b", AffCode: "fixture-b"}}
	if err := DB.Create(&unlinked).Error; err != nil {
		t.Fatal(err)
	}
	github, google := "100001", strings.Repeat("ab", 32)
	linked := User{Username: "linked", GitHubId: &github, GoogleId: &google}
	if err := linked.Insert(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for provider, identity := range map[string]string{"github": github, "google": google} {
		user, err := FindOAuthUser(ctx, provider, identity)
		if err != nil || user.Id != linked.Id {
			t.Fatalf("%s: linked user not found: %v", provider, err)
		}
		for _, account := range unlinked {
			if binding, err := OAuthBinding(ctx, account.Id, provider); err != nil || binding != "" {
				t.Fatalf("%s: expected an unlinked user: %v", provider, err)
			}
		}
		if err := BindOAuthIdentity(ctx, unlinked[0].Id, provider, "", identity); !errors.Is(err, ErrOAuthIdentityTaken) {
			t.Fatalf("%s: duplicate bind = %v", provider, err)
		}
	}
	duplicate := User{Username: "duplicate", GitHubId: &github}
	if err := duplicate.Insert(ctx, 0); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate OAuth signup = %v", err)
	}
	encoded, err := json.Marshal(linked)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "\"github_id\"") || strings.Contains(string(encoded), "\"google_id\"") ||
		strings.Contains(string(encoded), github) || strings.Contains(string(encoded), google) {
		t.Fatal("an OAuth identity was serialized in the user JSON")
	}
	if _, err := FindOAuthUser(ctx, "github", "100002"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("unclaimed identity = %v, want record not found", err)
	}
	if err := DB.Migrator().DropTable(&User{}); err != nil {
		t.Fatal(err)
	}
	if _, err := FindOAuthUser(ctx, "github", github); !errors.Is(err, errOAuthUserLookup) {
		t.Fatalf("failed lookup = %v, want sanitized lookup error", err)
	}
}

func TestOAuthBindingOnlyUpdatesProviderOnEnabledUser(t *testing.T) {
	useOAuthTestDB(t)
	ctx := context.Background()
	previous, replacement, google := "100001", "100002", strings.Repeat("ab", 32)
	user := User{Username: "linked", DisplayName: "Before", Password: "fixture", AffCode: "fixture",
		Balance: 123, SpentAmount: 45, RequestCount: 6, GitHubId: &previous, GoogleId: &google}
	if err := DB.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { blacklist.UnbanUser(user.Id) })
	if captured, err := OAuthBinding(ctx, user.Id, "github"); err != nil || captured != previous {
		t.Fatalf("could not capture prior binding: %v", err)
	}
	if err := BindOAuthIdentity(ctx, user.Id, "github", previous, replacement); err != nil {
		t.Fatal(err)
	}
	want := user
	want.GitHubId = &replacement
	if got, err := GetUserById(user.Id, true); err != nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("bind did not modify exactly the provider column: %v", err)
	}
	if err := BindOAuthIdentity(ctx, user.Id, "github", previous, replacement); !errors.Is(err, ErrOAuthBindingChanged) {
		t.Fatalf("stale prior binding = %v", err)
	}
	if err := BindOAuthIdentity(ctx, user.Id, "github", replacement, replacement); err != nil {
		t.Fatalf("unchanged valid binding = %v", err)
	}

	// The stale profile includes the old link and an unrelated value for the other provider.
	other := strings.Repeat("cd", 32)
	user.GoogleId, user.DisplayName = &other, "After"
	if err := user.Update(false); err != nil {
		t.Fatal(err)
	}
	want.DisplayName = "After"
	if got, err := GetUserById(user.Id, true); err != nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("profile write did not preserve the provider columns: %v", err)
	}
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Update("status", UserStatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := OAuthBinding(ctx, user.Id, "github"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("disabled user's binding = %v", err)
	}
	if err := BindOAuthIdentity(ctx, user.Id, "github", replacement, replacement); !errors.Is(err, ErrOAuthBindingChanged) {
		t.Fatalf("disabled user's idempotent bind = %v", err)
	}
	if err := DeleteUserById(user.Id); err != nil {
		t.Fatal(err)
	}
	for provider, identity := range map[string]string{"github": replacement, "google": google} {
		found, err := FindOAuthUser(ctx, provider, identity)
		if err != nil || found.Id != user.Id || found.Status != UserStatusDeleted {
			t.Fatalf("%s: deleted user's link was not reserved: %v", provider, err)
		}
	}
}

func TestOAuthAttemptMatchesScopeAndPrunesExpired(t *testing.T) {
	useOAuthTestDB(t)
	ctx := context.Background()
	now := time.Now()
	attempt := OAuthAttempt{StateHash: "state-fixture", BrowserHash: "browser-fixture", Provider: "google",
		Intent: "bind", UserID: 7, SessionID: "session-fixture", ConfigHash: "config-fixture",
		PreviousIdentity: strings.Repeat("ab", 32), PKCEVerifier: "verifier-fixture", Nonce: "nonce-fixture",
		ExpiresAt: now.Add(time.Minute).Unix()}
	expired := attempt
	expired.StateHash, expired.ExpiresAt = "expired-fixture", now.Unix()-1
	if err := DB.Create(&expired).Error; err != nil {
		t.Fatal(err)
	}
	if err := StoreOAuthAttempt(ctx, &attempt); err != nil {
		t.Fatal(err)
	}
	var discarded OAuthAttempt
	if err := DB.Take(&discarded, "state_hash = ?", expired.StateHash).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expired attempt was not pruned: %v", err)
	}
	for name, change := range map[string]func(*OAuthAttempt){
		"state":    func(a *OAuthAttempt) { a.StateHash = "wrong" },
		"browser":  func(a *OAuthAttempt) { a.BrowserHash = "wrong" },
		"provider": func(a *OAuthAttempt) { a.Provider = "github" },
		"user":     func(a *OAuthAttempt) { a.UserID = 0 },
		"session":  func(a *OAuthAttempt) { a.SessionID = "" },
		"config":   func(a *OAuthAttempt) { a.ConfigHash = "wrong" },
	} {
		t.Run(name, func(t *testing.T) {
			scope := attempt
			change(&scope)
			got, err := ConsumeOAuthAttempt(ctx, scope, now)
			if got != (OAuthAttempt{}) || !errors.Is(err, ErrOAuthAttemptInvalid) {
				t.Fatalf("mismatched scope = %v", err)
			}
		})
	}
	if _, err := ConsumeOAuthAttempt(ctx, attempt, time.Unix(attempt.ExpiresAt, 0)); !errors.Is(err, ErrOAuthAttemptInvalid) {
		t.Fatalf("attempt valid at expiry boundary: %v", err)
	}
	scope := OAuthAttempt{StateHash: attempt.StateHash, BrowserHash: attempt.BrowserHash, Provider: attempt.Provider,
		UserID: attempt.UserID, SessionID: attempt.SessionID, ConfigHash: attempt.ConfigHash}
	if got, err := ConsumeOAuthAttempt(ctx, scope, now); err != nil || got != attempt {
		t.Fatalf("matching attempt did not return stored state: %v", err)
	}
	if _, err := ConsumeOAuthAttempt(ctx, scope, now); !errors.Is(err, ErrOAuthAttemptInvalid) {
		t.Fatalf("used attempt = %v", err)
	}
}

func TestOAuthAttemptConcurrentConsumeHasOneWinner(t *testing.T) {
	useOAuthTestDB(t)
	ctx := context.Background()
	now := time.Now()
	attempt := OAuthAttempt{StateHash: "state-fixture", BrowserHash: "browser-fixture", Provider: "github",
		Intent: "login", ConfigHash: "config-fixture", ExpiresAt: now.Add(time.Minute).Unix()}
	if err := StoreOAuthAttempt(ctx, &attempt); err != nil {
		t.Fatal(err)
	}
	start, results := make(chan struct{}), make(chan error, 2)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			_, err := ConsumeOAuthAttempt(ctx, attempt, now)
			results <- err
		}()
	}
	close(start)
	wins := 0
	for i := 0; i < cap(results); i++ {
		err := <-results
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrOAuthAttemptInvalid) {
			t.Errorf("concurrent consume failure = %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d attempts consumed the row, want 1", wins)
	}
}
