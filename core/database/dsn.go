package database

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/mmycin/goforge/core/config"
)

// buildDSN returns the driver name and properly escaped DSN string for the given config.
// The driver name comes directly from cfg.Connection — no silent fallback.
// If cfg.Connection is blank, the caller gets an empty driver name which
// Connect will reject with a clear error.
func buildDSN(cfg config.DBConfig) (driver, dsn string) {
	driver = cfg.Connection
	name := cfg.Name

	switch driver {
	case "mysql":
		addr := cfg.Host
		if cfg.Port > 0 {
			addr = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
		}
		mc := mysqldriver.NewConfig()
		mc.User = cfg.Username
		mc.Passwd = cfg.Password
		mc.Net = "tcp"
		mc.Addr = addr
		mc.DBName = name
		mc.ParseTime = true
		mc.Loc = time.Local
		mc.Params = map[string]string{"charset": "utf8mb4"}
		dsn = mc.FormatDSN()

	case "postgres":
		host := cfg.Host
		if cfg.Port > 0 {
			host = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
		}
		sslMode := strings.TrimSpace(cfg.SSLMode)
		if sslMode == "" {
			sslMode = "disable"
		}
		q := url.Values{}
		q.Set("sslmode", sslMode)
		u := url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword(cfg.Username, cfg.Password),
			Host:     host,
			Path:     name,
			RawQuery: q.Encode(),
		}
		dsn = u.String()

	case "sqlite":
		dsn = name
		if name != "" && name != ":memory:" && !strings.Contains(name, "?") && !strings.HasPrefix(name, "file:") {
			dsn = name + "?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on"
		}

	case "sqlserver":
		host := cfg.Host
		if cfg.Port > 0 {
			host = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
		}
		q := url.Values{}
		q.Set("database", name)
		u := url.URL{
			Scheme:   "sqlserver",
			User:     url.UserPassword(cfg.Username, cfg.Password),
			Host:     host,
			RawQuery: q.Encode(),
		}
		dsn = u.String()
	}

	return driver, dsn
}
