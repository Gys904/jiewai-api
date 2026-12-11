package model

import (
	"path/filepath"
	"testing"

	"jiewai-api/common/config"
	billingratio "jiewai-api/relay/billing/ratio"
)

const (
	defaultGroupRatioFixture = `{"default":1}`
	validGroupRatioFixture   = ` { "paid": 2.5, "default": 0 } `
	validGroupRatioJSON      = `{"default":0,"paid":2.5}`
)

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

func useGroupRatioOptionDB(t *testing.T) {
	t.Helper()
	db := openLedgerTestDB(t, filepath.ToSlash(filepath.Join(t.TempDir(), "options.sqlite")))
	previousDB, previousRatios := DB, billingratio.GroupRatio2JSONString()
	modelPricesMu.RLock()
	previousPrices := modelPrices
	modelPricesMu.RUnlock()
	config.OptionMapRWMutex.Lock()
	previousOptions := config.OptionMap
	config.OptionMap = nil
	config.OptionMapRWMutex.Unlock()
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		config.OptionMapRWMutex.Lock()
		config.OptionMap = previousOptions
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
