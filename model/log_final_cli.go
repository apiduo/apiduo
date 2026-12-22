package model

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// InitClickHouseLogMigrationCLI 只打开主库与 ClickHouse 日志库，不跑 MySQL 迁移、
// 不启动 HTTP 服务、日志写入器或后台任务，供 `log-migrate` 子命令使用。
func InitClickHouseLogMigrationCLI() error {
	if !isClickHouseDSN(os.Getenv("LOG_SQL_DSN")) {
		return errors.New("log-migrate requires LOG_SQL_DSN to point at ClickHouse")
	}
	db, dbType, err := chooseDB("SQL_DSN", false)
	if err != nil {
		return err
	}
	common.SetMainDatabaseType(dbType)
	initCol()
	DB = db
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

	dsn, err := withClickHouseMigrationReadTimeout(os.Getenv("LOG_SQL_DSN"))
	if err != nil {
		return err
	}
	if err := os.Setenv("LOG_SQL_DSN", dsn); err != nil {
		return err
	}
	logDB, logType, err := chooseDB("LOG_SQL_DSN", true)
	if err != nil {
		return err
	}
	if logType != common.DatabaseTypeClickHouse {
		return fmt.Errorf("log-migrate requires ClickHouse logs, got %s", logType)
	}
	common.SetLogDatabaseType(logType)
	initCol()
	LOG_DB = logDB
	logPool, err := LOG_DB.DB()
	if err != nil {
		return err
	}
	configureLogPool(logPool)
	return nil
}

// Bulk copy can exceed clickhouse-go's default 5m read timeout; the CLI raises it
// for its own process only. Per-query clickhouse-server limits stay untouched.
func withClickHouseMigrationReadTimeout(dsn string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse LOG_SQL_DSN for log-migrate: %w", err)
	}
	query := parsed.Query()
	query.Set("read_timeout", "4h")
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
