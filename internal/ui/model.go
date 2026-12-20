package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"

	"github.com/esdras-schonevald/open-warden/internal/balance"
	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/skills"
	"github.com/esdras-schonevald/open-warden/internal/state"
	"github.com/esdras-schonevald/open-warden/internal/update"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

// Options configure the interactive interface.
type Options struct {
	Runner              *warden.Runner
	Cfg                 *config.Config
	Gateway             *gateway.Server
	Warden              warden.Options
	Version             string
	Logo                bool
	Context             context.Context
	Ephemeral           bool
	ExplicitModel       bool
	ExplicitBudget      bool
	ExplicitPermissions bool
}

type role int

const (
	roleUser role = iota
	roleAssistant
	roleReasoning
	roleTool
	roleToolSummary
	roleCommand
	roleNotice
	roleError
)

type message struct {
	role       role
	text       string
	delivery   string
	queueID    uint64
	toolID     string
	toolName   string
	toolInput  string
	toolStatus string

	// Assistant messages are markdown. complete marks the end of a streamed
	// block; rendered/renderedWidth cache the terminal rendering for the last
	// width, so a resize or a new delta invalidates it.
	complete      bool
	rendered      string
	renderedWidth int
}

type sessionStartedMsg struct {
	session *warden.Session
	err     error
}

type sentMsg struct {
	err    error
	queued []queuedPrompt
}
type workdirMsg struct {
	dir      string
	err      error
	newStore *state.SessionStore
}
type interruptMsg struct{ err error }
type commandDoneMsg struct {
	text string
	err  error
}
type eventMsg struct{ ev warden.SessionEvent }
type agentModeMsg struct {
	mode string
	err  error
}
type balanceMsg struct {
	snap  balance.Snapshot
	err   error
	model string
}
type updateMsg struct {
	info   update.Info
	err    error
	forced bool
}
type updateInstallMsg struct {
	path    string
	cleanup func()
	err     error
}
type updateDoneMsg struct {
	target string
	err    error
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
	m.toolDetails = nil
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
	toolDetails  []message
	toolIdx      map[string]int
	turn         *turnTools
	queue        []queuedPrompt
	nextQueueID  uint64

	// follow keeps the transcript pinned to the newest content. It is cleared
	// only when the user scrolls up explicitly and restored by End or by
	// sending a new turn/command.
	follow           bool
	agentMode        string
	pendingAgentMode string

	interaction          *warden.Interaction
	interactionQueue     []*warden.Interaction
	interactionClickRows map[int]string
	interactionBaseY     int
	permissionMode       string

	reviewCommitting  bool
	reviewError       string
	reviewScroll      int
	reviewPendingForm string

	session    *warden.Session
	store      *state.SessionStore
	persistent bool
	starting   bool
	streaming  bool
	status     string
	errText    string
	canRetry   bool

	snap warden.Snapshot
	gw   gateway.Stats

	// balance is the provider credit reading. baseBudget stores the explicit
	// budget from flags/config; effectiveBudget combines both.
	balance    balance.Snapshot
	balanceErr string
	balanceFor string
	baseBudget float64

	updateInfo     update.Info
	updateErr      string
	updateChecked  bool
	updateChecking bool
	updateNotified bool
	pendingUpdate  bool

	showSidebar bool
	details     bool
	copyMode    bool
	quitting    bool
	lastStep    string
	lastRender  time.Time
	dirty       bool
	debug       *os.File

	// md renders assistant markdown. It is rebuilt only when the transcript
	// width changes.
	md      *glamour.TermRenderer
	mdWidth int
}

