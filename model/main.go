package model

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/env"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/common/random"
)

var DB *gorm.DB
var LOG_DB *gorm.DB

func CreateRootAccountIfNeed() error {
	var user User
	if err := DB.First(&user).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		logger.SysLog("no user exists, creating a root user for you: username is root, password is 123456")
		hashedPassword, err := common.Password2Hash("123456")
		if err != nil {
			return err
		}
		accessToken := random.GetUUID()
		if config.InitialRootAccessToken != "" {
			accessToken = config.InitialRootAccessToken
		}
		rootUser := User{
			Username:    "root",
			Password:    hashedPassword,
			Role:        RoleRootUser,
			Status:      UserStatusEnabled,
			DisplayName: "Root User",
			AccessToken: accessToken,
			Balance:     money.Amount(1_000_000_000 * money.Scale),
		}
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&rootUser).Error; err != nil {
				return err
			}
			if config.InitialRootToken == "" {
				return nil
			}
			logger.SysLog("creating initial root token as requested")
			token := Token{
				Id:             1,
				UserId:         rootUser.Id,
				Key:            config.InitialRootToken,
				Status:         TokenStatusEnabled,
				Name:           "Initial Root Token",
				CreatedTime:    helper.GetTimestamp(),
				AccessedTime:   helper.GetTimestamp(),
				ExpiredTime:    -1,
				UnlimitedQuota: true,
			}
			return tx.Create(&token).Error
		})
	}
	return nil
}

func chooseDB(envName string) (*gorm.DB, error) {
	dsn := os.Getenv(envName)

	switch {
	case strings.HasPrefix(dsn, "postgres://"):
		// Use PostgreSQL
		return openPostgreSQL(dsn)
	case dsn != "":
		// Use MySQL
		return openMySQL(dsn)
	default:
		// Use SQLite
		return openSQLite()
	}
}

func openPostgreSQL(dsn string) (*gorm.DB, error) {
	logger.SysLog("using PostgreSQL as database")
	return gorm.Open(postgres.New(postgres.Config{
		DSN:                  dsn,
		PreferSimpleProtocol: true, // disables implicit prepared statement usage
	}), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
}

func openMySQL(dsn string) (*gorm.DB, error) {
	logger.SysLog("using MySQL as database")
	return gorm.Open(mysql.Open(dsn), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
}

func openSQLite() (*gorm.DB, error) {
	logger.SysLog("SQL_DSN not set, using SQLite as database")
	dsn := fmt.Sprintf("%s?_busy_timeout=%d", common.SQLitePath, common.SQLiteBusyTimeout)
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
}

func InitDatabases() error {
	var err error
	DB, err = chooseDB("SQL_DSN")
	if err != nil {
		return fmt.Errorf("open main database: %w", err)
	}
	LOG_DB = DB
	if os.Getenv("LOG_SQL_DSN") != "" {
		LOG_DB, err = chooseDB("LOG_SQL_DSN")
		if err != nil {
			return fmt.Errorf("open log database: %w", err)
		}
	}
	common.UsingPostgreSQL = DB.Dialector.Name() == "postgres"
	common.UsingMySQL = DB.Dialector.Name() == "mysql"
	common.UsingSQLite = DB.Dialector.Name() == "sqlite"
	setDBConns(DB)
	if LOG_DB != DB {
		setDBConns(LOG_DB)
	}
	return initDatabaseSchemas()
}

func initDatabaseSchemas() error {
	// Do not add empty balance columns to a database whose authoritative
	// balances are still in quota points. No data migration is supported.
	if err := rejectLegacyLedger(DB, map[string]string{
		"users": "quota", "tokens": "remain_quota", "redemptions": "quota", "channels": "used_quota", "logs": "quota",
	}); err != nil {
		return fmt.Errorf("main database: %w", err)
	}
	if LOG_DB != DB {
		if err := rejectLegacyLedger(LOG_DB, map[string]string{"logs": "quota"}); err != nil {
			return fmt.Errorf("log database: %w", err)
		}
	}
	if !config.IsMasterNode {
		// Resolve the table as relay queries do, including PostgreSQL's search path.
		var probe int
		if err := DB.Raw("SELECT 1 FROM relay_charges WHERE 1 = 0").Scan(&probe).Error; err != nil {
			return fmt.Errorf("main database: relay_charges table is unavailable; run a master node to migrate the amount schema: %w", err)
		}
		return nil
	}
	if err := migrateDB(); err != nil {
		return fmt.Errorf("create main schema: %w", err)
	}
	if LOG_DB != DB {
		if err := LOG_DB.AutoMigrate(&Log{}, &AuditLog{}); err != nil {
			return fmt.Errorf("create log schema: %w", err)
		}
	}
	return nil
}

func rejectLegacyLedger(db *gorm.DB, legacyColumns map[string]string) error {
	if db.Dialector.Name() == "postgres" {
		// GORM's table discovery only checks CURRENT_SCHEMA(), whereas our table
		// names can resolve to a later schema in the search path.
		for table, column := range legacyColumns {
			var exists bool
			if err := db.Raw(`SELECT EXISTS (
				SELECT 1 FROM pg_catalog.pg_attribute
				WHERE attrelid = pg_catalog.to_regclass(?)
				  AND pg_catalog.lower(attname::text) = ?
				  AND attnum > 0 AND NOT attisdropped
			)`, table, column).Scan(&exists).Error; err != nil {
				return err
			}
			if exists {
				return legacyLedgerError(table, column)
			}
		}
		return nil
	}

	migrator := db.Migrator()
	tables, err := migrator.GetTables()
	if err != nil {
		return err
	}
	for _, table := range tables {
		legacy, check := legacyColumns[table]
		if !check {
			continue
		}
		columns, err := migrator.ColumnTypes(table)
		if err != nil {
			return err
		}
		for _, column := range columns {
			if strings.EqualFold(column.Name(), legacy) {
				return legacyLedgerError(table, legacy)
			}
		}
	}
	return nil
}

func legacyLedgerError(table, column string) error {
	return fmt.Errorf("legacy quota schema detected (%s.%s); configure a new database for the amount ledger", table, column)
}

func migrateDB() error {
	var err error
	if err = DB.AutoMigrate(&Channel{}, &ModelGroup{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Token{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&User{}, &SystemToken{}, &RelayCharge{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Option{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Redemption{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Ability{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Log{}, &AuditLog{}); err != nil {
		return err
	}
	if err = DB.AutoMigrate(&Channel{}); err != nil {
		return err
	}
	return nil
}

func setDBConns(db *gorm.DB) *sql.DB {
	if config.DebugSQLEnabled {
		db = db.Debug()
	}

	sqlDB, err := db.DB()
	if err != nil {
		logger.FatalLog("failed to connect database: " + err.Error())
		return nil
	}

	sqlDB.SetMaxIdleConns(env.Int("SQL_MAX_IDLE_CONNS", 100))
	sqlDB.SetMaxOpenConns(env.Int("SQL_MAX_OPEN_CONNS", 1000))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(env.Int("SQL_MAX_LIFETIME", 60)))
	return sqlDB
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}
