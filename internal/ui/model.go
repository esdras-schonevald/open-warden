package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

// Options configure the interactive interface.
type Options struct {
	Runner  *warden.Runner
	Cfg     *config.Config
	Gateway *gateway.Server
	Warden  warden.Options
	Version string
	Logo    bool
	Context context.Context
}

type role int

const (
	roleUser role = iota
	roleAssistant
	roleReasoning
	roleTool
	roleNotice
	roleError
)

type message struct {
	role       role
	text       string
	toolID     string
	toolName   string
	toolInput  string
	toolStatus string
}

type sessionStartedMsg struct {
	session *warden.Session
	err     error
}

type sentMsg struct{ err error }
type commandDoneMsg struct {
	text string
	err  error
}
type eventMsg struct{ ev warden.SessionEvent }
type agentModeMsg struct {
	mode string
	err  error
}
type tickMsg struct{}

// maxTranscriptMessages bounds the in-memory transcript between turns. The
// engine session keeps the full context; the interface only drops what it can
// no longer display conveniently.
const maxTranscriptMessages = 1000

func (m *Model) trimTranscript() {
	if len(m.messages) <= maxTranscriptMessages {
		return
	}
	drop := len(m.messages) - maxTranscriptMessages
	m.messages = append([]message(nil), m.messages[drop:]...)
	m.assistantIdx, m.reasoningIdx = -1, -1
	m.toolIdx = map[string]int{}
}

// Model is the bubbletea application model.
type Model struct {
	opts Options

	width  int
	height int
	ready  bool

	vp viewport.Model
	ta textarea.Model

	messages     []message
	assistantIdx int
	reasoningIdx int
	toolIdx      map[string]int

	// follow keeps the transcript pinned to the newest content. It is cleared
	// only when the user scrolls up explicitly and restored by End or by
	// sending a new turn/command.
	follow           bool
	agentMode        string
	pendingAgentMode string

	session   *warden.Session
	starting  bool
	streaming bool
	status    string
	errText   string
	canRetry  bool

	snap warden.Snapshot
	gw   gateway.Stats

	showSidebar bool
	quitting    bool
	lastStep    string
	lastRender  time.Time
	dirty       bool
	debug       *os.File
}

// Run starts the interactive interface. It returns when the user quits.
func Run(ctx context.Context, opts Options) error {
	if opts.Cfg == nil || opts.Runner == nil {
		return errors.New("interactive mode: missing runtime")
	}
	if !opts.Cfg.Run.Auto() {
		return errors.New("interactive mode currently requires run.auto_approve: true (interactive permissions are a later phase)")
	}
	if opts.Runner.GatewayURL == "" {
		return errors.New("interactive mode: gateway is not configured")
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	opts.Context = runCtx

	ta := textarea.New()
	ta.Placeholder = "Ask open-warden to do something…"
	ta.Prompt = "> "
	ta.CharLimit = 0
	ta.ShowLineNumbers = false
	ta.SetHeight(5)
	ta.MaxHeight = 10
	ta.Focus()
	// Ctrl+J is the reliable terminal newline (LF). Alt+Enter and Shift+Enter
	// are accepted too when the terminal reports them; plain Enter sends.
	ta.KeyMap.InsertNewline.SetKeys("ctrl+j", "alt+enter", "shift+enter")
	opts.Warden.AgentMode = "agent"

	m := &Model{
		opts:         opts,
		ta:           ta,
		vp:           viewport.New(0, 0),
		assistantIdx: -1,
		reasoningIdx: -1,
		toolIdx:      map[string]int{},
		status:       "idle",
		showSidebar:  true,
		follow:       true,
		agentMode:    "agent",
	}
	// Fallback size: script/PTY harnesses sometimes do not report a window
	// size. A real WindowSizeMsg overrides this immediately.
	m.width, m.height, m.ready = 80, 24, true
	m.resize()
	if path := os.Getenv("WARDEN_TUI_DEBUG"); path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			m.debug = f
			defer f.Close()
		}
	}
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(runCtx))
	final, err := p.Run()
	if fm, ok := final.(*Model); ok {
		fm.close()
	}
	return err
}