// Run starts the interactive interface. It returns when the user quits.
func Run(ctx context.Context, opts Options) error {
	if opts.Cfg == nil || opts.Runner == nil {
		return errors.New("interactive mode: missing runtime")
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
	if opts.Warden.PermissionMode == "" && opts.Cfg != nil {
		opts.Warden.PermissionMode = opts.Cfg.Permissions.Mode
	}
	opts.Warden.PermissionMode = warden.NormalizePermissionMode(opts.Warden.PermissionMode)

	m := &Model{
		opts:           opts,
		ta:             ta,
		vp:             viewport.New(0, 0),
		assistantIdx:   -1,
		reasoningIdx:   -1,
		toolIdx:        map[string]int{},
		status:         "idle",
		showSidebar:    true,
		follow:         true,
		agentMode:      "agent",
		permissionMode: opts.Warden.PermissionMode,
	}
	m.baseBudget = opts.Warden.Budget
	if m.baseBudget <= 0 && opts.Cfg != nil {
		m.baseBudget = opts.Cfg.Budget
	}
	// Fallback size: script/PTY harnesses sometimes do not report a window
	// size. A real WindowSizeMsg overrides this immediately.
	m.width, m.height, m.ready = 80, 24, true
	m.resize()
	if err := m.bootstrapPersistence(); err != nil {
		m.releasePersistence()
		return err
	}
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
		if m.persistent {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			if err := m.session.PrepareExit(ctx); err != nil {
				m.dbg("exit compaction: %v", err)
			}
			cancel()
			m.persistSession()
		}
		_ = m.session.Close()
		m.session = nil
	}
	m.releasePersistence()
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
	cmds := []tea.Cmd{tick(), m.updateCmd(false)}
	if cmd := m.balanceCmd(m.currentModel()); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.session != nil {
		cmds = append(cmds, waitEvent(m.session.Events()))
	}
	return tea.Batch(cmds...)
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
		if m.reviewActive() {
			if msg.Action == tea.MouseActionPress {
				switch msg.Button {
				case tea.MouseButtonWheelUp:
					m.scrollReview(-3)
					return m, nil
				case tea.MouseButtonWheelDown:
					m.scrollReview(3)
					return m, nil
				}
			}
			leftClick := (msg.Action == tea.MouseActionPress || msg.Action == tea.MouseActionRelease) &&
				(msg.Button == tea.MouseButtonLeft || (msg.Action == tea.MouseActionRelease && msg.Button == tea.MouseButtonNone))
			if leftClick {
				if cmd, ok := m.handleInteractionClick(msg.X, msg.Y); ok {
					return m, cmd
				}
			}
			return m, nil
		}
		leftClick := (msg.Action == tea.MouseActionPress || msg.Action == tea.MouseActionRelease) &&
			(msg.Button == tea.MouseButtonLeft || (msg.Action == tea.MouseActionRelease && msg.Button == tea.MouseButtonNone))
		if leftClick {
			if msg.Action == tea.MouseActionPress && m.jumpBarClicked(msg.Y) {
				m.jumpToLatest()
				return m, nil
			}
			if cmd, ok := m.handleInteractionClick(msg.X, msg.Y); ok {
				return m, cmd
			}
		}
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
		m.persistSession()
		m.addNotice(agentModeNotice(msg.mode))
		return m, nil
	case sessionStartedMsg:
		m.starting = false
		if msg.err != nil {
			m.dbg("start error: %v", msg.err)
			m.streaming = false
			m.status = "error"
			m.resetTurn()
			m.addError(msg.err.Error())
			return m, nil
		}
		m.dbg("session started id=%s", msg.session.ID)
		m.session = msg.session
		m.streaming = true
		m.status = "streaming"
		m.canRetry = false
		m.persistSession()
		return m, waitEvent(m.session.Events())
	case sentMsg:
		if msg.err != nil {
			if len(msg.queued) > 0 {
				m.queue = append(append([]queuedPrompt(nil), msg.queued...), m.queue...)
			}
			m.streaming = false
			m.status = "error"
			m.finishTurn("error")
			m.addError(msg.err.Error())
		} else if len(msg.queued) > 0 {
			ids := make([]uint64, 0, len(msg.queued))
			for _, q := range msg.queued {
				ids = append(ids, q.id)
			}
			m.markDelivery(ids, "sent")
			m.render()
		}
		return m, nil
	case interruptMsg:
		if msg.err != nil {
			if m.streaming && m.status == "interrupting" {
				m.status = "streaming"
			}
			m.addError("interrupt: " + msg.err.Error())
		}
		return m, nil
	case reviewCommitMsg:
		m.handleReviewCommitResult(msg)
		return m, nil
	case commandDoneMsg:
		if msg.err != nil {
			m.addError(msg.err.Error())
		} else if msg.text != "" {
			m.addNotice(msg.text)
		}
		m.persistSession()
		return m, nil
	case workdirMsg:
		if msg.err != nil {
			m.addError("workdir: " + msg.err.Error())
			return m, nil
		}
		m.opts.Warden.Workdir = msg.dir
		m.snap.Workdir = msg.dir
		if m.store != nil && msg.newStore != nil {
			old := m.store
			_ = old.Remove()
			_ = old.Unlock()
			m.store = msg.newStore
			m.persistSession()
		}
		m.addNotice("workdir set to " + msg.dir)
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
		if isTerminalEvent(msg.ev.Kind) {
			m.refresh()
		}
		m.handleEvent(msg.ev)
		m.refresh()
		if isTerminalEvent(msg.ev.Kind) || msg.ev.Kind == warden.EventNotice {
			m.persistSession()
		}
		cmds := []tea.Cmd{waitEvent(m.session.Events())}
		if !m.streaming && len(m.queue) > 0 && m.session != nil {
			if cmd := m.startQueuedTurn(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if !m.streaming && m.pendingAgentMode != "" && m.session != nil {
			mode := m.pendingAgentMode
			m.pendingAgentMode = ""
			if cmd := m.requestAgentMode(mode); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...)
	case updateMsg:
		if !msg.forced && (m.updateChecked || m.pendingUpdate) {
			return m, nil
		}
		m.updateChecking = false
		m.updateChecked = true
		if msg.err != nil && msg.info.Latest == "" {
			m.updateErr = msg.err.Error()
			if m.pendingUpdate {
				m.pendingUpdate = false
				m.addError("update check: " + msg.err.Error())
			}
			return m, nil
		}
		m.updateErr = ""
		m.updateInfo = msg.info
		if msg.info.Available && !m.updateNotified {
			m.updateNotified = true
			m.addNotice(fmt.Sprintf("update available: %s · /update", msg.info.Latest))
		}
		if m.pendingUpdate {
			m.pendingUpdate = false
			if msg.info.Available {
				return m, m.startUpdate()
			}
			if msg.info.Dev {
				m.addNotice("development build; update check skipped")
			} else {
				m.addNotice("warden is up to date")
			}
		}
		return m, nil
	case updateInstallMsg:
		if msg.err != nil {
			if msg.cleanup != nil {
				msg.cleanup()
			}
			m.addError("update: " + msg.err.Error())
			return m, nil
		}
		cleanup := msg.cleanup
		target := m.updateInfo.Latest
		cmd := exec.Command("sudo", "zypper", "--no-gpg-checks", "--non-interactive", "install", msg.path)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
			if cleanup != nil {
				cleanup()
			}
			return updateDoneMsg{target: target, err: err}
		})
	case updateDoneMsg:
		if msg.err != nil {
			m.addError("update: " + msg.err.Error())
			return m, nil
		}
		m.updateInfo.Available = false
		m.addNotice("updated to " + msg.target + "; restart warden to use the new version")
		return m, nil
	case balanceMsg:
		if msg.err != nil {
			m.balanceErr = msg.err.Error()
			m.balance = balance.Snapshot{}
			m.balanceFor = msg.model
			m.dbg("balance %s: %v", msg.model, msg.err)
			return m, nil
		}
		m.balance = msg.snap
		m.balanceErr = ""
		m.balanceFor = msg.model
		if m.baseBudget > 0 && msg.snap.Available && msg.snap.Amount < m.baseBudget {
			m.addNotice(fmt.Sprintf("provider balance $%.4f is below the $%.2f budget; using the balance as the session limit", msg.snap.Amount, m.baseBudget))
		}
		m.applyEffectiveBudget()
		return m, nil
	case tickMsg:
		m.refresh()
		if m.dirty || m.turn != nil {
			m.dirty = false
			m.render()
		}
		return m, tick()
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.reviewActive() {
		switch msg.String() {
		case "enter":
			return m, m.startReviewCommit()
		case "up", "k", "shift+up":
			m.scrollReview(-1)
			return m, nil
		case "down", "j", "shift+down":
			m.scrollReview(1)
			return m, nil
		case "pgup":
			m.scrollReview(-max(1, m.reviewVisibleHeight()-1))
			return m, nil
		case "pgdown":
			m.scrollReview(max(1, m.reviewVisibleHeight()-1))
			return m, nil
		case "home":
			m.scrollReview(-1 << 30)
			return m, nil
		case "end":
			m.scrollReview(1 << 30)
			return m, nil
		case "esc":
			if m.session != nil {
				m.status = "interrupting"
				return m, m.interruptCmd()
			}
			return m, nil
		case "ctrl+c", "f2":
			// Fall through to the global key handling below.
		default:
			return m, nil
		}
	}
	if m.interaction != nil {
		key := msg.String()
		switch m.interaction.Kind {
		case "permission":
			if key == "enter" {
				return m, m.answerPermission(true)
			}
			if key == "esc" {
				return m, m.answerPermission(false)
			}
		case "question":
			if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
				idx := int(key[0] - '1')
				if idx < len(m.interaction.Options) {
					return m, m.answerInteractionOption(idx)
				}
			}
			if !m.interaction.AllowText && key != "esc" && key != "ctrl+c" && key != "enter" && key != "f2" {
				return m, nil
			}
		}
	}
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
			m.status = "interrupting"
			return m, m.interruptCmd()
		}
		return m, nil
	case "ctrl+b":
		m.showSidebar = !m.showSidebar
		m.resize()
		return m, nil
	case "ctrl+g":
		next := "guarded"
		if m.currentPermissionMode() == "guarded" {
			next = "open"
		}
		if err := m.setPermissionMode(next); err != nil {
			m.addError("permissions: " + err.Error())
			return m, nil
		}
		m.addNotice(permissionModeNotice(next))
		return m, nil
	case "f2":
		m.copyMode = !m.copyMode
		if m.copyMode {
			m.addNotice("copy mode: drag to select text · f2 restores mouse")
			return m, tea.DisableMouse
		}
		m.addNotice("mouse mode: click, wheel and buttons enabled · f2 copy mode")
		return m, tea.EnableMouseCellMotion
	case "ctrl+o":
		m.details = !m.details
		m.render()
		return m, nil
	case "ctrl+l":
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.queue = nil
		m.resetTurn()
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
			m.beginTurn()
			return m, func() tea.Msg { return sentMsg{err: m.session.Retry(m.opts.Context)} }
		}
		return m, nil
	case "enter":
		if m.interaction != nil {
			return m, m.submitInteraction()
		}
		if m.starting || m.streaming || len(m.queue) > 0 {
			return m, m.submitQueued()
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

// jumpBarY is the terminal row of the clickable "jump to latest" status
// line: one header row plus the body viewport.
func (m *Model) jumpBarY() int {
	if !m.ready || m.width < 60 || m.height < 15 || len(m.messages) == 0 || m.follow {
		return -1
	}
	return 1 + m.vp.Height
}

func (m *Model) jumpBarClicked(y int) bool {
	bar := m.jumpBarY()
	return bar >= 0 && y == bar
}

func (m *Model) jumpToLatest() {
	m.vp.GotoBottom()
	m.follow = true
	m.render()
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

func (m *Model) resetInput() {
	m.ta.Reset()
	m.ta.SetHeight(5)
	m.resizeInput()
}

func (m *Model) runCommand(text string) tea.Cmd {
	m.resetInput()
	m.follow = true
	m.appendTranscript(message{role: roleCommand, text: text})
	cmd := m.command(text)
	m.render()
	return cmd
}

func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.ta.Value())
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "/") {
		return m.runCommand(text)
	}
	m.trimTranscript()
	m.resetInput()
	m.messages = append(m.messages, message{role: roleUser, text: text})
	m.assistantIdx, m.reasoningIdx = -1, -1
	m.canRetry = false
	m.beginTurn()
	m.follow = true
	m.opts.Warden.AgentMode = m.agentMode
	m.resizeInput()
	m.render()
	m.dbg("submit %q session=%v", text, m.session != nil)

	if m.session == nil {
		m.starting = true
		m.status = "starting"
		m.opts.Warden.PermissionMode = m.currentPermissionMode()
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
			"commands: /model <alias> · /workdir [path] · /permissions [open|guarded] · /budget <usd> · /balance · /cost · /context · /skills · /details · /cancel · /update · /clear · /new · /quit",
			"modes: /plan (edits denied) · /agent (edits allowed) · shift+tab toggles · ctrl+g toggles permissions",
			"details: ctrl+o toggles reasoning and tool input/output",
			"scroll: pgup/pgdown · ctrl+u/ctrl+d half page · shift+up/down line · home/end · mouse wheel",
			"copy: f2 releases the mouse for native terminal selection; f2 again restores click/wheel",
			"input: enter sends · ctrl+j / alt+enter newline (shift+enter when the terminal reports it)",
		}, "\n"))
		return nil
	case "/plan":
		return m.requestAgentMode("plan")
	case "/agent", "/build":
		return m.requestAgentMode("agent")
	case "/cancel":
		return m.cancelInteraction()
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
	case "/skills":
		m.addNotice(m.skillSummary())
		return nil
	case "/details", "/verbose":
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "", "toggle":
			m.details = !m.details
		case "on", "true", "1":
			m.details = true
		case "off", "false", "0":
			m.details = false
		default:
			m.addError("usage: /details [on|off]")
			return nil
		}
		m.render()
		m.addNotice("details: " + m.detailsLabel())
		return nil
	case "/clear":
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.queue = nil
		m.resetTurn()
		m.render()
		return nil
	case "/cost", "/report":
		m.addNotice(m.costSummary())
		return nil
	case "/workdir":
		if arg == "" {
			m.addNotice("workdir: " + m.currentWorkdir())
			return nil
		}
		if m.streaming || m.starting {
			m.addNotice("wait for the current turn to finish before switching workdir")
			return nil
		}
		canonical, err := warden.NormalizeWorkdir(warden.ResolvePath(arg, m.currentWorkdir()), m.currentWorkdir())
		if err != nil {
			m.addError("workdir: " + err.Error())
			return nil
		}
		if m.session == nil {
			if m.store != nil {
				targetStore := state.NewSessionStore(m.opts.Cfg.StateFile, canonical)
				if has, _ := targetStore.HasRecord(); has {
					m.addNotice("workdir refused: destination already has a persisted session")
					return nil
				}
				locked, err := targetStore.Lock()
				if err != nil {
					m.addError("workdir: " + err.Error())
					return nil
				}
				if !locked {
					m.addNotice("workdir refused: destination is in use by another TUI")
					return nil
				}
				old := m.store
				_ = old.Remove()
				_ = old.Unlock()
				m.store = targetStore
			}
			m.opts.Warden.Workdir = canonical
			m.snap.Workdir = canonical
			m.addNotice("workdir set to " + canonical)
			return nil
		}
		var targetStore *state.SessionStore
		if m.store != nil {
			targetStore = state.NewSessionStore(m.opts.Cfg.StateFile, canonical)
			if has, _ := targetStore.HasRecord(); has {
				m.addNotice("workdir refused: destination already has a persisted session")
				return nil
			}
			locked, err := targetStore.Lock()
			if err != nil {
				m.addError("workdir: " + err.Error())
				return nil
			}
			if !locked {
				m.addNotice("workdir refused: destination is in use by another TUI")
				return nil
			}
		}
		sess := m.session
		base := m.opts.Context
		if base == nil {
			base = context.Background()
		}
		return func() tea.Msg {
			dir, err := sess.MoveWorkdir(base, canonical)
			if err != nil && targetStore != nil {
				_ = targetStore.Unlock()
				targetStore = nil
			}
			return workdirMsg{dir: dir, err: err, newStore: targetStore}
		}
	case "/permissions", "/guard":
		mode := strings.ToLower(strings.TrimSpace(arg))
		if mode == "" {
			m.addNotice("permissions: " + m.currentPermissionMode() + " (open|guarded) · ctrl+g toggles")
			return nil
		}
		if mode != "open" && mode != "guarded" {
			m.addError("usage: /permissions [open|guarded]")
			return nil
		}
		if err := m.setPermissionMode(mode); err != nil {
			m.addError("permissions: " + err.Error())
			return nil
		}
		m.addNotice(permissionModeNotice(mode))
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
			m.addNotice(fmt.Sprintf("current limit: $%.2f (%s)", m.budget(), m.limitSource()))
			return nil
		}
		v, err := strconv.ParseFloat(arg, 64)
		if err != nil || v < 0 {
			m.addError("usage: /budget <usd>")
			return nil
		}
		m.baseBudget = v
		m.opts.Warden.Budget = v
		m.applyEffectiveBudget()
		m.persistSession()
		m.addNotice(fmt.Sprintf("budget set to $%.2f (limit %s $%.2f)", v, m.limitSource(), m.budget()))
		return nil
	case "/update":
		if m.streaming || m.starting {
			m.addNotice("wait for the current turn to finish before updating")
			return nil
		}
		m.pendingUpdate = true
		m.updateChecking = true
		m.addNotice("checking for updates…")
		return m.updateCmd(true)
	case "/balance":
		if m.balance.Available {
			m.addNotice(fmt.Sprintf("provider balance: $%.4f (%s) · checked %s", m.balance.Amount, m.balance.Provider, m.balance.CheckedAt.Local().Format("15:04:05")))
		} else if m.balanceErr != "" {
			m.addNotice("provider balance unavailable: " + m.balanceErr)
		} else {
			m.addNotice("provider balance: checking…")
		}
		return m.balanceCmd(m.currentModel())
	case "/new":
		old := m.session
		m.session = nil
		if m.store != nil {
			_ = m.store.Remove()
		}
		m.pendingAgentMode = ""
		m.interactionQueue = nil
		m.clearInteraction()
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		m.queue = nil
		m.resetTurn()
		m.streaming, m.starting, m.canRetry = false, false, false
		m.status = "idle"
		m.render()
		if old != nil {
			return func() tea.Msg {
				_ = old.DeleteAndClose()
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
			m.assistantIdx = m.appendTranscript(message{role: roleAssistant})
		}
		msg := &m.messages[m.assistantIdx]
		msg.text += ev.Text
		msg.rendered = ""
	case warden.EventTextEnd:
		if m.assistantIdx < 0 || m.assistantIdx >= len(m.messages) || m.messages[m.assistantIdx].role != roleAssistant {
			m.assistantIdx = m.appendTranscript(message{role: roleAssistant, text: ev.Text})
		} else if ev.Text != "" {
			m.messages[m.assistantIdx].text = ev.Text
		}
		msg := &m.messages[m.assistantIdx]
		msg.complete = true
		msg.rendered = ""
		msg.renderedWidth = 0
	case warden.EventReasoningStart:
		m.reasoningIdx = -1
	case warden.EventReasoningDelta:
		if m.reasoningIdx < 0 || m.reasoningIdx >= len(m.messages) || m.messages[m.reasoningIdx].role != roleReasoning {
			m.reasoningIdx = m.appendTranscript(message{role: roleReasoning})
		}
		m.messages[m.reasoningIdx].text += ev.Text
	case warden.EventReasoningEnd:
		if m.reasoningIdx < 0 {
			m.reasoningIdx = m.appendTranscript(message{role: roleReasoning, text: ev.Text})
		} else if ev.Text != "" {
			m.messages[m.reasoningIdx].text = ev.Text
		}
	case warden.EventToolStart:
		if m.turn == nil {
			m.beginTurn()
		}
		m.turn.start(ev.ToolID, ev.ToolName)
		if m.toolIdx == nil {
			m.toolIdx = map[string]int{}
		}
		if ev.ToolID != "" {
			if idx, ok := m.toolIdx[ev.ToolID]; ok {
				m.toolDetails[idx].toolName = ev.ToolName
				m.toolDetails[idx].toolStatus = "running"
				break
			}
		}
		m.toolDetails = append(m.toolDetails, message{
			role: roleTool, toolID: ev.ToolID, toolName: ev.ToolName, toolStatus: "running",
		})
		if ev.ToolID != "" {
			m.toolIdx[ev.ToolID] = len(m.toolDetails) - 1
		}
	case warden.EventToolInput, warden.EventToolCall:
		if ev.ToolID != "" {
			if idx, ok := m.toolIdx[ev.ToolID]; ok {
				m.toolDetails[idx].toolInput = ev.ToolInput
			}
		}
	case warden.EventToolSuccess:
		name := ev.ToolName
		if ev.ToolID != "" {
			if idx, ok := m.toolIdx[ev.ToolID]; ok {
				m.toolDetails[idx].toolStatus = "ok"
				m.toolDetails[idx].text = ev.Text
				name = m.toolDetails[idx].toolName
			}
		}
		if m.turn == nil {
			m.beginTurn()
		}
		m.turn.finish(ev.ToolID, name, true)
	case warden.EventToolFailed:
		name := ev.ToolName
		if ev.ToolID != "" {
			if idx, ok := m.toolIdx[ev.ToolID]; ok {
				m.toolDetails[idx].toolStatus = "failed"
				m.toolDetails[idx].text = ev.Text
				name = m.toolDetails[idx].toolName
			}
		}
		if m.turn == nil {
			m.beginTurn()
		}
		m.turn.finish(ev.ToolID, name, false)
	case warden.EventStepStarted:
		m.status = "thinking"
		if ev.Model != "" {
			m.lastStep = ev.Model
		}
	case warden.EventStepEnded:
		m.status = "streaming"
		m.lastStep = fmt.Sprintf("$%.4f · %s", ev.Cost, formatTokens(ev.Tokens.Output)+" out")
	case warden.EventExecutionStart:
		if m.turn == nil {
			m.beginTurn()
		}
		m.streaming = true
		m.status = "streaming"
	case warden.EventExecutionOK:
		m.streaming = false
		m.status = "idle"
		m.canRetry = false
		m.interactionQueue = nil
		m.clearInteraction()
		m.finishTurn("ok")
	case warden.EventExecutionFailed:
		m.streaming = false
		m.status = "error"
		m.canRetry = true
		m.interactionQueue = nil
		m.clearInteraction()
		m.addError(ev.Err)
		m.finishTurn("error")
	case warden.EventInterrupted:
		m.streaming = false
		m.status = "interrupted"
		m.interactionQueue = nil
		m.clearInteraction()
		m.addNotice("turn interrupted")
		m.finishTurn("interrupted")
	case warden.EventBudget:
		m.streaming = false
		m.status = "budget_exceeded"
		m.canRetry = false
		m.interactionQueue = nil
		m.clearInteraction()
		m.addError(ev.Text)
		m.finishTurn("budget")
	case warden.EventInteraction:
		if ev.Interaction != nil {
			if m.interaction == nil {
				m.showInteraction(ev.Interaction)
			} else {
				m.interactionQueue = append(m.interactionQueue, ev.Interaction)
			}
		}
	case warden.EventInteractionResolved:
		m.removeQueuedInteraction(ev.FormID)
		if m.interaction != nil && (ev.FormID == "" || m.interaction.ID == ev.FormID) {
			m.clearInteraction()
			m.showNextInteraction()
		}
	case warden.EventNotice:
		m.addNotice(ev.Text)
	}
	delta := ev.Kind == warden.EventTextDelta || ev.Kind == warden.EventReasoningDelta
	m.maybeRender(!delta)
}

