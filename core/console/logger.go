package console

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mmycin/goforge/core/config"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// initLogger initializes the global logger based on configuration.
//
//	LOG_TYPE   terminal | file | both   (default: terminal)
//	LOG_FORMAT log | json               (default: log)
//
// With LOG_FORMAT=log, terminal output is colorized when stdout is a TTY
// (disable with NO_COLOR=1, force with FORCE_COLOR=1) and file output is
// written as plain, uncolored text.
func initLogger() {
	logType := normalizeLogOption(config.Log.Type)
	format := normalizeLogOption(config.Log.Format)
	// zerolog emits JSON natively; "yaml" is not supported and falls back to JSON.
	structured := format == "json" || format == "yaml"

	var toTerminal, toFile bool
	switch logType {
	case "file":
		toFile = true
	case "both", "all":
		toTerminal, toFile = true, true
	default: // terminal | console | stdout | ""
		toTerminal = true
	}

	var writers []io.Writer

	if toFile {
		file, err := openLogFile(config.Log.Path)
		if err != nil {
			Warning("%v, falling back to terminal logging", err)
			toTerminal = true
		} else if structured {
			writers = append(writers, file)
		} else {
			writers = append(writers, newPrettyWriter(file, true))
		}
	}

	if toTerminal {
		if structured {
			writers = append(writers, os.Stdout)
		} else {
			writers = append(writers, newPrettyWriter(os.Stdout, !shouldColorize(os.Stdout)))
		}
	}

	var output io.Writer
	if len(writers) == 1 {
		output = writers[0]
	} else {
		output = zerolog.MultiLevelWriter(writers...)
	}

	// Set global logger
	log.Logger = zerolog.New(output).With().Timestamp().Logger()

	// Setup log level
	levelName := normalizeLogOption(config.Log.Level)
	if levelName == "" {
		levelName = "info"
	}
	level, err := zerolog.ParseLevel(levelName)
	if err != nil {
		Warning("invalid LOG_LEVEL '%s', defaulting to 'info'", config.Log.Level)
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)
	// log.Info().Msg("Logger initialized")
}

// openLogFile opens (creating if needed) the log file at path.
func openLogFile(path string) (*os.File, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("LOG_PATH is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("error creating log directory %s: %w", dir, err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("error opening log file %s: %w", path, err)
	}
	return file, nil
}

// normalizeLogOption lowercases and trims a config value, stripping any
// trailing inline comment (e.g. "log # json | yaml | log").
func normalizeLogOption(v string) string {
	if i := strings.Index(v, "#"); i >= 0 {
		v = v[:i]
	}
	return strings.ToLower(strings.TrimSpace(v))
}
