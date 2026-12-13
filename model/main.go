package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/env"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
)

var DB *gorm.DB
var LOG_DB *gorm.DB

func CreateRootAccountIfNeed() error {
	var user User
	if err := DB.First(&user).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		logger.SysLog("no user exists, creating the initial root account (username: root)")
		hashedPassword, err := common.Password2Hash("123456")
		if err != nil {
			return err
		}
		rootUser := User{
			Username:    "root",
			Password:    hashedPassword,
			Role:        RoleRootUser,
			Status:      UserStatusEnabled,
			DisplayName: "Root User",
			Balance:     money.Amount(1_000_000_000 * money.Scale),
		}
		return credentialDB(DB).Transaction(func(tx *gorm.DB) error {
			// The startup caller logs returned errors; database errors may reveal credentials.
			if err := tx.Create(&rootUser).Error; err != nil {
				return errors.New("could not create the initial root account")
			}
			// Seed only during initial root creation, so restarting does not restore revoked tokens.
			if value := config.InitialRootAccessToken; value != "" {
				logger.SysLog("creating initial root system access token as requested")
				if _, err := createSystemToken(tx, rootUser.Id, value); err != nil {
					return errors.New("could not create the system token configured by INITIAL_ROOT_ACCESS_TOKEN")
				}
			}
			if value := config.InitialRootToken; value != "" {
				logger.SysLog("creating initial root relay token as requested")
				now := helper.GetTimestamp()
				token := Token{
					UserId:         rootUser.Id,
					Key:            value,
					Status:         TokenStatusEnabled,
					Name:           "Initial Root Token",
					CreatedTime:    now,
					AccessedTime:   now,
					ExpiredTime:    -1,
					UnlimitedQuota: true,
				}
				if err := tx.Create(&token).Error; err != nil {
					return errors.New("could not create the relay token configured by INITIAL_ROOT_TOKEN")
				}
			}
			return nil
		})
	}
	return nil
}