func isTerminalEvent(kind warden.SessionEventKind) bool {
	switch kind {
	case warden.EventExecutionOK, warden.EventExecutionFailed, warden.EventInterrupted, warden.EventBudget:
		return true
	}
	return false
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
			if m.streaming || m.status == "interrupting" {
				m.streaming = false
				m.status = m.snap.Status
			}
		}
	}
}

func (m *Model) interruptCmd() tea.Cmd {
	sess := m.session
	if sess == nil {
		return nil
	}
	base := m.opts.Context
	if base == nil {
		base = context.Background()
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(base, 3*time.Second)
		defer cancel()
		return interruptMsg{err: sess.Interrupt(ctx)}
	}
}

func (m *Model) updateCmd(force bool) tea.Cmd {
	ctx := m.opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	stateFile := ""
	if m.opts.Cfg != nil {
		stateFile = m.opts.Cfg.StateFile
	}
	current := m.opts.Version
	if !force && update.IsDev(current) {
		return nil
	}
	return func() tea.Msg {
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		info, err := update.Check(callCtx, current, stateFile, update.DefaultTTL, force)
		return updateMsg{info: info, err: err, forced: force}
	}
}

func (m *Model) startUpdate() tea.Cmd {
	if m.streaming || m.starting {
		m.addNotice("wait for the current turn to finish before updating")
		return nil
	}
	if !m.updateInfo.Available {
		m.addNotice("warden is up to date")
		return nil
	}
	baseCtx := m.opts.Context
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	exe, _ := os.Executable()
	install := update.Detect(baseCtx, exe)
	info := m.updateInfo
	switch install.Kind {
	case update.KindAppImage:
		m.addNotice("downloading " + info.Latest + " AppImage…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(baseCtx, 5*time.Minute)
			defer cancel()
			err := update.ApplyAppImage(ctx, info, install.Path)
			return updateDoneMsg{target: info.Latest, err: err}
		}
	case update.KindRPM:
		m.addNotice("downloading " + info.Latest + " RPM…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(baseCtx, 5*time.Minute)
			defer cancel()
			path, cleanup, err := update.PrepareRPM(ctx, info)
			return updateInstallMsg{path: path, cleanup: cleanup, err: err}
		}
	default:
		m.addNotice(update.Instructions(info, install))
		return nil
	}
}

