package model

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/config"
)

func TestAmountLedgerInitializesFreshDatabase(t *testing.T) {
	useSQLiteLedger(t, filepath.Join(t.TempDir(), "fresh.sqlite"))
	if err := InitDatabases(); err != nil {
		t.Fatal(err)
	}
	if !DB.Migrator().HasColumn(&User{}, "balance") || !DB.Migrator().HasColumn(&Token{}, "remaining_amount") ||
		!DB.Migrator().HasColumn(&Log{}, "amount") || DB.Migrator().HasColumn(&User{}, "quota") ||
		DB.Migrator().HasColumn(&User{}, "access_token") || DB.Migrator().HasColumn(&Channel{}, "other") ||
		DB.Migrator().HasColumn(&Channel{}, "system_prompt") {
		t.Fatal("fresh schema does not use amounts exclusively")
	}
	if !DB.Migrator().HasTable("relay_charges") {
		t.Fatal("fresh amount schema is missing relay_charges")
	}
	if !DB.Migrator().HasTable(&OAuthAttempt{}) || !DB.Migrator().HasIndex(&OAuthAttempt{}, "idx_oauth_attempts_expires_at") ||
		!DB.Migrator().HasIndex(&User{}, "ux_users_github_id") || !DB.Migrator().HasIndex(&User{}, "ux_users_google_id") {
		t.Fatal("fresh main database is missing OAuth schema")
	}
	for _, column := range []string{"wechat_id", "lark_id", "oidc_id"} {
		if DB.Migrator().HasColumn(&User{}, column) {
			t.Fatalf("fresh user schema has obsolete column %s", column)
		}
	}
	if err := CreateRootAccountIfNeed(); err != nil {
		t.Fatal(err)
	}
	var user User
	if err := DB.First(&user).Error; err != nil || user.Role != RoleRootUser || user.Balance.String() != "1000000000" {
		t.Fatalf("unexpected fresh root role %d and balance %s: %v", user.Role, user.Balance, err)
	}
}

func TestAmountLedgerRequiresMasterToInitializeDatabase(t *testing.T) {
	useSQLiteLedger(t, filepath.Join(t.TempDir(), "fresh.sqlite"))
	config.IsMasterNode = false
	if err := InitDatabases(); err == nil || !strings.Contains(err.Error(), "start a master node first") {
		t.Fatalf("non-master startup on an empty database = %v", err)
	}
	if DB.Migrator().HasTable(&RelayCharge{}) {
		t.Fatal("non-master startup created relay_charges")
	}

	config.IsMasterNode = true
	if err := initDatabaseSchemas(); err != nil {
		t.Fatal(err)
	}
	config.IsMasterNode = false
	if err := initDatabaseSchemas(); err != nil {
		t.Fatalf("non-master startup after master initialization: %v", err)
	}
}

func TestAmountLedgerKeepsRelayChargesOutOfSeparateLogDatabase(t *testing.T) {
	dir := t.TempDir()
	useSQLiteLedger(t, filepath.Join(dir, "main.sqlite"))
	mainDB, err := openSQLite(false)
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
	if !DB.Migrator().HasTable(&OAuthAttempt{}) || LOG_DB.Migrator().HasTable(&OAuthAttempt{}) {
		t.Fatal("oauth_attempts must be created in the main database only")
	}
	if !LOG_DB.Migrator().HasTable(&Log{}) || !LOG_DB.Migrator().HasTable(&AuditLog{}) {
		t.Fatal("separate log database is missing its log schema")
	}
	if err := checkExistingSchemas(context.Background(), DB, LOG_DB); err != nil {
		t.Fatalf("checked startup rejected complete log schema: %v", err)
	}
	if err := LOG_DB.Exec("DROP TABLE audit_logs").Error; err != nil {
		t.Fatal(err)
	}
	if err := checkExistingSchemas(context.Background(), DB, LOG_DB); err == nil ||
		!strings.Contains(err.Error(), "log database") || !strings.Contains(err.Error(), "audit_logs") {
		t.Fatalf("checked startup with missing audit log table: %v", err)
	}
	if LOG_DB.Migrator().HasTable(&AuditLog{}) {
		t.Fatal("checked startup recreated the missing audit log table")
	}
}

func TestOpenExistingDatabasesDoesNotCreateSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	useSQLiteLedger(t, path)
	if err := OpenExistingDatabases(context.Background()); err == nil || !strings.Contains(err.Error(), "open main database") {
		t.Fatalf("checked startup with missing SQLite file: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("checked startup changed missing SQLite file: %v", err)
	}
}

func TestOpenExistingDatabasesValidatesSQLiteWithoutChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger #100%.sqlite")
	useSQLiteLedger(t, path)
	if err := InitDatabases(); err != nil {
		t.Fatal(err)
	}
	if err := DB.Create(&Option{Key: "test", Value: "unchanged"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := CloseDB(); err != nil {
		t.Fatal(err)
	}
	DB, LOG_DB = nil, nil
	before := sqliteTestFile(t, path)
	if err := OpenExistingDatabases(context.Background()); err != nil {
		t.Fatalf("checked startup rejected complete SQLite schema: %v", err)
	}
	var users int64
	if err := DB.Model(&User{}).Count(&users).Error; err != nil || users != 0 {
		t.Fatalf("checked startup seeded users or could not read the DB: count=%d, err=%v", users, err)
	}
	if err := CloseDB(); err != nil {
		t.Fatal(err)
	}
	DB, LOG_DB = nil, nil
	if after := sqliteTestFile(t, path); !bytes.Equal(before, after) {
		t.Fatal("checked startup modified the SQLite database")
	}
}

func TestOpenExistingDatabasesRejectsMissingSQLiteColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "incomplete.sqlite")
	useSQLiteLedger(t, path)
	incomplete, err := openSQLite(false)
	if err != nil {
		t.Fatal(err)
	}
	err = incomplete.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error
	closeErr := closeDB(incomplete)
	if err != nil || closeErr != nil {
		t.Fatalf("could not create incomplete SQLite fixture: %v, %v", err, closeErr)
	}
	before := sqliteTestFile(t, path)
	if err := OpenExistingDatabases(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "main database schema") || !strings.Contains(err.Error(), "users") {
		t.Fatalf("checked startup with incomplete users table: %v", err)
	}
	if after := sqliteTestFile(t, path); !bytes.Equal(before, after) {
		t.Fatal("checked startup tried to migrate the incomplete SQLite database")
	}
}

func sqliteTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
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
