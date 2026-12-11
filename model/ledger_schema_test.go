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
	if DB.Migrator().HasColumn("users", "balance") || DB.Migrator().HasTable("tokens") ||
		DB.Migrator().HasTable("relay_charges") {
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
	if !DB.Migrator().HasTable("relay_charges") {
		t.Fatal("fresh amount schema is missing relay_charges")
	}
	if err := CreateRootAccountIfNeed(); err != nil {
		t.Fatal(err)
	}
	var user User
	if err := DB.First(&user).Error; err != nil || user.Role != RoleRootUser || user.Balance.String() != "1000000000" {
		t.Fatalf("unexpected fresh root role %d and balance %s: %v", user.Role, user.Balance, err)
	}
}

func TestAmountLedgerMigratesExistingDatabase(t *testing.T) {
	useSQLiteLedger(t, filepath.Join(t.TempDir(), "existing.sqlite"))
	if err := InitDatabases(); err != nil {
		t.Fatal(err)
	}
	// Start with the full amount schema as it was before durable holds.
	if err := DB.Exec("DROP TABLE relay_charges").Error; err != nil {
		t.Fatal(err)
	}
	user := User{Username: "amount-fixture", Password: "fixture", Balance: 123, SpentAmount: 45}
	if err := DB.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token := Token{UserId: user.Id, Key: "fixture", RemainingAmount: 67, SpentAmount: 8}
	if err := DB.Create(&token).Error; err != nil {
		t.Fatal(err)
	}

	config.IsMasterNode = false
	if err := initDatabaseSchemas(); err == nil || !strings.Contains(err.Error(), "run a master node to migrate") {
		t.Fatalf("non-master schema initialization = %v; want an actionable migration error", err)
	}
	if DB.Migrator().HasTable("relay_charges") {
		t.Fatal("non-master startup migrated relay_charges")
	}

	config.IsMasterNode = true
	if err := initDatabaseSchemas(); err != nil {
		t.Fatal(err)
	}
	config.IsMasterNode = false
	if err := initDatabaseSchemas(); err != nil {
		t.Fatalf("non-master startup after master migration: %v", err)
	}
	var storedUser User
	if err := DB.First(&storedUser, user.Id).Error; err != nil || storedUser.Balance != user.Balance || storedUser.SpentAmount != user.SpentAmount {
		t.Fatalf("existing user amounts after migration = %s/%s, %v", storedUser.Balance, storedUser.SpentAmount, err)
	}
	var storedToken Token
	if err := DB.First(&storedToken, token.Id).Error; err != nil || storedToken.RemainingAmount != token.RemainingAmount || storedToken.SpentAmount != token.SpentAmount {
		t.Fatalf("existing token amounts after migration = %s/%s, %v", storedToken.RemainingAmount, storedToken.SpentAmount, err)
	}
}

func TestAmountLedgerKeepsRelayChargesOutOfSeparateLogDatabase(t *testing.T) {
	dir := t.TempDir()
	useSQLiteLedger(t, filepath.Join(dir, "main.sqlite"))
	mainDB, err := openSQLite()
	if err != nil {
		t.Fatal(err)
	}
	DB, LOG_DB = mainDB, mainDB
	logDB, err := gorm.Open(sqlite.Open(filepath.Join(dir, "logs.sqlite")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	LOG_DB = logDB

	if err := initDatabaseSchemas(); err != nil {
		t.Fatal(err)
	}
	if !DB.Migrator().HasTable("relay_charges") || LOG_DB.Migrator().HasTable("relay_charges") {
		t.Fatal("relay_charges must be created in the main database only")
	}
	if !LOG_DB.Migrator().HasTable(&Log{}) || !LOG_DB.Migrator().HasTable(&AuditLog{}) {
		t.Fatal("separate log database is missing its log schema")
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