func (m *Model) balanceCmd(model string) tea.Cmd {
	if m.opts.Runner == nil || strings.TrimSpace(model) == "" {
		return nil
	}
	ctx := m.opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		callCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		snap, err := m.opts.Runner.Balance(callCtx, model)
		return balanceMsg{snap: snap, err: err, model: model}
	}
}

// effectiveBudget combines the explicit budget with the provider balance. When
// no budget was configured, the balance becomes the ceiling; a zero balance is
// treated as an exhausted ceiling instead of "unlimited".
func (m *Model) effectiveBudget() float64 {
	limit := m.baseBudget
	if m.balance.Available {
		amount := m.balance.Amount
		if amount < 0 {
			amount = 0
		}
		if limit <= 0 || amount < limit {
			limit = amount
		}
		if limit <= 0 {
			return 0.000001
		}
		return limit
	}
	if limit <= 0 {
		return warden.DefaultSessionBudget
	}
	return limit
}

func (m *Model) applyEffectiveBudget() {
	limit := m.effectiveBudget()
	if m.session != nil {
		m.session.SetBudget(limit)
	} else {
		m.opts.Warden.Budget = limit
	}
}

func (m *Model) limitSource() string {
	if m.balance.Available && (m.baseBudget <= 0 || m.balance.Amount < m.baseBudget) {
		return "balance"
	}
	if m.baseBudget > 0 {
		return "configured"
	}
	return "default"
}

