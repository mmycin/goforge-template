package unit_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/core/database"
	_ "github.com/mmycin/goforge/core/database/drivers"
	"github.com/mmycin/goforge/core/validator"
)

func TestConfig_LoadWithoutDotEnvUsesEnvVarsAndDefaults(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	t.Setenv("APP_NAME", "env-only-app")
	t.Setenv("APP_KEY", "secret-key")
	t.Setenv("DB_CONNECTION", "sqlite")
	t.Setenv("DB_NAME", filepath.Join(tmpDir, "test.db"))

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() failed without .env: %v", err)
	}
	if cfg.App.Name != "env-only-app" {
		t.Fatalf("expected APP_NAME from env, got %q", cfg.App.Name)
	}
	if cfg.App.Port != 3000 {
		t.Fatalf("expected default APP_PORT 3000, got %d", cfg.App.Port)
	}
}

func TestConfig_ValidateAndValidateForServe(t *testing.T) {
	valid := &config.AllConfig{
		App: config.AppConfig{Port: 3000, Key: "k"},
		DB:  config.DBConfig{Connection: "sqlite"},
	}
	if err := valid.ValidateForServe(); err != nil {
		t.Fatalf("expected valid config, got: %v", err)
	}

	cases := []struct {
		name  string
		cfg   *config.AllConfig
		serve bool
	}{
		{"bad port", &config.AllConfig{App: config.AppConfig{Port: 70000}}, false},
		{"tls missing cert", &config.AllConfig{HTTP: config.HTTPConfig{TLSEnabled: true}}, false},
		{"grpc tls missing key", &config.AllConfig{GRPC: config.GRPCConfig{TLSEnabled: true, TLSCertFile: "c.pem"}}, false},
		{"unsupported db", &config.AllConfig{DB: config.DBConfig{Connection: "oracle"}}, false},
		{"missing app key on serve", &config.AllConfig{App: config.AppConfig{Port: 3000}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.serve {
				err = tc.cfg.ValidateForServe()
			} else {
				err = tc.cfg.Validate()
			}
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestValidator_StripsJSONTagOptionsAndFallsBack(t *testing.T) {
	type sampleReq struct {
		Email    string `json:"email,omitempty" validate:"required,email"`
		Untagged string `validate:"required"`
	}

	appErr := validator.Validate(sampleReq{})
	if appErr == nil {
		t.Fatal("expected validation error")
	}

	fields, ok := appErr.Details.([]validator.FieldError)
	if !ok {
		t.Fatalf("expected []validator.FieldError, got %T", appErr.Details)
	}
	if len(fields) != 2 {
		t.Fatalf("expected 2 field errors, got %d", len(fields))
	}
	if fields[0].Field != "email" {
		t.Fatalf("expected stripped json tag 'email', got %q", fields[0].Field)
	}
	if fields[1].Field != "Untagged" {
		t.Fatalf("expected fallback field name 'Untagged', got %q", fields[1].Field)
	}
}

func TestDatabase_ConnectAndPingSQLite(t *testing.T) {
	db, err := database.Connect(config.DBConfig{
		Connection:      "sqlite",
		Name:            filepath.Join(t.TempDir(), "unit.db"),
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
	})
	if err != nil {
		t.Fatalf("database.Connect failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	if err := db.Ping(context.Background()); err != nil {
		t.Fatalf("db.Ping failed: %v", err)
	}
}
