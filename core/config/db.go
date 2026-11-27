package config

import (
	"time"

	"github.com/spf13/viper"
)

// DBConfig holds database configuration.
type DBConfig struct {
	Connection      string
	Name            string
	DevName         string
	Host            string
	Port            int
	Username        string
	Password        string
	Migrator        string
	SSLMode         string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

func loadDBConfig() (DBConfig, error) {
	return DBConfig{
		Connection:      viper.GetString("DB_CONNECTION"),
		Name:            viper.GetString("DB_NAME"),
		DevName:         viper.GetString("DB_DEV_NAME"),
		Host:            viper.GetString("DB_HOST"),
		Port:            viper.GetInt("DB_PORT"),
		Username:        viper.GetString("DB_USERNAME"),
		Password:        viper.GetString("DB_PASSWORD"),
		Migrator:        viper.GetString("DB_MIGRATOR"),
		SSLMode:         viper.GetString("DB_SSL_MODE"),
		MaxOpenConns:    viper.GetInt("DB_MAX_OPEN_CONNS"),
		MaxIdleConns:    viper.GetInt("DB_MAX_IDLE_CONNS"),
		ConnMaxLifetime: viper.GetDuration("DB_CONN_MAX_LIFETIME"),
	}, nil
}
