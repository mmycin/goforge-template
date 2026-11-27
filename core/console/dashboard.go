package console

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	gormlogger "gorm.io/gorm/logger"
)

// The interactive serve dashboard: a full-screen TUI with a side panel listing
// every server (HTTP, gRPC, ...) plus "All logs" and "System". Selecting a
// panel shows only that server's logs.

const (
	dashMaxEntries   = 5000
	dashSidebarWidth = 34
	dashTimeFormat   = "15:04:05"
	dashTailLines    = 30
)

// errForceQuit is returned when the user force-quits the dashboard before the
// servers finished shutting down.
var errForceQuit = errors.New("dashboard force quit")

// ---------------------------------------------------------------------------
// Log entries
// ---------------------------------------------------------------------------

type entryKind int

const (
	kindOther entryKind = iota
	kindRequest
	kindRoute
	kindStart
	kindStopping
	kindStopped
	kindFailed
)

type logEntry struct {
	key     string // lowercase server key ("http", "grpc", ...); "" = system
	line    string // rendered, colorized line
	kind    entryKind
	addr    string
	isError bool
	panel   int // panel index, assigned on ingest
}

// classifyEvent inspects a decoded zerolog event (before it is rendered) and
// figures out which server it belongs to and what it represents.
func classifyEvent(evt map[string]interface{}) *logEntry {
	e := &logEntry{}
	msg := toString(evt[zerolog.MessageFieldName])
	lmsg := strings.ToLower(msg)

	switch {
	case toString(evt["server"]) != "":
		e.key = strings.ToLower(toString(evt["server"]))
	case msg == ginRouteMsg || toString(evt["source"]) == "gin":
		e.key = "http"
	case strings.Contains(lmsg, "grpc"):
		e.key = "grpc"
	case strings.Contains(lmsg, "http"):
		e.key = "http"
	}

	switch {
	case msg == httpRequestMsg:
		e.kind = kindRequest
		if s, _ := strconv.Atoi(toString(evt["status"])); s >= 500 {
			e.isError = true
		}
	case msg == grpcRequestMsg:
		e.kind = kindRequest
		if c := toString(evt["code"]); c != "" && c != "OK" {
			e.isError = true
		}
	case msg == ginRouteMsg:
		e.kind = kindRoute
	case strings.HasPrefix(msg, "Starting ") && e.key != "":
		e.kind = kindStart
		e.addr = toString(evt["addr"])
	case strings.HasPrefix(msg, "Shutting down") || strings.HasPrefix(msg, "Stopping "):
		e.kind = kindStopping
	case strings.HasSuffix(lmsg, "stopped gracefully"):
		e.kind = kindStopped
	case msg == "Server failed" || msg == "Server forced to shutdown":
		e.kind = kindFailed
	}

	switch toString(evt[zerolog.LevelFieldName]) {
	case zerolog.LevelErrorValue, zerolog.LevelFatalValue, zerolog.LevelPanicValue:
		e.isError = true
	}
	return e
}

// logQueue hands entries from the logger goroutines to the TUI.
type logQueue struct {
	mu      sync.Mutex
	pending []*logEntry
	notify  chan struct{}
}

func newLogQueue() *logQueue {
	return &logQueue{notify: make(chan struct{}, 1)}
}

func (q *logQueue) push(e *logEntry) {
	q.mu.Lock()
	q.pending = append(q.pending, e)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *logQueue) drain() []*logEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.pending
	q.pending = nil
	return out
}

// dashboardWriter is the zerolog terminal sink while the dashboard is active.
type dashboardWriter struct {
	mu       sync.Mutex
	queue    *logQueue
	pretty   *prettyWriter
	fallback io.Writer // set once the dashboard has closed
}

func (d *dashboardWriter) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fallback != nil {
		return d.fallback.Write(p)
	}

	var evt map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.UseNumber()
	if err := dec.Decode(&evt); err != nil {
		d.queue.push(&logEntry{line: strings.TrimRight(string(p), "\r\n")})
		return len(p), nil
	}

	e := classifyEvent(evt)
	e.line = string(d.pretty.render(evt))
	d.queue.push(e)
	return len(p), nil
}