func (m *Model) close() {
	if m.session != nil {
		_ = m.session.Close()
		m.session = nil
	}
	if m.debug != nil {
		_ = m.debug.Close()
		m.debug = nil
	}
}

func (m *Model) dbg(format string, args ...any) {
	if m.debug == nil {
		return
	}
	fmt.Fprintf(m.debug, format+"\n", args...)
}

func (m *Model) Init() tea.Cmd {
	return tick()
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func waitEvent(ch <-chan warden.SessionEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return eventMsg{ev: ev}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width <= 0 || msg.Height <= 0 {
			return m, nil
		}
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.resize()
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		m.follow = m.vp.AtBottom()
		return m, cmd
	case agentModeMsg:
		if msg.err != nil {
			m.addError("mode switch: " + msg.err.Error())
			return m, nil
		}
		m.agentMode = msg.mode
		m.opts.Warden.AgentMode = msg.mode
		m.addNotice(agentModeNotice(msg.mode))
		return m, nil
	case sessionStartedMsg:
		m.starting = false
		if msg.err != nil {
			m.dbg("start error: %v", msg.err)
			m.streaming = false
			m.status = "error"
			m.addError(msg.err.Error())
			return m, nil
		}
		m.dbg("session started id=%s", msg.session.ID)
		m.session = msg.session
		m.streaming = true
		m.status = "streaming"
		m.canRetry = false
		return m, waitEvent(m.session.Events())
	case sentMsg:
		if msg.err != nil {
			m.streaming = false
			m.status = "error"
			m.addError(msg.err.Error())
		}
		return m, nil
	case commandDoneMsg:
		if msg.err != nil {
			m.addError(msg.err.Error())
		} else if msg.text != "" {
			m.addNotice(msg.text)
		}
		return m, nil
	case eventMsg:
		if m.session == nil {
			m.dbg("event with nil session: %s", msg.ev.Kind)
			return m, nil
		}
		m.dbg("event %s session=%s want=%s text=%q toolsession=%q", msg.ev.Kind, msg.ev.SessionID, m.session.ID, msg.ev.Text, msg.ev.ToolID)
		if msg.ev.SessionID != "" && msg.ev.SessionID != m.session.ID {
			return m, waitEvent(m.session.Events())
		}
		m.handleEvent(msg.ev)
		m.refresh()
		cmds := []tea.Cmd{waitEvent(m.session.Events())}
		if !m.streaming && m.pendingAgentMode != "" && m.session != nil {
			mode := m.pendingAgentMode
			m.pendingAgentMode = ""
			if cmd := m.requestAgentMode(mode); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...)
	case tickMsg:
		m.refresh()
		if m.dirty {
			m.dirty = false
			m.render()
		}
		return m, tick()
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		if m.session != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = m.session.Interrupt(ctx)
			cancel()
		}
		return m, tea.Quit
	case "esc":
		if m.streaming && m.session != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = m.session.Interrupt(ctx)
			cancel()
			m.status = "interrupting"
		}
		return m, nil
	case "ctrl+b":
		m.showSidebar = !m.showSidebar
		m.resize()
		return m, nil
	case "ctrl+l":
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.toolIdx = map[string]int{}
		m.follow = true
		m.render()
		return m, nil
	case "shift+tab":
		return m, m.requestAgentMode(nextAgentMode(m.agentMode))
	case "ctrl+r":
		if m.canRetry && m.session != nil && !m.streaming {
			m.streaming = true
			m.status = "streaming"
			m.canRetry = false
			return m, func() tea.Msg { return sentMsg{err: m.session.Retry(m.opts.Context)} }
		}
		return m, nil
	case "enter":
		if m.starting || m.streaming {
			return m, nil
		}
		return m, m.submit()
	case "home":
		m.vp.GotoTop()
		m.follow = m.vp.AtBottom()
		return m, nil
	case "end":
		m.vp.GotoBottom()
		m.follow = true
		return m, nil
	case "pgup", "pgdown", "ctrl+u", "ctrl+d":
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		m.follow = m.vp.AtBottom()
		return m, cmd
	case "shift+up":
		m.vp.ScrollUp(1)
		m.follow = m.vp.AtBottom()
		return m, nil
	case "shift+down":
		m.vp.ScrollDown(1)
		m.follow = m.vp.AtBottom()
		return m, nil
	default:
		var cmd tea.Cmd
		m.ta, cmd = m.ta.Update(msg)
		m.resizeInput()
		return m, cmd
	}
}