func chooseDB(envName string, existingOnly bool) (*gorm.DB, error) {
	dsn := os.Getenv(envName)

	switch {
	case strings.HasPrefix(dsn, "postgres://"):
		return openPostgreSQL(dsn)
	case dsn != "":
		return openMySQL(dsn)
	default:
		return openSQLite(existingOnly)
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

func openSQLite(existingOnly bool) (*gorm.DB, error) {
	logger.SysLog("SQL_DSN not set, using SQLite as database")
	dsn := fmt.Sprintf("%s?_busy_timeout=%d", common.SQLitePath, common.SQLiteBusyTimeout)
	if existingOnly {
		var err error
		dsn, err = existingSQLiteDSN(common.SQLitePath)
		if err != nil {
			return nil, err
		}
	}
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
}

func existingSQLiteDSN(path string) (string, error) {
	// SQLITE_PATH is a filename. Do not honor connection options that can
	// create a database or change its journal/schema at connect time.
	if path == "" || path == ":memory:" || strings.ContainsAny(path, "?\x00") {
		return "", errors.New("checked startup requires an existing SQLite filename without connection options")
	}
	var uri *url.URL
	if strings.HasPrefix(path, "file:") {
		var err error
		uri, err = url.Parse(path)
		if err != nil {
			return "", err
		}
		name := uri.Path
		if uri.Opaque != "" {
			name, err = url.PathUnescape(uri.Opaque)
			if err != nil {
				return "", err
			}
		}
		if name == "" || name == ":memory:" || strings.ContainsRune(name, 0) {
			return "", errors.New("checked startup requires an existing SQLite filename")
		}
		uri.Fragment = ""
	} else {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		absolute = filepath.ToSlash(absolute)
		if !strings.HasPrefix(absolute, "/") {
			absolute = "/" + absolute // Windows drive path in a file URI
		}
		uri = &url.URL{Scheme: "file", Path: absolute}
	}
	uri.RawQuery = url.Values{"mode": {"rw"}, "_busy_timeout": {strconv.Itoa(common.SQLiteBusyTimeout)}}.Encode()
	return uri.String(), nil
}

func openDatabasePair(existingOnly bool) (primary, logs *gorm.DB, err error) {
	primary, err = chooseDB("SQL_DSN", existingOnly)
	if err != nil {
		return nil, nil, fmt.Errorf("open main database: %w", err)
	}
	logs = primary
	if os.Getenv("LOG_SQL_DSN") != "" {
		logs, err = chooseDB("LOG_SQL_DSN", existingOnly)
		if err != nil {
			_ = closeDB(primary)
			return nil, nil, fmt.Errorf("open log database: %w", err)
		}
	}
	setDBConns(primary)
	if logs != primary {
		setDBConns(logs)
	}
	return primary, logs, nil
}

func useDatabases(primary, logs *gorm.DB) {
	DB, LOG_DB = primary, logs
	common.UsingPostgreSQL = primary.Dialector.Name() == "postgres"
	common.UsingMySQL = primary.Dialector.Name() == "mysql"
	common.UsingSQLite = primary.Dialector.Name() == "sqlite"
}

func InitDatabases() error {
	primary, logs, err := openDatabasePair(false)
	if err != nil {
		return err
	}
	useDatabases(primary, logs)
	return initDatabaseSchemas()
}

// OpenExistingDatabases checks a candidate or recovery boot without running
// migrations or seeding users. SQLite opens in mode=rw (no creation); the same
// connections can be used for writes only once the launcher admits this app.
func OpenExistingDatabases(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	primary, logs, err := openDatabasePair(true)
	if err != nil {
		return err
	}
	if err := checkExistingSchemas(ctx, primary, logs); err != nil {
		_ = closeDatabasePair(primary, logs)
		return err
	}
	useDatabases(primary, logs)
	return nil
}

var (
	credentialSchema = []any{&User{}, &OAuthAttempt{}}
	logSchema        = []any{&Log{}, &AuditLog{}}
	mainSchema       = append([]any{&Channel{}, &ModelGroup{}, &Token{}, &SystemToken{},
		&RelayCharge{}, &Option{}, &Redemption{}, &Ability{}}, logSchema...)
)

func checkExistingSchemas(ctx context.Context, primary, logs *gorm.DB) error {
	if err := checkDatabaseSchema(ctx, primary, credentialSchema, mainSchema); err != nil {
		return fmt.Errorf("main database schema is incompatible with this version: %w", err)
	}
	if logs != primary {
		if err := checkDatabaseSchema(ctx, logs, logSchema); err != nil {
			return fmt.Errorf("log database schema is incompatible with this version: %w", err)
		}
	}
	return nil
}

func checkDatabaseSchema(ctx context.Context, db *gorm.DB, schemas ...[]any) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, schema := range schemas {
			for _, item := range schema {
				if err := checkModelColumns(tx, item); err != nil {
					return err
				}
			}
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
}

func checkModelColumns(tx *gorm.DB, item any) error {
	stmt := &gorm.Statement{DB: tx}
	if err := stmt.Parse(item); err != nil {
		return err
	}
	// Use the same names/search path as normal queries. Qualifying each
	// column prevents SQLite treating an unknown quoted name as a string.
	table := stmt.Schema.Table
	columns := make([]string, 0, len(stmt.Schema.DBNames))
	for _, name := range stmt.Schema.DBNames {
		columns = append(columns, stmt.Quote(clause.Column{Table: table, Name: name}))
	}
	rows, err := tx.Raw("SELECT " + strings.Join(columns, ", ") + " FROM " + stmt.Quote(table) + " WHERE 1 = 0").Rows()
	if err != nil {
		return fmt.Errorf("%s: %w", table, err)
	}
	// Execute the query even on drivers that only prepare it until Next.
	rows.Next()
	return errors.Join(rows.Err(), rows.Close())
}

func initDatabaseSchemas() error {
	if !config.IsMasterNode {
		// Resolve the table as relay queries do, including PostgreSQL's search path.
		var probe int
		if err := DB.Raw("SELECT 1 FROM relay_charges WHERE 1 = 0").Scan(&probe).Error; err != nil {
			return fmt.Errorf("main database: relay_charges table is unavailable; start a master node first to create the schema: %w", err)
		}
		return nil
	}
	if err := credentialDB(DB).AutoMigrate(credentialSchema...); err != nil {
		// Unique index errors can include the underlying identity values.
		return errors.New("could not create user and OAuth schema")
	}
	if err := DB.AutoMigrate(mainSchema...); err != nil {
		return fmt.Errorf("create main schema: %w", err)
	}
	if LOG_DB != DB {
		if err := LOG_DB.AutoMigrate(logSchema...); err != nil {
			return fmt.Errorf("create log schema: %w", err)
		}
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
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func closeDatabasePair(primary, logs *gorm.DB) error {
	if logs != primary {
		return errors.Join(closeDB(logs), closeDB(primary))
	}
	return closeDB(primary)
}

func CloseDB() error {
	return closeDatabasePair(DB, LOG_DB)
}
