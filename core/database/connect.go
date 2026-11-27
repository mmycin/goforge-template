package database

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/mmycin/goforge/core/config"
)

// Connect opens a database connection from the given config, configures the
// connection pool, verifies connectivity with a ping, and returns *Database.
//
// The driver is selected from cfg.Connection. The matching driver file in
// core/database/drivers/ must be present — its init() registers the factory.
// If the driver file was deleted (e.g. by the CLI during project setup),
// Connect returns a descriptive error rather than panicking.
func Connect(cfg config.DBConfig) (*Database, error) {
	driver, dsn := buildDSN(cfg)

	factory, ok := drivers[driver]
	if !ok {
		return nil, fmt.Errorf(
			"database: no driver registered for %q — "+
				"check that core/database/drivers/%s.go exists and is compiled in",
			driver, driver,
		)
	}

	gormDB, err := gorm.Open(factory(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("database: open %s connection: %w", driver, err)
	}

	sqlDB, err := gormDB.DB()
	if err != nil {
		return nil, fmt.Errorf("database: obtain sql pool for %s: %w", driver, err)
	}

	if cfg.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}

	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("database: ping %s: %w", driver, err)
	}

	return NewDatabase(gormDB), nil
}
