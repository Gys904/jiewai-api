package model

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jiewai-api/common/config"
	billingratio "jiewai-api/relay/billing/ratio"

	"gorm.io/gorm"
)

const (
	defaultGroupRatioFixture = `{"default":1}`
	validGroupRatioFixture   = ` { "paid": 2.5, "default": 0 } `
	validGroupRatioJSON      = `{"default":0,"paid":2.5}`
)

func TestUnknownOptionIsNotSaved(t *testing.T) {
	useGroupRatioOptionDB(t)
	const key = "UnknownSetting"
	if err := UpdateOption(key, "1"); err == nil {
		t.Fatal("accepted an unknown setting")
	}
	var count int64
	if err := DB.Model(&Option{}).Where(Option{Key: key}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("unknown option rows = %d, error = %v", count, err)
	}
}

func TestConcurrentEmailOptionWritesUseSharedDatabaseLock(t *testing.T) {
	dsn := filepath.ToSlash(filepath.Join(t.TempDir(), "options.sqlite")) + "?_busy_timeout=10000&_pragma=busy_timeout(10000)"
	open := func() *gorm.DB {
		db := openLedgerTestDB(t, dsn)
		t.Cleanup(func() {
			if err := closeDB(db); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	db, replica := open(), open()
	if err := db.AutoMigrate(&Option{}); err != nil {
		t.Fatal(err)
	}
	const sender = "sender@example.test"
	if err := db.Create(&[]Option{{Key: smtpFromOption, Value: sender}, {Key: emailVerificationOption, Value: "false"}}).Error; err != nil {
		t.Fatal(err)
	}

	// Exercise the competing database writes without the process-local cache mutex,
	// as if the two settings requests were served by different replicas.
	start := make(chan struct{})
	enabled, cleared := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := writeEmailOption(db, emailVerificationOption, "true")
		enabled <- err
	}()
	go func() {
		<-start
		_, err := writeEmailOption(replica, smtpFromOption, " \t ")
		cleared <- err
	}()
	close(start)
	enableErr, clearErr := <-enabled, <-cleared

	var want emailOptions
	switch {
	case enableErr == nil && clearErr != nil && clearErr.Error() == "请先关闭邮箱验证，再清空 SMTP 发送者邮箱。":
		want = emailOptions{verification: "true", from: sender}
	case clearErr == nil && enableErr != nil && enableErr.Error() == "启用邮箱验证前，请填写 SMTP 发送者邮箱。":
		want = emailOptions{verification: "false"}
	default:
		t.Fatalf("expected one success and one validation error; enable = %v, clear = %v", enableErr, clearErr)
	}
	for key, value := range map[string]string{emailVerificationOption: want.verification, smtpFromOption: want.from} {
		var option Option
		if err := db.Take(&option, Option{Key: key}).Error; err != nil || option.Value != value {
			t.Errorf("stored %s = %q, want %q (error: %v)", key, option.Value, value, err)
		}
	}
}

func TestEmailOptionWritesPublishDatabasePair(t *testing.T) {
	useGroupRatioOptionDB(t)
	const sender = "sender@example.test"
	// Change the sender in the database without refreshing this node's cache.
	if _, err := writeEmailOption(DB, smtpFromOption, " "+sender+" "); err != nil {
		t.Fatal(err)
	}
	if err := UpdateOption(emailVerificationOption, "true"); err != nil {
		t.Fatal(err)
	}
	assertEmailOptionState(t, emailOptions{verification: "true", from: sender})

	// Even though this node still has verification enabled, a committed disable
	// permits clearing the sender. Publish both values from the transaction.
	if _, err := writeEmailOption(DB, emailVerificationOption, "false"); err != nil {
		t.Fatal(err)
	}
	if err := UpdateOption(smtpFromOption, " \t "); err != nil {
		t.Fatal(err)
	}
	assertEmailOptionState(t, emailOptions{verification: "false"})
}

func assertEmailOptionState(t *testing.T, want emailOptions) {
	t.Helper()
	config.OptionMapRWMutex.RLock()
	defer config.OptionMapRWMutex.RUnlock()
	got := emailOptions{verification: config.OptionMap[emailVerificationOption], from: config.OptionMap[smtpFromOption]}
	if got != want || config.EmailVerificationEnabled != (want.verification == "true") || config.SMTPFrom != want.from {
		t.Errorf("email option map = %+v, runtime verification = %t, sender = %q; want %+v", got, config.EmailVerificationEnabled, config.SMTPFrom, want)
	}
}

func TestConcurrentTurnstileOptionWritesUseSharedDatabaseLock(t *testing.T) {
	for _, clearKey := range []string{turnstileSiteKeyOption, turnstileSecretKeyOption} {
		t.Run(clearKey, func(t *testing.T) {
			dsn := filepath.ToSlash(filepath.Join(t.TempDir(), "options.sqlite")) + "?_busy_timeout=10000&_pragma=busy_timeout(10000)"
			db, replica := openLedgerTestDB(t, dsn), openLedgerTestDB(t, dsn)
			t.Cleanup(func() {
				for _, connection := range []*gorm.DB{db, replica} {
					if err := closeDB(connection); err != nil {
						t.Error(err)
					}
				}
			})
			if err := db.AutoMigrate(&Option{}); err != nil {
				t.Fatal(err)
			}
			const site, secret = "fixture-site", "fixture-secret"
			// No flag row yet: concurrent writers must create or lock it before reading the keys.
			if err := db.Create(&[]Option{{Key: turnstileSiteKeyOption, Value: site}, {Key: turnstileSecretKeyOption, Value: secret}}).Error; err != nil {
				t.Fatal("could not seed Turnstile fixtures")
			}
			start := make(chan struct{})
			enabled, cleared := make(chan error, 1), make(chan error, 1)
			go func() {
				<-start
				_, err := writeTurnstileOption(db, turnstileCheckOption, "true")
				enabled <- err
			}()
			go func() {
				<-start
				_, err := writeTurnstileOption(replica, clearKey, " \t ")
				cleared <- err
			}()
			close(start)
			enableErr, clearErr := <-enabled, <-cleared

			want := map[string]string{turnstileCheckOption: "true", turnstileSiteKeyOption: site, turnstileSecretKeyOption: secret}
			switch {
			case enableErr == nil && clearErr == errTurnstileDisableFirst:
			case clearErr == nil && enableErr == errTurnstileKeysRequired:
				want[turnstileCheckOption], want[clearKey] = "false", ""
			default:
				t.Fatalf("expected one success and one validation error; enable = %v, clear = %v", enableErr, clearErr)
			}
			for key, value := range want {
				var option Option
				if err := db.Take(&option, Option{Key: key}).Error; err != nil || option.Value != value {
					t.Errorf("%s did not match the committed state", key)
				}
			}
		})
	}
}

func TestTurnstileOptionWritesPublishDatabaseTriad(t *testing.T) {
	useGroupRatioOptionDB(t)
	const site, secret, rotatedSite = "fixture-site", "fixture-secret", "fixture-rotated-site"
	// Simulate other replicas committing changes without refreshing the local cache.
	for _, option := range []Option{{Key: turnstileSiteKeyOption, Value: " " + site}, {Key: turnstileSecretKeyOption, Value: secret + " "}} {
		if _, err := writeTurnstileOption(DB, option.Key, option.Value); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateOption(turnstileCheckOption, "true"); err != nil {
		t.Fatal(err)
	}
	assertTurnstileOptionState(t, turnstileOptions{enabled: "true", siteKey: site, secretKey: secret})

	for _, option := range []Option{{Key: turnstileCheckOption, Value: "false"}, {Key: turnstileSiteKeyOption, Value: rotatedSite}} {
		if _, err := writeTurnstileOption(DB, option.Key, option.Value); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateOption(turnstileSecretKeyOption, " \t "); err != nil {
		t.Fatal(err)
	}
	assertTurnstileOptionState(t, turnstileOptions{enabled: "false", siteKey: rotatedSite})
}

func TestTurnstileOptionReloadKeepsEnabledFlagWithMissingKey(t *testing.T) {
	useGroupRatioOptionDB(t)
	const site = "fixture-site"
	if err := DB.Create(&[]Option{
		{Key: turnstileCheckOption, Value: "true"},
		{Key: turnstileSiteKeyOption, Value: " " + site + " "},
		{Key: turnstileSecretKeyOption, Value: " \t "},
	}).Error; err != nil {
		t.Fatal("could not seed old Turnstile configuration")
	}
	loadOptionsFromDatabase()
	assertTurnstileOptionState(t, turnstileOptions{enabled: "true", siteKey: site})
	if err := UpdateOption(turnstileCheckOption, "true"); err != errTurnstileKeysRequired {
		t.Fatalf("expected whitespace-only stored key to block enable, got %v", err)
	}
	assertTurnstileOptionState(t, turnstileOptions{enabled: "true", siteKey: site})
}

func assertTurnstileOptionState(t *testing.T, want turnstileOptions) {
	t.Helper()
	enabled, site, secret := config.TurnstileOptions()
	if enabled != (want.enabled == "true") || site != want.siteKey || secret != want.secretKey {
		t.Error("runtime Turnstile snapshot did not match the expected settings")
	}
	config.OptionMapRWMutex.RLock()
	defer config.OptionMapRWMutex.RUnlock()
	if config.OptionMap[turnstileCheckOption] != want.enabled || config.OptionMap[turnstileSiteKeyOption] != want.siteKey || config.OptionMap[turnstileSecretKeyOption] != want.secretKey {
		t.Error("Turnstile option map did not match the expected settings")
	}
}

func TestGroupRatioOptionRejectsInvalidWrites(t *testing.T) {
	useGroupRatioOptionDB(t)
	invalidValues := []string{`{"default":`, `null`, `{"paid":9,"default":null}`, `{"default":"2"}`, `{"default":-1}`, `{"default":1e400}`}
	for _, value := range invalidValues {
		if err := UpdateOption(groupRatioOption, value); err == nil {
			t.Fatalf("accepted invalid initial value %q", value)
		}
		assertGroupRatioOptionAbsent(t)
		assertGroupRatioOptionState(t, defaultGroupRatioFixture, defaultGroupRatioFixture)
	}

	if err := UpdateOption(groupRatioOption, validGroupRatioFixture); err != nil {
		t.Fatal(err)
	}
	assertGroupRatioOptionRow(t, validGroupRatioFixture)
	assertGroupRatioOptionState(t, validGroupRatioFixture, validGroupRatioJSON)
	if got := billingratio.GetGroupRatio("default"); got != 0 {
		t.Fatalf("group ratio = %g, want explicit zero", got)
	}
	for _, value := range invalidValues {
		if err := UpdateOption(groupRatioOption, value); err == nil {
			t.Fatalf("accepted invalid replacement value %q", value)
		}
		assertGroupRatioOptionRow(t, validGroupRatioFixture)
		assertGroupRatioOptionState(t, validGroupRatioFixture, validGroupRatioJSON)
	}

	if err := UpdateOption(groupRatioOption, `{}`); err != nil {
		t.Fatal(err)
	}
	assertGroupRatioOptionRow(t, `{}`)
	assertGroupRatioOptionState(t, `{}`, `{}`)
}

func TestGroupRatioOptionDoesNotPublishRejectedDatabaseWrite(t *testing.T) {
	useGroupRatioOptionDB(t)
	for _, operation := range []string{"INSERT", "UPDATE"} {
		if err := DB.Exec(`CREATE TRIGGER reject_group_ratio_` + operation + ` BEFORE ` + operation + ` ON options
			WHEN NEW.value = '{"default":3}' BEGIN SELECT RAISE(ABORT, 'rejected group ratio'); END`).Error; err != nil {
			t.Fatal(err)
		}
	}
	const rejected = `{"default":3}`
	if err := UpdateOption(groupRatioOption, rejected); err == nil {
		t.Fatal("database accepted initial write blocked by the trigger")
	}
	assertGroupRatioOptionAbsent(t)
	assertGroupRatioOptionState(t, defaultGroupRatioFixture, defaultGroupRatioFixture)

	if err := UpdateOption(groupRatioOption, validGroupRatioFixture); err != nil {
		t.Fatal(err)
	}
	if err := UpdateOption(groupRatioOption, rejected); err == nil {
		t.Fatal("database accepted replacement write blocked by the trigger")
	}
	assertGroupRatioOptionRow(t, validGroupRatioFixture)
	assertGroupRatioOptionState(t, validGroupRatioFixture, validGroupRatioJSON)
}

func TestGroupRatioOptionReloadSkipsInvalidStoredValue(t *testing.T) {
	useGroupRatioOptionDB(t)
	const invalid = `{"paid":9,"default":null}`
	if err := DB.Create(&Option{Key: groupRatioOption, Value: invalid}).Error; err != nil {
		t.Fatal(err)
	}
	loadOptionsFromDatabase()
	assertGroupRatioOptionRow(t, invalid)
	assertGroupRatioOptionState(t, defaultGroupRatioFixture, defaultGroupRatioFixture)

	if err := UpdateOption(groupRatioOption, validGroupRatioFixture); err != nil {
		t.Fatal(err)
	}
	if err := DB.Model(&Option{}).Where(Option{Key: groupRatioOption}).Update("value", invalid).Error; err != nil {
		t.Fatal(err)
	}
	loadOptionsFromDatabase()
	assertGroupRatioOptionState(t, validGroupRatioFixture, validGroupRatioJSON)
	InitOptionMap()
	assertGroupRatioOptionRow(t, invalid)
	assertGroupRatioOptionState(t, validGroupRatioFixture, validGroupRatioJSON)

	const validReplacement = ` {"paid":0} `
	if err := DB.Model(&Option{}).Where(Option{Key: groupRatioOption}).Update("value", validReplacement).Error; err != nil {
		t.Fatal(err)
	}
	loadOptionsFromDatabase()
	assertGroupRatioOptionState(t, validReplacement, `{"paid":0}`)
}

func TestStartupOptionsRejectInvalidStoredValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []Option
		want string
	}{
		{"auth switch", []Option{{Key: "RegisterEnabled", Value: "TRUE"}}, "RegisterEnabled"},
		{"Turnstile switch", []Option{{Key: turnstileCheckOption, Value: "1"}}, turnstileCheckOption},
		{"Turnstile keys", []Option{
			{Key: turnstileCheckOption, Value: "true"},
			{Key: turnstileSiteKeyOption, Value: "site"},
			{Key: turnstileSecretKeyOption, Value: " \t "},
		}, turnstileCheckOption},
		{"email sender", []Option{{Key: emailVerificationOption, Value: "true"}, {Key: smtpFromOption, Value: " \t "}}, emailVerificationOption},
		{"OAuth credentials", []Option{
			{Key: githubOAuthEnabledOption, Value: "true"},
			{Key: githubClientIDOption, Value: "client"},
			{Key: serverAddressOption, Value: "https://jiewai.example"},
		}, githubOAuthEnabledOption},
		{"OAuth origin", []Option{
			{Key: googleOAuthEnabledOption, Value: "true"},
			{Key: googleClientIDOption, Value: "client"},
			{Key: googleClientSecretOption, Value: "secret"},
			{Key: serverAddressOption, Value: "https://jiewai.example/path"},
		}, googleOAuthEnabledOption},
		{"group ratio", []Option{{Key: groupRatioOption, Value: `{"default":null}`}}, groupRatioOption},
		{"reservation buffer", []Option{{Key: "ReservationTokenBuffer", Value: "-1"}}, "ReservationTokenBuffer"},
		{"signup bonus", []Option{{Key: "SignupBonus", Value: "0.000000001"}}, "SignupBonus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useGroupRatioOptionDB(t)
			if err := UpdateOption("Notice", "previous"); err != nil {
				t.Fatal(err)
			}
			if err := DB.Save(&Option{Key: "Notice", Value: "replacement"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := DB.Create(&tc.rows).Error; err != nil {
				t.Fatal(err)
			}
			if err := InitOptionMapForStartup(context.Background()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("startup validation for %s: %v", tc.want, err)
			}
			if got := config.OptionMap["Notice"]; got != "previous" {
				t.Fatalf("failed startup published a partial option map: notice = %q", got)
			}
		})
	}
}

func TestStartupOptionsAllowEmptyOrUnrelatedSettings(t *testing.T) {
	useGroupRatioOptionDB(t)
	ctx := context.Background()
	if err := InitOptionMapForStartup(ctx); err != nil {
		t.Fatalf("empty options table was rejected: %v", err)
	}
	rows, err := AllOption()
	if err != nil || len(rows) != 0 {
		t.Fatalf("startup seeded options or could not read them: %d rows, %v", len(rows), err)
	}
	if err := DB.Create(&[]Option{
		{Key: config.DisplayCurrencyOption, Value: "unsupported"},
		{Key: LogRetentionOption, Value: "outdated"},
		{Key: "OidcEnabled", Value: "obsolete"},
		{Key: serverAddressOption, Value: "https://jiewai.example/path"}, // not an OAuth origin, but OAuth is off
		{Key: groupRatioOption, Value: `{}`},
		{Key: modelPricesOption, Value: `{}`},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitOptionMapForStartup(ctx); err != nil {
		t.Fatalf("empty billing data, disabled integrations or unrelated rows blocked startup: %v", err)
	}
	assertGroupRatioOptionState(t, `{}`, `{}`)
}

func TestStartupOptionsPublishConfiguredAuthentication(t *testing.T) {
	useGroupRatioOptionDB(t)
	if err := DB.Create(&[]Option{
		{Key: emailVerificationOption, Value: "true"},
		{Key: smtpFromOption, Value: "sender@example.test"},
		{Key: turnstileCheckOption, Value: "true"},
		{Key: turnstileSiteKeyOption, Value: " site "},
		{Key: turnstileSecretKeyOption, Value: " secret "},
		{Key: githubOAuthEnabledOption, Value: "true"},
		{Key: githubClientIDOption, Value: "client"},
		{Key: githubClientSecretOption, Value: "secret"},
		{Key: serverAddressOption, Value: "HTTPS://Jiewai.Example:443/"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitOptionMapForStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertEmailOptionState(t, emailOptions{verification: "true", from: "sender@example.test"})
	assertTurnstileOptionState(t, turnstileOptions{enabled: "true", siteKey: "site", secretKey: "secret"})
	github, google, _ := CachedOAuthStatus()
	if !github.Ready || github.CallbackURL != "https://jiewai.example/oauth/github" || google.Ready {
		t.Fatalf("unexpected OAuth readiness after startup: GitHub = %+v, Google = %+v", github, google)
	}
}

func TestOptionStartupAndRefreshHandlePriceAndReadFailures(t *testing.T) {
	useGroupRatioOptionDB(t)
	ctx := context.Background()
	if err := DB.Create(&[]Option{
		{Key: modelPricesOption, Value: `{"1:fixture":{"input_price":0,"output_price":1}}`},
		{Key: "Notice", Value: "previous"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitOptionMapForStartup(ctx); err != nil {
		t.Fatal(err)
	}
	assertState := func(wantNotice string) {
		t.Helper()
		if got := config.OptionMap["Notice"]; got != wantNotice {
			t.Errorf("notice = %q, want %q", got, wantNotice)
		}
		price, ok := GetModelPriceRates("fixture", 1)
		if !ok || price.InputPrice == nil || *price.InputPrice != 0 || price.OutputPrice == nil || *price.OutputPrice != 1 {
			t.Error("last valid stored prices were not in use")
		}
	}
	assertState("previous")

	for _, row := range []Option{{Key: modelPricesOption, Value: `{"1:fixture":`}, {Key: "Notice", Value: "replacement"}} {
		if err := DB.Save(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := InitOptionMapForStartup(ctx); err == nil || !strings.Contains(err.Error(), "model prices") {
		t.Fatalf("invalid prices did not block startup: %v", err)
	}
	assertState("previous")
	loadOptionsFromDatabase()
	assertState("replacement") // a normal refresh keeps prices but applies other valid changes

	if err := DB.Exec("DROP TABLE options").Error; err != nil {
		t.Fatal(err)
	}
	if err := InitOptionMapForStartup(ctx); err == nil || !strings.Contains(err.Error(), "load options") {
		t.Fatalf("failed options read did not block startup: %v", err)
	}
	loadOptionsFromDatabase()
	assertState("replacement")
}

func useGroupRatioOptionDB(t *testing.T) {
	t.Helper()
	db := openLedgerTestDB(t, filepath.ToSlash(filepath.Join(t.TempDir(), "options.sqlite")))
	previousDB, previousRatios := DB, billingratio.GroupRatio2JSONString()
	modelPricesMu.RLock()
	previousPrices := modelPrices
	modelPricesMu.RUnlock()
	config.OptionMapRWMutex.Lock()
	previousOptions := config.OptionMap
	previousAddress := config.ServerAddress
	previousFrom, previousVerification := config.SMTPFrom, config.EmailVerificationEnabled
	previousEnabled, previousSite, previousSecret := config.TurnstileCheckEnabled, config.TurnstileSiteKey, config.TurnstileSecretKey
	config.OptionMap = nil
	config.OptionMapRWMutex.Unlock()
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		config.OptionMapRWMutex.Lock()
		config.OptionMap = previousOptions
		config.ServerAddress = previousAddress
		config.SMTPFrom, config.EmailVerificationEnabled = previousFrom, previousVerification
		config.TurnstileCheckEnabled, config.TurnstileSiteKey, config.TurnstileSecretKey = previousEnabled, previousSite, previousSecret
		config.OptionMapRWMutex.Unlock()
		replaceModelPrices(previousPrices)
		if err := billingratio.UpdateGroupRatioByJSONString(previousRatios); err != nil {
			t.Error(err)
		}
		if err := closeDB(db); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&Option{}); err != nil {
		t.Fatal(err)
	}
	if err := billingratio.UpdateGroupRatioByJSONString(defaultGroupRatioFixture); err != nil {
		t.Fatal(err)
	}
	InitOptionMap()
}

func assertGroupRatioOptionAbsent(t *testing.T) {
	t.Helper()
	var count int64
	if err := DB.Model(&Option{}).Where(Option{Key: groupRatioOption}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("query group ratio rows: count = %d, error = %v; want no row", count, err)
	}
}

func assertGroupRatioOptionRow(t *testing.T, want string) {
	t.Helper()
	var row Option
	if err := DB.Take(&row, Option{Key: groupRatioOption}).Error; err != nil || row.Value != want {
		t.Fatalf("read group ratio row: value = %q, error = %v; want %q", row.Value, err, want)
	}
}

func assertGroupRatioOptionState(t *testing.T, raw, encoded string) {
	t.Helper()
	config.OptionMapRWMutex.RLock()
	value := config.OptionMap[groupRatioOption]
	config.OptionMapRWMutex.RUnlock()
	if value != raw {
		t.Errorf("option map group ratio = %q, want %q", value, raw)
	}
	if got := billingratio.GroupRatio2JSONString(); got != encoded {
		t.Errorf("live group ratio = %q, want %q", got, encoded)
	}
}