func (m *Model) skillSummary() string {
	workdir := m.opts.Warden.Workdir
	if workdir == "" {
		workdir = "."
	}
	var extra []string
	if m.opts.Cfg != nil {
		extra = m.opts.Cfg.Skills.Paths
	}
	roots, err := skills.Resolve(workdir, extra)
	if err != nil {
		return "skills: " + err.Error()
	}
	res := skills.Discover(roots)
	var b strings.Builder
	if len(res.Roots) == 0 {
		return "skills: no roots found (add .warden/skills/<name>/SKILL.md)"
	}
	fmt.Fprintf(&b, "skills (%d)", len(res.Skills))
	for _, s := range res.Skills {
		mode := "autoinvoke"
		switch {
		case s.Description == "":
			mode = "no-desc"
		case !s.AutoInvoke:
			mode = "user-only"
		}
		fmt.Fprintf(&b, "\n  %-18s %-10s %s", s.Name, mode, truncateOneLine(s.Description, 70))
	}
	if len(res.Skills) == 0 {
		b.WriteString("\nnone found")
	}
	b.WriteString("\nroots: " + strings.Join(res.Roots, ", "))
	for _, warning := range res.Warnings {
		b.WriteString("\nwarning: " + warning)
	}
	return b.String()
}

func (m *Model) addNotice(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.appendTranscript(message{role: roleNotice, text: text})
	m.render()
}

