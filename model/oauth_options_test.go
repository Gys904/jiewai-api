package model

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/config"
)

func TestNormalizeOAuthOrigin(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{" HTTPS://Jiewai.Example:443/ ", "https://jiewai.example"},
		{"https://Jiewai.Example:08443", "https://jiewai.example:8443"},
		{"https://Bücher.Example", "https://xn--bcher-kva.example"},
		{"HTTP://LOCALHOST:80/", "http://localhost"},
		{"http://127.42.0.1:3000", "http://127.42.0.1:3000"},
		{"http://[0:0:0:0:0:0:0:1]:80", "http://[::1]"},
		{"http://[::ffff:127.0.0.1]:3000", "http://[::ffff:7f00:1]:3000"},
		{"", ""},
		{"//jiewai.example", ""},
		{"http://jiewai.example", ""},
		{"http://localhost.example", ""},
		{"http://0.0.0.0:3000", ""},
		{"http://[::2]:3000", ""},
		{"https://127.1", ""},
		{"https://jiewai.example:65536", ""},
		{"https://jiewai..example", ""},
		{"https://[fe80::1%25eth0]", ""},
		{"https://fixture:fixture@jiewai.example", ""},
		{"https://jiewai.example/app", ""},
		{"https://jiewai.example/%2f", ""},
		{"https://jiewai.example?", ""},
		{"https://jiewai.example?x=1", ""},
		{"https://jiewai.example#", ""},
		{"https://jiewai.example#fragment", ""},
	} {
		if got := normalizeOAuthOrigin(tc.raw); got != tc.want {
			t.Errorf("normalizeOAuthOrigin(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestLoadOAuthSettingsUsesPrimaryOptionSnapshot(t *testing.T) {
	useGroupRatioOptionDB(t)
	ctx := context.Background()
	const address, origin = "HTTPS://Jiewai.Example:443/", "https://jiewai.example"
	write := func(key, value string) {
		t.Helper()
		// Simulate another process committing without publishing to this cache.
		if _, err := writeOAuthOption(DB, key, value); err != nil {
			t.Fatalf("write %s: %v", key, err)
		}
	}
	write(githubClientIDOption, " github-fixture-id ")
	write(githubClientSecretOption, " github-fixture-secret ")
	if err := UpdateOption(githubOAuthEnabledOption, "true"); err != errOAuthEnable {
		t.Fatalf("implicit ServerAddress must not permit enabling OAuth, got %v", err)
	}
	write(serverAddressOption, address)
	write(githubOAuthEnabledOption, "true")
	write(googleClientIDOption, " google-fixture-id ")
	write(googleClientSecretOption, " google-fixture-secret ")
	write(googleOAuthEnabledOption, "true")

	for _, provider := range []string{"github", "google"} {
		s, err := LoadOAuthSettings(ctx, provider)
		if err != nil || !s.Ready() || s.ClientID != provider+"-fixture-id" || s.ClientSecret != provider+"-fixture-secret" ||
			s.Origin != origin || s.RedirectURI != origin+"/oauth/"+provider {
			t.Fatalf("settings for %s did not match its primary option rows: %v", provider, err)
		}
	}
	if github, google, _ := CachedOAuthStatus(); github != (OAuthProviderStatus{}) || google != (OAuthProviderStatus{}) {
		t.Fatal("an authoritative read changed the cached status")
	}
	// A local write must publish both providers and the address from the committed snapshot.
	if err := UpdateOption(googleClientSecretOption, "google-rotated-fixture"); err != nil {
		t.Fatal(err)
	}
	if github, google, server := CachedOAuthStatus(); !github.Ready || !google.Ready || server != address ||
		github.CallbackURL != origin+"/oauth/github" || google.CallbackURL != origin+"/oauth/google" {
		t.Fatal("OAuth update did not publish the committed group")
	}

	// A different node may disable a provider before the next cache refresh.
	write(githubOAuthEnabledOption, "false")
	s, err := LoadOAuthSettings(ctx, "github")
	if err != nil || s.Enabled || s.Ready() || s.RedirectURI != origin+"/oauth/github" {
		t.Fatal("the stale cache overrode the committed disable or hid a usable callback")
	}
	loadOptionsFromDatabase()
	if github, google, _ := CachedOAuthStatus(); github.Ready || !google.Ready || github.CallbackURL != s.RedirectURI {
		t.Fatal("OAuth reload did not reflect the committed disable")
	}
}

func TestConcurrentOAuthOptionWritesUseSharedDatabaseLock(t *testing.T) {
	for _, tc := range []struct {
		name, enableKey, changeKey, value string
		err                               error
	}{
		{"github-secret", githubOAuthEnabledOption, githubClientSecretOption, " \t ", errOAuthDisableFirst},
		{"google-id", googleOAuthEnabledOption, googleClientIDOption, "", errOAuthDisableFirst},
		{"github-address", githubOAuthEnabledOption, serverAddressOption, "", errOAuthAddress},
		{"google-address", googleOAuthEnabledOption, serverAddressOption, "http://jiewai.example", errOAuthAddress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := filepath.ToSlash(filepath.Join(t.TempDir(), "oauth-options.sqlite")) + "?_busy_timeout=10000&_pragma=busy_timeout(10000)"
			primary, replica := openLedgerTestDB(t, dsn), openLedgerTestDB(t, dsn)
			t.Cleanup(func() {
				for _, db := range []*gorm.DB{primary, replica} {
					if err := closeDB(db); err != nil {
						t.Error(err)
					}
				}
			})
			if err := primary.AutoMigrate(&Option{}); err != nil {
				t.Fatal(err)
			}
			const id, secret, address = "fixture-id", "fixture-secret", "https://jiewai.example"
			// There is no switch row yet: the first writer must establish the lock.
			if err := primary.Create(&[]Option{
				{Key: serverAddressOption, Value: address},
				{Key: githubClientIDOption, Value: id}, {Key: githubClientSecretOption, Value: secret},
				{Key: googleClientIDOption, Value: id}, {Key: googleClientSecretOption, Value: secret},
			}).Error; err != nil {
				t.Fatal("could not seed OAuth fixtures")
			}

			start := make(chan struct{})
			enabled, changed := make(chan error, 1), make(chan error, 1)
			go func() {
				<-start
				_, err := writeOAuthOption(primary, tc.enableKey, "true")
				enabled <- err
			}()
			go func() {
				<-start
				_, err := writeOAuthOption(replica, tc.changeKey, tc.value)
				changed <- err
			}()
			close(start)
			enableErr, changeErr := <-enabled, <-changed
			if !(enableErr == nil && changeErr == tc.err || enableErr == errOAuthEnable && changeErr == nil) {
				t.Fatalf("expected a commit and a validation rejection, got enable=%v companion=%v", enableErr, changeErr)
			}
			values, err := readOAuthOptionValues(primary, oauthOptionKeys)
			if err != nil {
				t.Fatal("could not read committed fixture options")
			}
			keys := githubOAuthOptionKeys
			if tc.enableKey == googleOAuthEnabledOption {
				keys = googleOAuthOptionKeys
			}
			if s := keys.settings(values); s.Enabled != (enableErr == nil) || s.Ready() != s.Enabled {
				t.Fatal("committed state does not match the serialized writes")
			}
		})
	}
}

func TestOAuthOptionDatabaseErrorsAreRedacted(t *testing.T) {
	useGroupRatioOptionDB(t)
	const oldSecret = "fixture-saved-secret"
	if err := UpdateOption(googleClientSecretOption, oldSecret); err != nil {
		t.Fatal(err)
	}
	if err := DB.Exec(`CREATE TRIGGER reject_oauth_secret BEFORE UPDATE ON options
		WHEN NEW.key = 'GoogleClientSecret' BEGIN SELECT RAISE(ABORT, 'private fixture driver error'); END`).Error; err != nil {
		t.Fatal(err)
	}
	var sqlOutput bytes.Buffer
	baseDB := DB
	DB = baseDB.Session(&gorm.Session{Logger: gormlogger.New(log.New(&sqlOutput, "", 0), gormlogger.Config{LogLevel: gormlogger.Info})})
	if err := UpdateOption(googleClientSecretOption, "fixture-rejected-secret"); err != errOAuthSave {
		t.Fatal("expected a sanitized OAuth write error")
	}
	s, err := LoadOAuthSettings(context.Background(), "google")
	config.OptionMapRWMutex.RLock()
	cachedSecret := config.OptionMap[googleClientSecretOption]
	config.OptionMapRWMutex.RUnlock()
	if err != nil || s.ClientSecret != oldSecret || cachedSecret != oldSecret {
		t.Fatal("rejected OAuth write changed the committed or cached settings")
	}
	if err := baseDB.Migrator().DropTable(&Option{}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOAuthSettings(context.Background(), "google"); err != errOAuthLoad {
		t.Fatal("expected a sanitized OAuth read error")
	}
	if sqlOutput.Len() != 0 {
		t.Fatal("OAuth settings queries reached the SQL logger")
	}
}