func nextAgentMode(mode string) string {
	if mode == "plan" {
		return "agent"
	}
	return "plan"
}

func agentModeNotice(mode string) string {
	if mode == "plan" {
		return "plan mode: file edits are denied · /agent or shift+tab to allow"
	}
	return "agent mode: file edits are allowed"
}

// requestAgentMode switches the engine's primary agent. Without a live session
// the choice is stored for the next session; with a session the switch is sent
// to the engine and confirmed asynchronously.
func (m *Model) requestAgentMode(mode string) tea.Cmd {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "build" {
		mode = "agent"
	}
	if mode != "plan" && mode != "agent" {
		m.addError("mode must be plan or agent")
		return nil
	}
	if mode == m.agentMode {
		m.addNotice("mode is already " + mode)
		return nil
	}
	if m.session == nil {
		m.agentMode = mode
		m.opts.Warden.AgentMode = mode
		m.addNotice(agentModeNotice(mode))
		return nil
	}
	if m.streaming || m.starting {
		m.pendingAgentMode = mode
		m.addNotice("mode change queued; applies after the current turn")
		return nil
	}
	return func() tea.Msg {
		return agentModeMsg{mode: mode, err: m.session.SetAgentMode(m.opts.Context, mode)}
	}
}

func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.ta.Value())
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "/") {
		return m.command(text)
	}
	m.trimTranscript()
	m.ta.Reset()
	m.ta.SetHeight(5)
	m.messages = append(m.messages, message{role: roleUser, text: text})
	m.assistantIdx, m.reasoningIdx = -1, -1
	m.canRetry = false
	m.follow = true
	m.opts.Warden.AgentMode = m.agentMode
	m.resizeInput()
	m.render()
	m.dbg("submit %q session=%v", text, m.session != nil)

	if m.session == nil {
		m.starting = true
		m.status = "starting"
		return func() tea.Msg {
			sess, err := m.opts.Runner.StartSession(m.opts.Context, m.opts.Warden)
			if err != nil {
				return sessionStartedMsg{err: err}
			}
			if err := sess.Send(m.opts.Context, text); err != nil {
				_ = sess.Close()
				return sessionStartedMsg{err: err}
			}
			return sessionStartedMsg{session: sess}
		}
	}
	m.streaming = true
	m.status = "streaming"
	return func() tea.Msg {
		return sentMsg{err: m.session.Send(m.opts.Context, text)}
	}
}