// pushRaw records a line written directly to stdout/stderr (fmt.Println, GORM, ...).
func (d *dashboardWriter) pushRaw(line string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fallback != nil {
		_, _ = io.WriteString(d.fallback, line+"\n")
		return
	}
	d.queue.push(&logEntry{line: line})
}

// detach runs flush and then redirects all further writes to fallback.
func (d *dashboardWriter) detach(fallback io.Writer, flush func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if flush != nil {
		flush()
	}
	d.fallback = fallback
}

// ---------------------------------------------------------------------------
// Dashboard lifecycle
// ---------------------------------------------------------------------------

type dashboard struct {
	queue    *logQueue
	writer   *dashboardWriter
	realOut  *os.File
	realErr  *os.File
	pipeR    *os.File
	pipeW    *os.File
	scanDone chan struct{}

	prevGinOut    io.Writer
	prevGinErr    io.Writer
	prevStdlogOut io.Writer
	prevGorm      gormlogger.Interface

	closeOnce sync.Once
}

// dashboardSupported reports whether the interactive dashboard can be shown.
func dashboardSupported() bool {
	if !logOutputs.terminal || logOutputs.structured {
		return false
	}
	if os.Getenv("TERM") == "dumb" || os.Getenv("CI") != "" {
		return false
	}
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// startDashboard starts capturing all log output (zerolog, stdout/stderr,
// Gin, GORM and the standard library logger) so nothing writes over the TUI.
func startDashboard() (*dashboard, error) {
	d := &dashboard{
		queue:   newLogQueue(),
		realOut: os.Stdout,
		realErr: os.Stderr,
	}
	pw := newPrettyWriter(io.Discard, !logOutputs.color)
	pw.timeFormat = dashTimeFormat
	d.writer = &dashboardWriter{queue: d.queue, pretty: pw}

	// Resolve lipgloss' color profile while stdout is still the real terminal.
	_ = lipgloss.ColorProfile()

	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	d.pipeR = r
	d.pipeW = w
	d.scanDone = make(chan struct{})
	go func() {
		defer close(d.scanDone)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			d.writer.pushRaw(sc.Text())
		}
	}()

	os.Stdout, os.Stderr = w, w
	d.prevGinOut, d.prevGinErr = gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = w, w
	d.prevStdlogOut = stdlog.Writer()
	stdlog.SetOutput(w)
	d.prevGorm = gormlogger.Default
	gormlogger.Default = gormlogger.New(stdlog.New(w, "", stdlog.LstdFlags), gormlogger.Config{
		SlowThreshold: 200 * time.Millisecond,
		LogLevel:      gormlogger.Warn,
		Colorful:      logOutputs.color,
	})

	setTerminalWriter(d.writer)
	return d, nil
}

// close restores stdout/stderr and prints tail plus any pending entries to the
// real terminal. Subsequent logs go straight to the terminal. Safe to call
// multiple times.
func (d *dashboard) close(tail []string) {
	d.closeOnce.Do(func() {
		os.Stdout, os.Stderr = d.realOut, d.realErr
		gin.DefaultWriter, gin.DefaultErrorWriter = d.prevGinOut, d.prevGinErr
		stdlog.SetOutput(d.prevStdlogOut)
		gormlogger.Default = d.prevGorm

		if d.pipeW != nil {
			_ = d.pipeW.Close()
			d.pipeW = nil
		}
		if d.scanDone != nil {
			<-d.scanDone
		}
		if d.pipeR != nil {
			_ = d.pipeR.Close()
			d.pipeR = nil
		}

		d.writer.detach(defaultTerminalWriter(), func() {
			for _, l := range tail {
				_, _ = fmt.Fprintln(d.realOut, l)
			}
			for _, e := range d.queue.drain() {
				_, _ = fmt.Fprintln(d.realOut, e.line)
			}
		})
	})
}

