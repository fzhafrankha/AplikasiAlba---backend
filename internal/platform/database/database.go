// Package database sets up GORM/MySQL, runs migrations and propagates transactions through context.
package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	mysqldrv "github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/zhafran/trevora-backend/migrations"
)

// DSN converts a Railway-style mysql://user:pass@host:port/db URL into a go-sql-driver DSN.
// A value that is already in driver format is passed through with required params enforced.
func DSN(raw string) (string, error) {
	var cfg *mysqldrv.Config
	if strings.HasPrefix(raw, "mysql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("parse DATABASE_URL: %w", err)
		}
		cfg = mysqldrv.NewConfig()
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
		cfg.Net = "tcp"
		cfg.Addr = u.Host
		cfg.DBName = strings.TrimPrefix(u.Path, "/")
		for k, v := range u.Query() {
			if cfg.Params == nil {
				cfg.Params = map[string]string{}
			}
			cfg.Params[k] = v[0]
		}
	} else {
		var err error
		if cfg, err = mysqldrv.ParseDSN(raw); err != nil {
			return "", fmt.Errorf("parse DATABASE_URL: %w", err)
		}
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.MultiStatements = false
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["charset"] = "utf8mb4"
	cfg.Params["time_zone"] = "'+00:00'"
	cfg.Collation = "utf8mb4_unicode_ci"
	cfg.Timeout = 10 * time.Second
	cfg.ReadTimeout = 30 * time.Second
	cfg.WriteTimeout = 30 * time.Second
	return cfg.FormatDSN(), nil
}

func Open(rawURL string, log *slog.Logger) (*gorm.DB, error) {
	dsn, err := DSN(rawURL)
	if err != nil {
		return nil, err
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger:                 gormlogger.Discard,
		NowFunc:                func() time.Time { return time.Now().UTC() },
		SkipDefaultTransaction: true,
		TranslateError:         true,
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}
	log.Info("database connected")
	return db, nil
}

func newMigrator(rawURL string) (*migrate.Migrate, error) {
	dsn, err := DSN(rawURL)
	if err != nil {
		return nil, err
	}
	// golang-migrate needs multi statements to run whole files.
	cfg, _ := mysqldrv.ParseDSN(dsn)
	cfg.MultiStatements = true
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return nil, err
	}
	drv, err := (&migratemysql.Mysql{}).Open("mysql://" + cfg.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open migrate driver: %w", err)
	}
	return migrate.NewWithInstance("iofs", src, "mysql", drv)
}

// Migrate applies all pending up migrations.
func Migrate(rawURL string, log *slog.Logger) error {
	m, err := newMigrator(rawURL)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	v, dirty, _ := m.Version()
	log.Info("migrations applied", "version", v, "dirty", dirty)
	return nil
}

// MigrateDown rolls back n migrations. Only used manually through cmd/migrate.
func MigrateDown(rawURL string, n int) error {
	m, err := newMigrator(rawURL)
	if err != nil {
		return err
	}
	defer m.Close()
	return m.Steps(-n)
}

func MigrateVersion(rawURL string) (uint, bool, error) {
	m, err := newMigrator(rawURL)
	if err != nil {
		return 0, false, err
	}
	defer m.Close()
	return m.Version()
}

type txKey struct{}

// Conn returns the transaction stored in ctx, or db bound to ctx when there is none. Every
// repository uses this so services in different modules can share one transaction.
func Conn(ctx context.Context, db *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx
	}
	return db.WithContext(ctx)
}

// InTx runs fn inside a transaction. Nested calls reuse the outer transaction.
func InTx(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return fn(ctx)
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

func IsNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }

func IsDuplicate(err error) bool { return errors.Is(err, gorm.ErrDuplicatedKey) }
