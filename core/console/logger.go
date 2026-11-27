package console

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/mmycin/goforge/core/config"
)

// logOutputs holds the resolved logging destinations so the terminal sink can
// be swapped at runtime (e.g. by the interactive serve dashboard).
var logOutputs struct {
	structured bool      // LOG_FORMAT=json
	terminal   bool      // terminal output requested
	color      bool      // terminal colors enabled
	file       io.Writer // nil when not logging to a file
	fileHandle *os.File  // underlying file handle to close on shutdown
}

// initLogger initializes the global logger based on configuration.
//
//	LOG_TYPE   terminal | file | both   (default: terminal)
//	LOG_FORMAT log | json               (default: log)
//	LOG_COLOR  auto | always | never    (default: auto)
//
// With LOG_FORMAT=log, terminal output is colorized according to LOG_COLOR.
// "auto" colorizes only when stdout is a TTY and honors NO_COLOR / FORCE_COLOR.
// File output is always written as plain, uncolored text.
func initLogger(cfg config.LogConfig) {
	closeLogger()

	logType := normalizeLogOption(cfg.Type)
	format := normalizeLogOption(cfg.Format)
	// zerolog emits JSON natively; "yaml" is not supported and falls back to JSON.
	logOutputs.structured = format == "json" || format == "yaml"
	logOutputs.color = colorEnabled(normalizeLogOption(cfg.Color))
	logOutputs.terminal = false
	logOutputs.file = nil
	logOutputs.fileHandle = nil

	var toFile bool
	switch logType {
	case "file":
		toFile = true
	case "both", "all":
		logOutputs.terminal, toFile = true, true
	default: // terminal | console | stdout | ""
		logOutputs.terminal = true
	}

	if toFile {
		file, err := openLogFile(cfg.Path)
		if err != nil {
			Warning("%v, falling back to terminal logging", err)
			logOutputs.terminal = true
		} else {
			logOutputs.fileHandle = file
			if logOutputs.structured {
				logOutputs.file = file
			} else {
				logOutputs.file = newPrettyWriter(file, true)
			}
		}
	}

	setTerminalWriter(defaultTerminalWriter())

	// Setup log level
	levelName := normalizeLogOption(cfg.Level)
	if levelName == "" {
		levelName = "info"
	}
	level, err := zerolog.ParseLevel(levelName)
	if err != nil {
		Warning("invalid LOG_LEVEL '%s', defaulting to 'info'", cfg.Level)
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)
}

// closeLogger closes any open log file handle on shutdown.
func closeLogger() {
	if logOutputs.fileHandle != nil {
		_ = logOutputs.fileHandle.Close()
		logOutputs.fileHandle = nil
		logOutputs.file = nil
	}
}

// defaultTerminalWriter returns the standard stdout sink for the configured format.
func defaultTerminalWriter() io.Writer {
	if logOutputs.structured {
		return os.Stdout
	}
	return newPrettyWriter(os.Stdout, !logOutputs.color)
}

// setTerminalWriter (re)builds the global logger, writing terminal output to
// term (when terminal logging is enabled) alongside the optional log file.
func setTerminalWriter(term io.Writer) {
	var writers []io.Writer
	if logOutputs.file != nil {
		writers = append(writers, logOutputs.file)
	}
	if logOutputs.terminal && term != nil {
		writers = append(writers, term)
	}

	var output io.Writer
	switch len(writers) {
	case 0:
		output = io.Discard
	case 1:
		output = writers[0]
	default:
		output = zerolog.MultiLevelWriter(writers...)
	}

	// Set global logger
	log.Logger = zerolog.New(output).With().Timestamp().Logger()
}

// colorEnabled resolves the LOG_COLOR setting for terminal output.
func colorEnabled(mode string) bool {
	switch mode {
	case "always", "true", "on", "yes", "1", "force":
		return true
	case "never", "false", "off", "no", "0":
		return false
	default: // auto
		return shouldColorize(os.Stdout)
	}
}

// openLogFile opens (creating if needed) the log file at path.
func openLogFile(path string) (*os.File, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("LOG_PATH is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("error creating log directory %s: %w", dir, err)
	}
	path = filepath.Clean(path)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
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
