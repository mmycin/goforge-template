package console

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Messages emitted by the HTTP / gRPC request-logging middleware. Events with
// these messages get a dedicated, compact access-log layout.
const (
	httpRequestMsg = "HTTP Request"
	grpcRequestMsg = "gRPC Request"
)

const prettyTimeFormat = "2006-01-02 15:04:05"

// prettyWriter is an io.Writer for zerolog that turns JSON log events into
// human-friendly (and optionally colorized) lines, e.g.
//
//	2026-11-08 12:43:05 INF Starting HTTP server addr=:8080
//	2026-11-08 12:43:09 INF HTTP  200  GET     /api/users          1.24ms  127.0.0.1
type prettyWriter struct {
	out        io.Writer
	noColor    bool
	timeFormat string
	mu         sync.Mutex
}

func newPrettyWriter(out io.Writer, noColor bool) *prettyWriter {
	return &prettyWriter{out: out, noColor: noColor, timeFormat: prettyTimeFormat}
}

// Write implements io.Writer.
func (w *prettyWriter) Write(p []byte) (int, error) {
	var evt map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.UseNumber()
	if err := dec.Decode(&evt); err != nil {
		// Not a JSON event - pass it through untouched.
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.out.Write(p)
	}

	line := w.render(evt)
	line = append(line, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.out.Write(line); err != nil {
		return 0, err
	}
	return len(p), nil
}

// render formats a decoded event as a single line (without trailing newline).
// Note: it consumes (deletes) the fields it renders from evt.
func (w *prettyWriter) render(evt map[string]interface{}) []byte {
	var buf bytes.Buffer

	// Timestamp
	if ts := w.formatTime(evt[zerolog.TimestampFieldName]); ts != "" {
		buf.WriteString(w.c(colorGray, ts))
		buf.WriteByte(' ')
	}
	delete(evt, zerolog.TimestampFieldName)

	// Level
	level := toString(evt[zerolog.LevelFieldName])
	delete(evt, zerolog.LevelFieldName)
	buf.WriteString(w.levelBadge(level))
	buf.WriteByte(' ')

	// Caller (only present when .Caller() is enabled)
	if caller := toString(evt[zerolog.CallerFieldName]); caller != "" {
		buf.WriteString(w.c(colorGray, caller))
		buf.WriteString(w.c(colorGray, " > "))
	}
	delete(evt, zerolog.CallerFieldName)

	// Message
	msg := toString(evt[zerolog.MessageFieldName])
	delete(evt, zerolog.MessageFieldName)
	switch msg {
	case httpRequestMsg:
		w.writeHTTP(&buf, evt)
	case grpcRequestMsg:
		w.writeGRPC(&buf, evt)
	case ginRouteMsg:
		w.writeRoute(&buf, evt)
	default:
		buf.WriteString(w.formatMessage(level, msg))
	}

	// Remaining fields
	w.writeFields(&buf, evt)
	return buf.Bytes()
}

// ---------------------------------------------------------------------------
// Parts
// ---------------------------------------------------------------------------

func (w *prettyWriter) formatTime(v interface{}) string {
	switch t := v.(type) {
	case string:
		if parsed, err := time.Parse(zerolog.TimeFieldFormat, t); err == nil {
			return parsed.Local().Format(w.timeFormat)
		}
		return t
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return t.String()
		}
		var parsed time.Time
		switch zerolog.TimeFieldFormat {
		case zerolog.TimeFormatUnixMs:
			parsed = time.UnixMilli(i)
		case zerolog.TimeFormatUnixMicro:
			parsed = time.UnixMicro(i)
		case zerolog.TimeFormatUnixNano:
			parsed = time.Unix(0, i)
		default:
			parsed = time.Unix(i, 0)
		}
		return parsed.Local().Format(w.timeFormat)
	}
	return ""
}

func (w *prettyWriter) levelBadge(level string) string {
	switch level {
	case zerolog.LevelTraceValue:
		return w.c(colorGray, "TRC")
	case zerolog.LevelDebugValue:
		return w.c(colorBold+colorMagenta, "DBG")
	case zerolog.LevelInfoValue:
		return w.c(colorBold+colorGreen, "INF")
	case zerolog.LevelWarnValue:
		return w.c(colorBold+colorYellow, "WRN")
	case zerolog.LevelErrorValue:
		return w.c(colorBold+colorRed, "ERR")
	case zerolog.LevelFatalValue:
		return w.c(colorBold+colorWhite+bgRed, "FTL")
	case zerolog.LevelPanicValue:
		return w.c(colorBold+colorWhite+bgRed, "PNC")
	case "":
		return w.c(colorGray, "???")
	default:
		l := strings.ToUpper(level)
		if len(l) > 3 {
			l = l[:3]
		}
		return w.c(colorBold, l)
	}
}