// run shows the dashboard while start (the blocking app runner) executes.
func (d *dashboard) run(appName, version string, serverNames []string, start func() error) error {
	// Keep an interrupt handler registered for the dashboard's whole lifetime
	// so a shutdown request can never kill the process with the terminal
	// still in raw / alt-screen mode. The kernel receives it as well.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	m := newDashModel(d.queue, appName, version, serverNames)
	p := tea.NewProgram(m,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
		tea.WithoutSignalHandler(),
		tea.WithOutput(d.realOut),
	)

	done := make(chan error, 1)
	go func() {
		err := start()
		done <- err
		p.Send(appDoneMsg{err: err})
	}()

	final, runErr := p.Run()
	if runErr != nil {
		// The TUI could not run - keep serving with plain logs.
		d.close(nil)
		_, _ = fmt.Fprintf(d.realErr, "dashboard error: %v (continuing with plain logs)\n", runErr)
		return <-done
	}

	fm, _ := final.(*dashModel)
	if fm == nil {
		d.close(nil)
		return <-done
	}
	fm.ingest(d.queue.drain())
	d.close(fm.tailLines(dashTailLines))

	switch {
	case fm.forceQuit:
		return errForceQuit
	case !fm.appDone:
		_ = requestShutdown()
		return <-done
	}
	return fm.appErr
}

// requestShutdown asks the kernel to shut down gracefully by sending this
// process an interrupt (the kernel listens for it via signal.NotifyContext).
func requestShutdown() error {
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		return err
	}
	return p.Signal(os.Interrupt)
}

// ---------------------------------------------------------------------------
// TUI model
// ---------------------------------------------------------------------------

type panelKind int

const (
	panelAll panelKind = iota
	panelServer
	panelSystem
)

type serverStatus int

const (
	statusStarting serverStatus = iota
	statusRunning
	statusStopping
	statusStopped
	statusFailed
)

type panel struct {
	kind     panelKind
	name     string
	color    lipgloss.Color
	status   serverStatus
	addr     string
	lines    int
	requests int
	errors   int
	routes   int
}

func (p *panel) matches(key string) bool {
	if p.kind != panelServer || key == "" {
		return false
	}
	name := strings.ToLower(p.name)
	return key == name || strings.HasPrefix(name, key)
}

type (
	logsMsg    struct{}
	tickMsg    time.Time
	appDoneMsg struct{ err error }
)

var (
	dashAccent      = lipgloss.Color("#8B5CF6")
	dashText        = lipgloss.Color("252")
	dashMuted       = lipgloss.Color("244")
	dashFaint       = lipgloss.Color("238")
	dashGreen       = lipgloss.Color("42")
	dashYellow      = lipgloss.Color("214")
	dashRed         = lipgloss.Color("203")
	dashPanelColors = []lipgloss.Color{"39", "170", "43", "208", "141", "219"}
)