func (m *Model) addError(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.appendTranscript(message{role: roleError, text: text})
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

func (m *Model) currentWorkdir() string {
	if dir := strings.TrimSpace(m.snap.Workdir); dir != "" {
		return dir
	}
	if m.session != nil {
		if dir := strings.TrimSpace(m.session.Workdir()); dir != "" {
			return dir
		}
	}
	raw := strings.TrimSpace(m.opts.Warden.Workdir)
	if raw == "" {
		raw = "."
	}
	if canonical, err := warden.NormalizeWorkdir(raw, "."); err == nil {
		return canonical
	}
	if resolved := warden.ResolvePath(raw, "."); resolved != "" {
		return resolved
	}
	return raw
}

func (m *Model) currentPermissionMode() string {
	if m.session != nil {
		if mode := m.session.PermissionMode(); mode != "" {
			return mode
		}
	}
	if m.permissionMode != "" {
		return warden.NormalizePermissionMode(m.permissionMode)
	}
	if m.opts.Cfg != nil {
		return warden.NormalizePermissionMode(m.opts.Cfg.Permissions.Mode)
	}
	return "open"
}

func (m *Model) setPermissionMode(mode string) error {
	mode = warden.NormalizePermissionMode(mode)
	if m.session != nil {
		if err := m.session.SetPermissionMode(mode); err != nil {
			return err
		}
	}
	m.permissionMode = mode
	m.opts.Warden.PermissionMode = mode
	m.persistSession()
	return nil
}

func permissionModeNotice(mode string) string {
	if mode == "guarded" {
		return "permissions: guarded — shell and external access require confirmation · ctrl+g to open"
	}
	return "permissions: open — all tools run without confirmation · ctrl+g to guard"
}

func (m *Model) budget() float64 {
	if m.snap.Budget > 0 {
		return m.snap.Budget
	}
	return m.effectiveBudget()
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
