package database

import (
	"strings"
	"testing"

	"github.com/mmycin/goforge/core/config"
)

func TestBuildDSN_EscapesSpecialCharacters(t *testing.T) {
	cfg := config.DBConfig{
		Host:     "db.internal",
		Port:     5432,
		Username: "app_user",
		Password: "p@ss:w/o?rd#1",
		Name:     "goforge",
		SSLMode:  "require",
	}

	cfg.Connection = "postgres"
	drv, dsn := buildDSN(cfg)
	if drv != "postgres" {
		t.Fatalf("expected postgres, got %q", drv)
	}
	if !strings.Contains(dsn, "p%40ss%3Aw%2Fo%3Frd%231") {
		t.Fatalf("expected URL-escaped password in postgres DSN, got %q", dsn)
	}
	if !strings.Contains(dsn, "sslmode=require") {
		t.Fatalf("expected sslmode=require in postgres DSN, got %q", dsn)
	}

	cfg.Connection = "mysql"
	cfg.Port = 3306
	_, mysqlDSN := buildDSN(cfg)
	if !strings.Contains(mysqlDSN, "app_user:p@ss:w/o?rd#1@tcp(db.internal:3306)/goforge") {
		t.Fatalf("unexpected mysql DSN: %q", mysqlDSN)
	}

	cfg.Connection = "sqlserver"
	cfg.Port = 1433
	_, mssqlDSN := buildDSN(cfg)
	if !strings.Contains(mssqlDSN, "p%40ss%3Aw%2Fo%3Frd%231") || !strings.Contains(mssqlDSN, "database=goforge") {
		t.Fatalf("unexpected sqlserver DSN: %q", mssqlDSN)
	}

	cfg.Connection = "sqlite"
	cfg.Name = "forge.db"
	_, sqliteDSN := buildDSN(cfg)
	if !strings.Contains(sqliteDSN, "_busy_timeout=5000") {
		t.Fatalf("expected sqlite busy_timeout pragma, got %q", sqliteDSN)
	}
}