func (w *prettyWriter) formatMessage(level, msg string) string {
	if msg == "" {
		return ""
	}
	switch level {
	case zerolog.LevelTraceValue, zerolog.LevelDebugValue:
		return w.c(colorGray, msg)
	case zerolog.LevelWarnValue:
		return w.c(colorYellow, msg)
	case zerolog.LevelErrorValue, zerolog.LevelFatalValue, zerolog.LevelPanicValue:
		return w.c(colorBold+colorRed, msg)
	default:
		return w.c(colorBold, msg)
	}
}

// writeHTTP renders the access-log line produced by middleware.CustomLogger:
//
//	HTTP  200  GET     /path?query   1.24ms  127.0.0.1
func (w *prettyWriter) writeHTTP(buf *bytes.Buffer, evt map[string]interface{}) {
	buf.WriteString(w.c(colorBold+colorBlue, "HTTP"))
	buf.WriteByte(' ')

	if v, ok := evt["status"]; ok {
		status, _ := strconv.Atoi(toString(v))
		buf.WriteString(w.c(statusColor(status), " "+toString(v)+" "))
		buf.WriteByte(' ')
		delete(evt, "status")
	}

	if v, ok := evt["method"]; ok {
		method := toString(v)
		buf.WriteString(w.c(colorBold+methodColor(method), fmt.Sprintf("%-7s", method)))
		buf.WriteByte(' ')
		delete(evt, "method")
	}

	if v, ok := evt["path"]; ok {
		buf.WriteString(toString(v))
		delete(evt, "path")
	}

	if v, ok := evt["latency"]; ok {
		buf.WriteString("  ")
		buf.WriteString(w.formatLatency(v))
		delete(evt, "latency")
	}

	if v, ok := evt["ip"]; ok {
		buf.WriteString("  ")
		buf.WriteString(w.c(colorGray, toString(v)))
		delete(evt, "ip")
	}
}

// writeGRPC renders the access-log line produced by GrpcLoggerInterceptor:
//
//	gRPC  OK  /pkg.Service/Method   1.24ms  127.0.0.1:5432
func (w *prettyWriter) writeGRPC(buf *bytes.Buffer, evt map[string]interface{}) {
	buf.WriteString(w.c(colorBold+colorMagenta, "gRPC"))
	buf.WriteByte(' ')

	if v, ok := evt["code"]; ok {
		code := toString(v)
		buf.WriteString(w.c(grpcCodeColor(code), " "+code+" "))
		buf.WriteByte(' ')
		delete(evt, "code")
	}

	if v, ok := evt["method"]; ok {
		buf.WriteString(toString(v))
		delete(evt, "method")
	}

	if v, ok := evt["latency"]; ok {
		buf.WriteString("  ")
		buf.WriteString(w.formatLatency(v))
		delete(evt, "latency")
	}

	if v, ok := evt["ip"]; ok {
		buf.WriteString("  ")
		buf.WriteString(w.c(colorGray, toString(v)))
		delete(evt, "ip")
	}
}

// writeRoute renders a Gin route registration (see setupGinDebugOutput):
//
//	ROUTE GET     /api/todos/:id                 todo › TodoHandler.GetByID  +6 mw
func (w *prettyWriter) writeRoute(buf *bytes.Buffer, evt map[string]interface{}) {
	buf.WriteString(w.c(colorBold+colorCyan, "ROUTE"))
	buf.WriteByte(' ')

	if v, ok := evt["method"]; ok {
		method := toString(v)
		buf.WriteString(w.c(colorBold+methodColor(method), fmt.Sprintf("%-7s", method)))
		buf.WriteByte(' ')
		delete(evt, "method")
	}

	if v, ok := evt["path"]; ok {
		path := toString(v)
		buf.WriteString(w.formatRoutePath(path))
		if pad := 30 - len(path); pad > 0 {
			buf.WriteString(strings.Repeat(" ", pad))
		}
		delete(evt, "path")
	}

	if v, ok := evt["handler"]; ok {
		buf.WriteString("  ")
		buf.WriteString(w.formatHandler(toString(v)))
		delete(evt, "handler")
	}

	if v, ok := evt["handlers"]; ok {
		if n, err := strconv.Atoi(toString(v)); err == nil && n > 1 {
			buf.WriteString(w.c(colorGray, fmt.Sprintf("  +%d mw", n-1)))
		}
		delete(evt, "handlers")
	}
}

// formatHandler pretty-prints a (shortened) Go handler name:
//
//	todo.(*TodoHandler).GetByID       -> todo › TodoHandler.GetByID
//	server.NewHTTPServer.func1        -> server › NewHTTPServer λ
//	humagin.(*ginAdapter).Handle.func1 -> huma › operation
func (w *prettyWriter) formatHandler(name string) string {
	closure := false
	if i := strings.Index(name, ".func"); i >= 0 {
		name, closure = name[:i], true
	}

	pkg, rest := name, ""
	if i := strings.IndexByte(name, '.'); i >= 0 {
		pkg, rest = name[:i], name[i+1:]
	}
	rest = strings.NewReplacer("(*", "", "(", "", ")", "").Replace(rest)

	if pkg == "humagin" {
		return w.c(colorGray, "huma › ") + w.c(colorMagenta, "operation")
	}

	recv, fn := "", rest
	if i := strings.LastIndexByte(rest, '.'); i >= 0 {
		recv, fn = rest[:i], rest[i+1:]
	}

	var b strings.Builder
	b.WriteString(w.c(colorGray, pkg+" › "))
	if recv != "" {
		b.WriteString(w.c(colorCyan, recv))
		b.WriteString(w.c(colorGray, "."))
	}
	if fn == "" {
		fn = pkg
	}
	b.WriteString(w.c(colorBold, fn))
	if closure {
		b.WriteString(w.c(colorGray, " λ"))
	}
	return b.String()
}