func fg(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

type dashModel struct {
	queue      *logQueue
	appName    string
	appVersion string
	panels     []*panel
	selected   int
	entries    []*logEntry

	vp     viewport.Model
	width  int
	height int
	ready  bool
	follow bool
	mouse  bool

	started      time.Time
	shuttingDown bool
	appDone      bool
	appErr       error
	forceQuit    bool
}

func newDashModel(queue *logQueue, appName, version string, serverNames []string) *dashModel {
	m := &dashModel{
		queue:      queue,
		appName:    appName,
		appVersion: version,
		follow:     true,
		mouse:      true,
		started:    time.Now(),
	}
	m.panels = append(m.panels, &panel{kind: panelAll, name: "All logs", color: dashAccent})
	for i, name := range serverNames {
		m.panels = append(m.panels, &panel{
			kind:  panelServer,
			name:  name,
			color: dashPanelColors[i%len(dashPanelColors)],
		})
	}
	m.panels = append(m.panels, &panel{kind: panelSystem, name: "System", color: dashMuted})
	return m
}

func waitForLogs(q *logQueue) tea.Cmd {
	return func() tea.Msg {
		<-q.notify
		return logsMsg{}
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *dashModel) Init() tea.Cmd {
	return tea.Batch(waitForLogs(m.queue), tickCmd())
}

func (m *dashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		m.refresh()

	case logsMsg:
		m.ingest(m.queue.drain())
		m.refresh()
		return m, waitForLogs(m.queue)

	case tickMsg:
		return m, tickCmd()

	case appDoneMsg:
		m.appDone, m.appErr = true, msg.err
		m.ingest(m.queue.drain())
		m.refresh()
		if m.shuttingDown {
			return m, tea.Quit
		}
		// Exited on its own (e.g. port in use): stay open so logs can be read.

	case tea.MouseMsg:
		if m.ready {
			var cmd tea.Cmd
			m.vp, cmd = m.vp.Update(msg)
			m.follow = m.vp.AtBottom()
			return m, cmd
		}

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *dashModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "ctrl+c", "q":
		switch {
		case m.appDone:
			return m, tea.Quit
		case m.shuttingDown:
			m.forceQuit = true
			return m, tea.Quit
		default:
			m.shuttingDown = true
			if err := requestShutdown(); err != nil {
				m.forceQuit = true
				return m, tea.Quit
			}
		}
		return m, nil

	case "tab", "right", "l":
		m.selectPanel((m.selected + 1) % len(m.panels))
	case "shift+tab", "left", "h":
		m.selectPanel((m.selected - 1 + len(m.panels)) % len(m.panels))
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if i := int(key[0] - '1'); i < len(m.panels) {
			m.selectPanel(i)
		}

	case "up", "k":
		m.vp.ScrollUp(1)
	case "down", "j":
		m.vp.ScrollDown(1)
	case "pgup", "b":
		m.vp.PageUp()
	case "pgdown", " ":
		m.vp.PageDown()
	case "ctrl+u":
		m.vp.HalfPageUp()
	case "ctrl+d":
		m.vp.HalfPageDown()
	case "home", "g":
		m.vp.GotoTop()
	case "end", "G":
		m.vp.GotoBottom()

	case "f":
		m.follow = !m.follow
		if m.follow {
			m.vp.GotoBottom()
		}
		return m, nil

	case "c":
		m.clearSelected()
		m.refresh()
		return m, nil

	case "m":
		m.mouse = !m.mouse
		if m.mouse {
			return m, tea.EnableMouseCellMotion
		}
		return m, tea.DisableMouse

	default:
		return m, nil
	}

	m.follow = m.vp.AtBottom()
	return m, nil
}

func (m *dashModel) selectPanel(i int) {
	if i == m.selected {
		return
	}
	m.selected = i
	m.follow = true
	m.refresh()
}

func (m *dashModel) clearSelected() {
	sel := m.panels[m.selected]
	if sel.kind == panelAll {
		m.entries = nil
		return
	}
	kept := m.entries[:0]
	for _, e := range m.entries {
		if e.panel != m.selected {
			kept = append(kept, e)
		}
	}
	m.entries = kept
}

func (m *dashModel) panelFor(key string) int {
	for i, p := range m.panels {
		if p.matches(key) {
			return i
		}
	}
	return len(m.panels) - 1 // System
}

func (m *dashModel) ingest(entries []*logEntry) {
	for _, e := range entries {
		e.panel = m.panelFor(e.key)
		p := m.panels[e.panel]
		p.lines++
		m.panels[0].lines++

		if p.kind == panelServer {
			switch e.kind {
			case kindRequest:
				p.requests++
			case kindRoute:
				p.routes++
			case kindStart:
				p.status = statusRunning
				if e.addr != "" {
					p.addr = e.addr
				}
			case kindStopping:
				if p.status != statusStopped && p.status != statusFailed {
					p.status = statusStopping
				}
			case kindStopped:
				p.status = statusStopped
			case kindFailed:
				p.status = statusFailed
			}
		}
		if e.isError {
			p.errors++
		}
		m.entries = append(m.entries, e)
	}
	if over := len(m.entries) - dashMaxEntries; over > 0 {
		m.entries = append([]*logEntry(nil), m.entries[over:]...)
	}
}

// ---------------------------------------------------------------------------
// Layout & rendering
// ---------------------------------------------------------------------------

func (m *dashModel) bodyHeight() int { return max(m.height-2, 6) }

func (m *dashModel) mainOuterWidth() int { return max(m.width-dashSidebarWidth, 20) }

func (m *dashModel) layout() {
	vpW := max(m.mainOuterWidth()-4, 10) // border + padding
	vpH := max(m.bodyHeight()-4, 1)      // border + title + separator
	if !m.ready {
		m.vp = viewport.New(vpW, vpH)
		m.ready = true
		return
	}
	m.vp.Width, m.vp.Height = vpW, vpH
}

// tagWidth is the width of the server-name column in the "All logs" panel.
func (m *dashModel) tagWidth() int {
	w := 0
	for _, p := range m.panels[1:] {
		w = max(w, lipgloss.Width(p.name))
	}
	return w
}

func (m *dashModel) tag(e *logEntry, width int) string {
	p := m.panels[e.panel]
	return fg(p.color).Bold(true).Render(fmt.Sprintf("%-*s", width, p.name)) + fg(dashFaint).Render(" │ ")
}

func (m *dashModel) refresh() {
	if !m.ready {
		return
	}
	width := m.vp.Width
	sel := m.panels[m.selected]
	tagW := m.tagWidth()

	var b strings.Builder
	n := 0
	for _, e := range m.entries {
		if sel.kind != panelAll && e.panel != m.selected {
			continue
		}
		if n > 0 {
			b.WriteByte('\n')
		}
		n++
		if sel.kind == panelAll {
			b.WriteString(wrapWithPrefix(m.tag(e, tagW), tagW+3, e.line, width))
		} else {
			b.WriteString(wrapWithPrefix("", 0, e.line, width))
		}
	}

	if n == 0 {
		m.vp.SetContent(fg(dashMuted).Italic(true).Render("Waiting for logs…"))
	} else {
		m.vp.SetContent(b.String())
	}
	if m.follow {
		m.vp.GotoBottom()
	}
}

func wrapWithPrefix(prefix string, prefixW int, line string, width int) string {
	avail := max(width-prefixW, 10)
	parts := strings.Split(ansi.Hardwrap(line, avail, true), "\n")
	pad := strings.Repeat(" ", prefixW)
	for i := range parts {
		if i == 0 {
			parts[i] = prefix + parts[i]
		} else {
			parts[i] = pad + parts[i]
		}
	}
	return strings.Join(parts, "\n")
}

// spread places left and right on one line of the given width.
func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(left+" "+right, width, "…")
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *dashModel) View() string {
	if !m.ready {
		return "Starting dashboard…"
	}
	body := lipgloss.JoinHorizontal(lipgloss.Top, m.viewSidebar(), m.viewMain())
	return lipgloss.JoinVertical(lipgloss.Left, m.viewHeader(), body, m.viewFooter())
}