func (m *Model) command(line string) tea.Cmd {
	fields := strings.Fields(line)
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	m.follow = true
	switch cmd {
	case "/quit", "/q", "/exit":
		m.quitting = true
		return tea.Quit
	case "/help", "/?":
		m.addNotice(strings.Join([]string{
			"commands: /model <alias> · /budget <usd> · /cost · /context · /clear · /new · /quit",
			"modes: /plan (edits denied) · /agent (edits allowed) · shift+tab toggles",
			"scroll: pgup/pgdown · ctrl+u/ctrl+d half page · shift+up/down line · home/end · mouse wheel",
			"input: enter sends · ctrl+j / alt+enter newline (shift+enter when the terminal reports it)",
		}, "\n"))
		return nil
	case "/plan":
		return m.requestAgentMode("plan")
	case "/agent", "/build":
		return m.requestAgentMode("agent")
	case "/mode":
		if arg == "" {
			m.addNotice("mode: " + m.agentMode)
			return nil
		}
		return m.requestAgentMode(arg)
	case "/context":
		dir := economy.ContextDir(m.opts.Cfg.StateFile)
		entries, err := economy.LastEntries(dir, 8)
		if err != nil {
			m.addError(err.Error())
			return nil
		}
		if len(entries) == 0 {
			m.addNotice("no compacted tool outputs recorded")
			return nil
		}
		var b strings.Builder
		b.WriteString("compacted tool outputs")
		for _, e := range entries {
			when := e.Time
			if len(when) >= 19 {
				when = when[11:19]
			}
			fmt.Fprintf(&b, "\n%s %s %s %s", when, e.Tool, formatBytes(int64(e.Bytes)), truncateOneLine(e.Path, 60))
		}
		m.addNotice(b.String())
		return nil
	case "/clear":
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.toolIdx = map[string]int{}
		m.render()
		return nil
	case "/cost", "/report":
		m.addNotice(m.costSummary())
		return nil
	case "/model":
		if arg == "" {
			m.addNotice("current model: " + m.currentModel())
			return nil
		}
		if m.streaming || m.starting {
			m.addNotice("wait for the current turn to finish before switching models")
			return nil
		}
		if m.session == nil {
			m.opts.Warden.Model = arg
			m.addNotice("model set to " + arg + " for the next session")
			return nil
		}
		return func() tea.Msg {
			return commandDoneMsg{text: "model set to " + arg, err: m.session.SetModel(m.opts.Context, arg)}
		}
	case "/budget":
		if arg == "" {
			m.addNotice(fmt.Sprintf("current budget: $%.2f", m.budget()))
			return nil
		}
		v, err := strconv.ParseFloat(arg, 64)
		if err != nil || v < 0 {
			m.addError("usage: /budget <usd>")
			return nil
		}
		m.opts.Warden.Budget = v
		if m.session != nil {
			m.session.SetBudget(v)
		}
		m.addNotice(fmt.Sprintf("budget set to $%.2f", v))
		return nil
	case "/new":
		old := m.session
		m.session = nil
		m.pendingAgentMode = ""
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.toolIdx = map[string]int{}
		m.streaming, m.starting, m.canRetry = false, false, false
		m.status = "idle"
		m.render()
		if old != nil {
			return func() tea.Msg {
				_ = old.Close()
				return commandDoneMsg{text: "new session"}
			}
		}
		return nil
	default:
		m.addError("unknown command " + cmd + " (try /help)")
		return nil
	}
}

func (m *Model) handleEvent(ev warden.SessionEvent) {
	switch ev.Kind {
	case warden.EventTextStart:
		m.assistantIdx = -1
	case warden.EventTextDelta:
		if m.assistantIdx < 0 || m.assistantIdx >= len(m.messages) || m.messages[m.assistantIdx].role != roleAssistant {
			m.messages = append(m.messages, message{role: roleAssistant})
			m.assistantIdx = len(m.messages) - 1
		}
		m.messages[m.assistantIdx].text += ev.Text
	case warden.EventTextEnd:
		if m.assistantIdx < 0 || m.assistantIdx >= len(m.messages) || m.messages[m.assistantIdx].role != roleAssistant {
			m.messages = append(m.messages, message{role: roleAssistant, text: ev.Text})
			m.assistantIdx = len(m.messages) - 1
		} else if ev.Text != "" {
			m.messages[m.assistantIdx].text = ev.Text
		}
	case warden.EventReasoningStart:
		m.reasoningIdx = -1
	case warden.EventReasoningDelta:
		if m.reasoningIdx < 0 || m.reasoningIdx >= len(m.messages) || m.messages[m.reasoningIdx].role != roleReasoning {
			m.messages = append(m.messages, message{role: roleReasoning})
			m.reasoningIdx = len(m.messages) - 1
		}
		m.messages[m.reasoningIdx].text += ev.Text
	case warden.EventReasoningEnd:
		if m.reasoningIdx < 0 {
			m.messages = append(m.messages, message{role: roleReasoning, text: ev.Text})
			m.reasoningIdx = len(m.messages) - 1
		} else if ev.Text != "" {
			m.messages[m.reasoningIdx].text = ev.Text
		}
	case warden.EventToolStart:
		if ev.ToolID != "" {
			if idx, ok := m.toolIdx[ev.ToolID]; ok {
				m.messages[idx].toolName = ev.ToolName
				m.messages[idx].toolStatus = "running"
				break
			}
		}
		m.messages = append(m.messages, message{
			role: roleTool, toolID: ev.ToolID, toolName: ev.ToolName, toolStatus: "running",
		})
		if ev.ToolID != "" {
			m.toolIdx[ev.ToolID] = len(m.messages) - 1
		}
	case warden.EventToolInput, warden.EventToolCall:
		if idx, ok := m.toolIdx[ev.ToolID]; ok {
			m.messages[idx].toolInput = ev.ToolInput
		}
	case warden.EventToolSuccess:
		if idx, ok := m.toolIdx[ev.ToolID]; ok {
			m.messages[idx].toolStatus = "ok"
			m.messages[idx].text = ev.Text
		}
	case warden.EventToolFailed:
		if idx, ok := m.toolIdx[ev.ToolID]; ok {
			m.messages[idx].toolStatus = "failed"
			m.messages[idx].text = ev.Text
		}
	case warden.EventStepStarted:
		m.status = "thinking"
		if ev.Model != "" {
			m.lastStep = ev.Model
		}
	case warden.EventStepEnded:
		m.status = "streaming"
		m.lastStep = fmt.Sprintf("$%.4f · %s", ev.Cost, formatTokens(ev.Tokens.Output)+" out")
	case warden.EventExecutionStart:
		m.streaming = true
		m.status = "streaming"
	case warden.EventExecutionOK:
		m.streaming = false
		m.status = "idle"
		m.canRetry = false
	case warden.EventExecutionFailed:
		m.streaming = false
		m.status = "error"
		m.canRetry = true
		m.addError(ev.Err)
	case warden.EventInterrupted:
		m.streaming = false
		m.status = "interrupted"
		m.addNotice("turn interrupted")
	case warden.EventBudget:
		m.streaming = false
		m.status = "budget_exceeded"
		m.canRetry = false
		m.addError(ev.Text)
	case warden.EventNotice:
		m.addNotice(ev.Text)
	}
	delta := ev.Kind == warden.EventTextDelta || ev.Kind == warden.EventReasoningDelta
	m.maybeRender(!delta)
}