// formatRoutePath highlights path parameters (:id) and wildcards (*path).
func (w *prettyWriter) formatRoutePath(path string) string {
	if w.noColor {
		return path
	}
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		if strings.HasPrefix(seg, ":") || strings.HasPrefix(seg, "*") {
			segments[i] = w.c(colorYellow, seg)
		}
	}
	return strings.Join(segments, "/")
}

// writeFields renders the remaining key=value pairs. The error field is
// always printed first, and a "stack" field is printed on its own lines.
func (w *prettyWriter) writeFields(buf *bytes.Buffer, evt map[string]interface{}) {
	var stack string
	if s, ok := evt["stack"].(string); ok {
		stack = s
		delete(evt, "stack")
	}

	keys := make([]string, 0, len(evt))
	for k := range evt {
		if k != zerolog.ErrorFieldName {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if _, ok := evt[zerolog.ErrorFieldName]; ok {
		keys = append([]string{zerolog.ErrorFieldName}, keys...)
	}

	for _, k := range keys {
		buf.WriteByte(' ')
		val := formatValue(evt[k])
		if k == zerolog.ErrorFieldName {
			buf.WriteString(w.c(colorRed, k+"="))
			buf.WriteString(w.c(colorBold+colorRed, val))
			continue
		}
		buf.WriteString(w.c(colorCyan, k+"="))
		buf.WriteString(val)
	}

	if stack != "" {
		buf.WriteByte('\n')
		buf.WriteString(w.c(colorGray, strings.TrimRight(stack, "\n")))
	}
}

func (w *prettyWriter) formatLatency(v interface{}) string {
	n, ok := v.(json.Number)
	if !ok {
		return toString(v)
	}
	f, err := n.Float64()
	if err != nil {
		return n.String()
	}

	d := time.Duration(f * float64(zerolog.DurationFieldUnit))
	var s string
	switch {
	case d < time.Millisecond:
		s = fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		s = fmt.Sprintf("%.2fms", float64(d)/float64(time.Millisecond))
	default:
		s = fmt.Sprintf("%.2fs", d.Seconds())
	}
	s = fmt.Sprintf("%9s", s)

	switch {
	case d < 100*time.Millisecond:
		return w.c(colorGreen, s)
	case d < 500*time.Millisecond:
		return w.c(colorYellow, s)
	default:
		return w.c(colorRed, s)
	}
}

// c colorizes s unless colors are disabled.
func (w *prettyWriter) c(color, s string) string {
	if w.noColor || color == "" {
		return s
	}
	return color + s + colorReset
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func statusColor(status int) string {
	switch {
	case status >= 500:
		return colorBold + colorWhite + bgRed
	case status >= 400:
		return colorBold + colorBlack + bgYellow
	case status >= 300:
		return colorBold + colorBlack + bgCyan
	case status >= 200:
		return colorBold + colorBlack + bgGreen
	default:
		return colorBold + colorBlack + bgWhite
	}
}

func methodColor(method string) string {
	switch method {
	case "GET":
		return colorBlue
	case "POST":
		return colorGreen
	case "PUT", "PATCH":
		return colorYellow
	case "DELETE":
		return colorRed
	case "HEAD", "OPTIONS":
		return colorCyan
	default:
		return colorMagenta
	}
}

func grpcCodeColor(code string) string {
	switch code {
	case "OK":
		return colorBold + colorBlack + bgGreen
	case "Canceled", "InvalidArgument", "NotFound", "AlreadyExists",
		"PermissionDenied", "Unauthenticated", "FailedPrecondition",
		"OutOfRange", "ResourceExhausted", "Aborted":
		return colorBold + colorBlack + bgYellow
	default:
		return colorBold + colorWhite + bgRed
	}
}

func toString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	default:
		return fmt.Sprint(t)
	}
}

func formatValue(v interface{}) string {
	switch t := v.(type) {
	case string:
		if needsQuote(t) {
			return strconv.Quote(t)
		}
		return t
	case json.Number:
		return t.String()
	case nil:
		return "null"
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprint(t)
		}
		return string(b)
	}
}

func needsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r < 0x21 || r == '"' || r == '\\' || r == 0x7f {
			return true
		}
	}
	return false
}

// shouldColorize reports whether ANSI colors should be written to f.
// Honors the NO_COLOR (https://no-color.org) and FORCE_COLOR conventions.
func shouldColorize(f *os.File) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if v := os.Getenv("FORCE_COLOR"); v != "" && v != "0" && v != "false" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