func (m *dashModel) viewHeader() string {
	badge := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(dashAccent).
		Padding(0, 1).
		Render("⚡ GoForge")

	name := m.appName
	if name == "" {
		name = "application"
	}
	left := badge + " " + fg(dashText).Bold(true).Render(name)
	if m.appVersion != "" {
		left += " " + fg(dashMuted).Render(m.appVersion)
	}

	var state string
	switch {
	case m.appDone && m.appErr != nil:
		state = fg(dashRed).Bold(true).Render("✗ exited: " + m.appErr.Error())
	case m.appDone:
		state = fg(dashMuted).Render("■ stopped")
	case m.shuttingDown:
		state = fg(dashYellow).Bold(true).Render("◐ shutting down…")
	default:
		state = fg(dashGreen).Bold(true).Render("● running")
	}
	uptime := time.Since(m.started).Round(time.Second).String()
	right := state + fg(dashMuted).Render("  up "+uptime+" ")

	return spread(left, right, m.width)
}

func statusIndicator(s serverStatus) (string, string) {
	switch s {
	case statusRunning:
		return fg(dashGreen).Render("●"), fg(dashGreen).Render("running")
	case statusStopping:
		return fg(dashYellow).Render("◐"), fg(dashYellow).Render("stopping")
	case statusStopped:
		return fg(dashMuted).Render("○"), fg(dashMuted).Render("stopped")
	case statusFailed:
		return fg(dashRed).Render("✗"), fg(dashRed).Render("failed")
	default:
		return fg(dashYellow).Render("○"), fg(dashYellow).Render("starting")
	}
}