func (m *Model) maybeRender(force bool) {
	if !force && time.Since(m.lastRender) < 50*time.Millisecond {
		m.dirty = true
		return
	}
	m.lastRender = time.Now()
	m.dirty = false
	m.render()
}

func (m *Model) refresh() {
	if m.session == nil {
		return
	}
	m.snap = m.session.Snapshot()
	m.gw = m.session.GatewayStats(m.opts.Gateway)
	if !m.starting {
		switch m.snap.Status {
		case "idle", "error", "interrupted", "budget_exceeded":
			if m.streaming && m.snap.Status != "streaming" {
				m.streaming = false
			}
		}
	}
}

func (m *Model) addNotice(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.messages = append(m.messages, message{role: roleNotice, text: text})
	m.render()
}

func (m *Model) addError(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.messages = append(m.messages, message{role: roleError, text: text})
	m.render()
}

func (m *Model) currentModel() string {
	if m.snap.Model != "" {
		return m.snap.Model
	}
	if m.opts.Warden.Model != "" {
		return m.opts.Warden.Model
	}
	return m.opts.Cfg.Model
}

func (m *Model) budget() float64 {
	if m.snap.Budget > 0 {
		return m.snap.Budget
	}
	if m.opts.Warden.Budget > 0 {
		return m.opts.Warden.Budget
	}
	return m.opts.Cfg.Budget
}

func (m *Model) costSummary() string {
	cost := m.snap.Cost
	if cost == 0 && m.snap.Usage != nil {
		cost = m.snap.Usage.Total.Cost
	}
	var b strings.Builder
	fmt.Fprintf(&b, "session %s · %s · cost $%.6f", shortID(m.snap.SessionID), m.snap.Model, cost)
	if u := m.snap.Usage; u != nil {
		fmt.Fprintf(&b, "\ntokens: in %s out %s reasoning %s cache r/w %s/%s",
			formatTokens(u.Total.Input), formatTokens(u.Total.Output),
			formatTokens(u.Total.Reasoning), formatTokens(u.Total.CacheRead), formatTokens(u.Total.CacheWrite))
		fmt.Fprintf(&b, "\nrequests %d · sessions %d", u.Total.Requests, u.Sessions)
	}
	return b.String()
}
