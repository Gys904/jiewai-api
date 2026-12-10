package model

import (
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/config"
)

func TestAmountLedgerRejectsOldDatabaseWithoutCreatingBalanceColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, quota BIGINT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := legacy.Exec("INSERT INTO users (id, quota) VALUES (1, 500000)").Error; err != nil {
		t.Fatal(err)
	}
	if err := closeDB(legacy); err != nil {
		t.Fatal(err)
	}
	useSQLiteLedger(t, path)
	if err := InitDatabases(); err == nil || !strings.Contains(err.Error(), "users.quota") {
		t.Fatalf("InitDatabases = %v; want legacy ledger rejection", err)
	}
	if DB.Migrator().HasColumn("users", "balance") || DB.Migrator().HasTable("tokens") {
		t.Fatal("startup created new amount schema in the legacy database")
	}
	var quota int64
	if err := DB.Raw("SELECT quota FROM users WHERE id = 1").Scan(&quota).Error; err != nil || quota != 500000 {
		t.Fatalf("legacy quota = %d, %v", quota, err)
	}
}

func TestAmountLedgerInitializesFreshDatabase(t *testing.T) {
	useSQLiteLedger(t, filepath.Join(t.TempDir(), "fresh.sqlite"))
	if err := InitDatabases(); err != nil {
		t.Fatal(err)
	}
	if !DB.Migrator().HasColumn(&User{}, "balance") || !DB.Migrator().HasColumn(&Token{}, "remaining_amount") ||
		!DB.Migrator().HasColumn(&Log{}, "amount") || DB.Migrator().HasColumn("users", "quota") {
		t.Fatal("fresh schema does not use amounts exclusively")
	}
	if err := CreateRootAccountIfNeed(); err != nil {
		t.Fatal(err)
	}
	var user User
	if err := DB.First(&user).Error; err != nil || user.Role != RoleRootUser || user.Balance.String() != "1000000000" {
		t.Fatalf("unexpected fresh root role %d and balance %s: %v", user.Role, user.Balance, err)
	}
}

func useSQLiteLedger(t *testing.T, path string) {
	t.Helper()
	oldDB, oldLog := DB, LOG_DB
	oldPath, oldMaster := common.SQLitePath, config.IsMasterNode
	oldSQLite, oldMySQL, oldPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	oldRootToken, oldRootAccess := config.InitialRootToken, config.InitialRootAccessToken
	t.Setenv("SQL_DSN", "")
	t.Setenv("LOG_SQL_DSN", "")
	common.SQLitePath, config.IsMasterNode = path, true
	config.InitialRootToken, config.InitialRootAccessToken = "", ""
	t.Cleanup(func() {
		if DB != nil && DB != oldDB {
			_ = CloseDB()
		}
		DB, LOG_DB = oldDB, oldLog
		common.SQLitePath, config.IsMasterNode = oldPath, oldMaster
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = oldSQLite, oldMySQL, oldPostgres
		config.InitialRootToken, config.InitialRootAccessToken = oldRootToken, oldRootAccess
	})
}
