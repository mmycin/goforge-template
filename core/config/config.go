package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/spf13/viper"
)

// AllConfig holds all configuration values.
type AllConfig struct {
	App     AppConfig
	DB      DBConfig
	GRPC    GRPCConfig
	HTTP    HTTPConfig
	Encrypt EncryptConfig
	Log     LogConfig
}

// Package-level config variables (preserved for backwards compatibility).
var (
	App     AppConfig
	DB      DBConfig
	GRPC    GRPCConfig
	HTTP    HTTPConfig
	Encrypt EncryptConfig
	Log     LogConfig
)

func setDefaults() {
	viper.SetDefault("APP_HOST", "127.0.0.1")
	viper.SetDefault("APP_PORT", 3000)

	viper.SetDefault("GRPC_HOST", "127.0.0.1")
	viper.SetDefault("GRPC_PORT", 50051)

	viper.SetDefault("DB_SSL_MODE", "disable")
	viper.SetDefault("DB_MAX_OPEN_CONNS", 25)
	viper.SetDefault("DB_MAX_IDLE_CONNS", 5)
	viper.SetDefault("DB_CONN_MAX_LIFETIME", "5m")

	viper.SetDefault("HTTP_READ_HEADER_TIMEOUT", "10s")
	viper.SetDefault("HTTP_READ_TIMEOUT", "30s")
	viper.SetDefault("HTTP_WRITE_TIMEOUT", "30s")
	viper.SetDefault("HTTP_IDLE_TIMEOUT", "120s")

	viper.SetDefault("LOG_LEVEL", "info")
}

// Load initializes and loads all configuration from .env (if present) and environment variables.
func Load() (*AllConfig, error) {
	setDefaults()

	viper.SetConfigFile(".env")
	viper.SetConfigType("env")
	viper.AutomaticEnv()

	if err := viper.ReadInConfig(); err != nil {
		var notFoundErr viper.ConfigFileNotFoundError
		if errors.Is(err, os.ErrNotExist) || errors.As(err, &notFoundErr) {
			log.Println("Warning: .env file not found, using defaults and environment variables")
		} else {
			return nil, fmt.Errorf("error reading config file: %w", err)
		}
	}

	var cfg AllConfig
	var err error
	if cfg.App, err = loadAppConfig(); err != nil {
		return nil, err
	}
	if cfg.DB, err = loadDBConfig(); err != nil {
		return nil, err
	}
	if cfg.GRPC, err = loadGRPCConfig(); err != nil {
		return nil, err
	}
	if cfg.HTTP, err = loadHTTPConfig(); err != nil {
		return nil, err
	}
	if cfg.Encrypt, err = loadEncryptConfig(); err != nil {
		return nil, err
	}
	if cfg.Log, err = loadLogConfig(); err != nil {
		return nil, err
	}

	// Set package-level variables for backwards compatibility.
	App = cfg.App
	DB = cfg.DB
	GRPC = cfg.GRPC
	HTTP = cfg.HTTP
	Encrypt = cfg.Encrypt
	Log = cfg.Log

	return &cfg, nil
}

// Validate checks structural configuration invariants (ports, TLS files, DB driver).
func (c *AllConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("config: configuration is nil")
	}
	if c.App.Port < 0 || c.App.Port > 65535 {
		return fmt.Errorf("config: APP_PORT %d must be between 0 and 65535", c.App.Port)
	}
	if c.GRPC.Port < 0 || c.GRPC.Port > 65535 {
		return fmt.Errorf("config: GRPC_PORT %d must be between 0 and 65535", c.GRPC.Port)
	}
	if c.HTTP.TLSEnabled {
		if strings.TrimSpace(c.HTTP.TLSCertFile) == "" || strings.TrimSpace(c.HTTP.TLSKeyFile) == "" {
			return fmt.Errorf("config: TLS_ENABLED is true but TLS_CERT_FILE and/or TLS_KEY_FILE are not set")
		}
	}
	if c.GRPC.TLSEnabled {
		if strings.TrimSpace(c.GRPC.TLSCertFile) == "" || strings.TrimSpace(c.GRPC.TLSKeyFile) == "" {
			return fmt.Errorf("config: GRPC_TLS_ENABLED is true but GRPC_TLS_CERT_FILE and/or GRPC_TLS_KEY_FILE are not set")
		}
	}
	if conn := strings.TrimSpace(c.DB.Connection); conn != "" {
		switch conn {
		case "sqlite", "postgres", "mysql", "sqlserver":
		default:
			return fmt.Errorf("config: unsupported DB_CONNECTION %q (expected sqlite, postgres, mysql, or sqlserver)", conn)
		}
	}
	return nil
}

// ValidateForServe validates structural config and requires APP_KEY for serving requests.
func (c *AllConfig) ValidateForServe() error {
	if err := c.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.App.Key) == "" {
		return fmt.Errorf("config: APP_KEY is empty — generate one with `goforge gen:key` or set APP_KEY in environment")
	}
	return nil
}