func (m *dashModel) viewSidebar() string {
	innerW := dashSidebarWidth - 4
	h := m.bodyHeight()

	var b strings.Builder
	b.WriteString(fg(dashMuted).Bold(true).Render("PANELS"))
	for i, p := range m.panels {
		b.WriteString("\n\n")
		b.WriteString(m.viewPanelItem(i, p, innerW))
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(dashFaint).
		Padding(0, 1).
		Width(dashSidebarWidth - 2).
		Height(h - 2).
		MaxHeight(h).
		Render(b.String())
}

func (m *dashModel) viewPanelItem(i int, p *panel, width int) string {
	selected := i == m.selected
	contentW := width - 2 // selection marker + space

	nameStyle := fg(dashText).Bold(true)
	if selected {
		nameStyle = fg(p.color).Bold(true)
	}
	num := fg(dashFaint).Render(strconv.Itoa(i + 1))
	count := fg(dashMuted).Render(strconv.Itoa(p.lines))

	var lines []string
	switch p.kind {
	case panelAll:
		lines = append(lines, spread(num+" "+fg(dashAccent).Render("≡")+" "+nameStyle.Render(p.name), count, contentW))
	case panelSystem:
		lines = append(lines, spread(num+" "+fg(dashMuted).Render("◆")+" "+nameStyle.Render(p.name), count, contentW))
	case panelServer:
		dot, status := statusIndicator(p.status)
		lines = append(lines, spread(num+" "+dot+" "+nameStyle.Render(p.name), status, contentW))

		addr := p.addr
		if addr == "" {
			addr = "—"
		}
		lines = append(lines, "    "+fg(dashMuted).Render(addr))

		stats := fg(dashText).Render(strconv.Itoa(p.requests)) + fg(dashMuted).Render(" req")
		if p.routes > 0 {
			stats += fg(dashFaint).Render(" · ") + fg(dashText).Render(strconv.Itoa(p.routes)) + fg(dashMuted).Render(" routes")
		}
		if p.errors > 0 {
			stats += fg(dashFaint).Render(" · ") + fg(dashRed).Bold(true).Render(strconv.Itoa(p.errors)+" err")
		}
		lines = append(lines, "    "+stats)
	}

	marker := " "
	if selected {
		marker = fg(p.color).Render("▌")
	}
	for j := range lines {
		lines[j] = marker + " " + lines[j]
	}
	return strings.Join(lines, "\n")
}

func (m *dashModel) viewMain() string {
	h := m.bodyHeight()
	outerW := m.mainOuterWidth()
	p := m.panels[m.selected]

	title := fg(p.color).Bold(true).Render(p.name)
	switch p.kind {
	case panelServer:
		_, status := statusIndicator(p.status)
		title += fg(dashFaint).Render(" · ") + status
		if p.addr != "" {
			title += fg(dashFaint).Render(" · ") + fg(dashMuted).Render(p.addr)
		}
	case panelAll:
		title += fg(dashMuted).Render(" · every server")
	case panelSystem:
		title += fg(dashMuted).Render(" · app, database & stdout")
	}

	var live string
	if m.follow {
		live = fg(dashGreen).Bold(true).Render("● LIVE")
	} else {
		live = fg(dashYellow).Bold(true).Render("‖ PAUSED") +
			fg(dashMuted).Render(fmt.Sprintf(" %3.0f%%", m.vp.ScrollPercent()*100))
	}

	header := spread(title, live, m.vp.Width)
	sep := fg(dashFaint).Render(strings.Repeat("─", m.vp.Width))

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.color).
		Padding(0, 1).
		Width(outerW - 2).
		Height(h - 2).
		MaxHeight(h).
		Render(header + "\n" + sep + "\n" + m.vp.View())
}

func (m *dashModel) viewFooter() string {
	type hint struct{ key, desc string }
	mouse := "mouse off"
	if !m.mouse {
		mouse = "mouse on"
	}
	quit := "quit"
	if m.shuttingDown && !m.appDone {
		quit = "force quit"
	}
	hints := []hint{
		{"tab/←→", "panel"},
		{"1-9", "jump"},
		{"↑↓ pgup/pgdn", "scroll"},
		{"f", "follow"},
		{"c", "clear"},
		{"m", mouse},
		{"q", quit},
	}

	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		parts = append(parts, fg(dashAccent).Bold(true).Render(h.key)+" "+fg(dashMuted).Render(h.desc))
	}
	line := " " + strings.Join(parts, fg(dashFaint).Render("  •  "))
	return ansi.Truncate(line, m.width, "…")
}

// tailLines returns the last n log lines (tagged with their server) so they
// can be printed to the terminal after the dashboard closes.
func (m *dashModel) tailLines(n int) []string {
	start := max(len(m.entries)-n, 0)
	tagW := m.tagWidth()
	out := make([]string, 0, len(m.entries)-start+1)
	if start > 0 {
		out = append(out, fg(dashMuted).Render(fmt.Sprintf("… %d earlier log lines not shown", start)))
	}
	for _, e := range m.entries[start:] {
		out = append(out, m.tag(e, tagW)+e.line)
	}
	return out
}
