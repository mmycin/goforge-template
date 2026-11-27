package config

import (
	"time"

	"github.com/spf13/viper"
)

// HTTPConfig holds HTTP server configuration.
type HTTPConfig struct {
	RateLimitPerMinute int
	CORSAllowedOrigins string
	TrustedProxies     string

	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration

	// TLS configuration
	TLSEnabled  bool
	TLSCertFile string
	TLSKeyFile  string
}

func loadHTTPConfig() (HTTPConfig, error) {
	return HTTPConfig{
		RateLimitPerMinute: viper.GetInt("RATE_LIMIT_PER_MINUTE"),
		CORSAllowedOrigins: viper.GetString("CORS_ALLOWED_ORIGINS"),
		TrustedProxies:     viper.GetString("TRUSTED_PROXIES"),

		ReadHeaderTimeout: viper.GetDuration("HTTP_READ_HEADER_TIMEOUT"),
		ReadTimeout:       viper.GetDuration("HTTP_READ_TIMEOUT"),
		WriteTimeout:      viper.GetDuration("HTTP_WRITE_TIMEOUT"),
		IdleTimeout:       viper.GetDuration("HTTP_IDLE_TIMEOUT"),

		TLSEnabled:  viper.GetBool("TLS_ENABLED"),
		TLSCertFile: viper.GetString("TLS_CERT_FILE"),
		TLSKeyFile:  viper.GetString("TLS_KEY_FILE"),
	}, nil
}
