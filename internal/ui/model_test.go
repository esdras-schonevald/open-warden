package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func testModel(t *testing.T) *Model {
	t.Helper()
	ta := textarea.New()
	ta.SetWidth(80)
	ta.SetHeight(5)
	ta.Focus()
	m := &Model{
		opts: Options{
			Cfg:     &config.Config{Model: "qwen-coder-30b"},
			Version: "0.13.3",
			Logo:    true,
			Warden:  warden.Options{Workdir: "/workspace"},
		},
		width:        120,
		height:       40,
		ready:        true,
		vp:           viewport.New(88, 25),
		ta:           ta,
		assistantIdx: -1,
		reasoningIdx: -1,
		toolIdx:      map[string]int{},
		status:       "idle",
		showSidebar:  true,
		follow:       true,
		agentMode:    "agent",
	}
	m.resize()
	return m
}

func TestViewSplashAndLogo(t *testing.T) {
	m := testModel(t)
	view := m.View()
	if !strings.Contains(view, "open-warden v0.13.3") {
		t.Fatalf("version missing from splash: %q", view)
	}
	if !strings.Contains(view, "█████") {
		t.Fatalf("logo missing from splash: %q", view)
	}
	// The consumption panel appears once a conversation starts.
	m.messages = append(m.messages, message{role: roleUser, text: "hello"})
	m.gw.CompactedResults = 3
	m.gw.InputBytesBefore = 1000
	m.gw.InputBytesAfter = 200
	m.gw.InputTokensSaved = 200
	m.gw.ByTool = map[string]economy.ToolStats{"shell": {Results: 3, BytesBefore: 1000, BytesAfter: 200, TokensSaved: 200}}
	m.resize()
	view = m.View()
	if !strings.Contains(view, "CONSUMPTION") {
		t.Fatalf("consumption panel missing: %q", view)
	}
	if !strings.Contains(view, "ECONOMY") {
		t.Fatalf("economy panel missing: %q", view)
	}
	if !strings.Contains(view, "saved") || !strings.Contains(view, "BY TOOL") {
		t.Fatalf("savings or by-tool panel missing: %q", view)
	}
}

func TestEventTextLifecycle(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	for _, ev := range []warden.SessionEvent{
		{Kind: warden.EventTextStart, SessionID: "ses_test"},
		{Kind: warden.EventTextDelta, SessionID: "ses_test", Text: "hello "},
		{Kind: warden.EventTextDelta, SessionID: "ses_test", Text: "world"},
		{Kind: warden.EventTextEnd, SessionID: "ses_test", Text: "hello world"},
	} {
		m.handleEvent(ev)
	}
	var got string
	for _, msg := range m.messages {
		if msg.role == roleAssistant {
			got = msg.text
		}
	}
	if got != "hello world" {
		t.Fatalf("assistant text = %q", got)
	}
	if !strings.Contains(m.View(), "warden") {
		t.Fatalf("assistant label missing: %q", m.View())
	}
}

func TestEventToolLifecycle(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	seq := []warden.SessionEvent{
		{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "t1", ToolName: "shell"},
		{Kind: warden.EventToolInput, SessionID: "ses_test", ToolID: "t1", ToolInput: `{"command":"go test ./..."}`},
		{Kind: warden.EventToolCall, SessionID: "ses_test", ToolID: "t1", ToolInput: `{"command":"go test ./..."}`},
		{Kind: warden.EventToolSuccess, SessionID: "ses_test", ToolID: "t1", Text: "ok\nPASS"},
		{Kind: warden.EventStepEnded, SessionID: "ses_test"},
		{Kind: warden.EventUsage, SessionID: "ses_test"},
		{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "t1", ToolName: "shell"},
		{Kind: warden.EventToolSuccess, SessionID: "ses_test", ToolID: "t1", Text: "ok\nPASS"},
		{Kind: warden.EventTextStart, SessionID: "ses_test"},
		{Kind: warden.EventTextDelta, SessionID: "ses_test", Text: "shell done"},
		{Kind: warden.EventTextEnd, SessionID: "ses_test", Text: "shell done"},
		{Kind: warden.EventExecutionOK, SessionID: "ses_test"},
	}
	for _, ev := range seq {
		m.handleEvent(ev)
	}
	if len(m.messages) != 2 || m.messages[0].role != roleTool || m.messages[1].role != roleAssistant {
		t.Fatalf("unexpected messages: %+v", m.messages)
	}
	if m.messages[0].toolStatus != "ok" || !strings.Contains(m.messages[0].text, "PASS") {
		t.Fatalf("tool state wrong: %+v", m.messages[0])
	}
	view := m.View()
	if !strings.Contains(view, "⚙ shell") || !strings.Contains(view, "shell done") {
		t.Fatalf("tool card or text missing: %q", view)
	}
}

func TestTrimTranscript(t *testing.T) {
	m := testModel(t)
	for i := 0; i < maxTranscriptMessages+5; i++ {
		m.messages = append(m.messages, message{role: roleUser, text: "x"})
	}
	m.trimTranscript()
	if len(m.messages) != maxTranscriptMessages {
		t.Fatalf("transcript length = %d", len(m.messages))
	}
}

func TestContextCommand(t *testing.T) {
	m := testModel(t)
	state := t.TempDir() + "/state.json"
	m.opts.Cfg.StateFile = state
	dir := economy.ContextDir(state)
	if _, err := economy.StoreOutput(dir, "shell", "go test ./...", "big output", economy.ModeBalanced, true, false); err != nil {
		t.Fatal(err)
	}
	m.command("/context")
	found := false
	for _, msg := range m.messages {
		if msg.role == roleNotice && strings.Contains(msg.text, "compacted tool outputs") {
			found = true
		}
	}
	if !found {
		t.Fatalf("context notice missing: %+v", m.messages)
	}
}

func TestWrapAndFormat(t *testing.T) {
	if got := wrapText("hello world", 5); got != "hello\nworld" {
		t.Fatalf("wrapText = %q", got)
	}
	cases := map[int]string{
		999:     "999",
		1050:    "1.1k",
		19440:   "19k",
		1500000: "1.5M",
	}
	for n, want := range cases {
		if got := formatTokens(n); got != want {
			t.Fatalf("formatTokens(%d) = %q want %q", n, got, want)
		}
	}
}

func TestResizeKeepsLatestVisible(t *testing.T) {
	m := testModel(t)
	for i := 0; i < 80; i++ {
		m.messages = append(m.messages, message{role: roleUser, text: "old message " + strings.Repeat("x", 40)})
	}
	m.messages = append(m.messages, message{role: roleAssistant, text: "LATEST-RESULT"})
	m.render()
	if !strings.Contains(m.View(), "LATEST-RESULT") {
		t.Fatal("latest message missing before resize")
	}
	m.width, m.height = 70, 24
	m.resize()
	m.width, m.height = 120, 40
	m.resize()
	if !strings.Contains(m.View(), "LATEST-RESULT") {
		t.Fatal("latest message missing after resize")
	}
	if lines := strings.Count(m.View(), "\n") + 1; lines > m.height {
		t.Fatalf("view has %d lines for a %d-line terminal", lines, m.height)
	}
}

func TestScrollKeysAndFollow(t *testing.T) {
	m := testModel(t)
	for i := 0; i < 80; i++ {
		m.messages = append(m.messages, message{role: roleUser, text: "message " + strings.Repeat("y", 40)})
	}
	m.render()
	m.handleKey(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.follow || m.vp.AtBottom() {
		t.Fatal("pgup should leave the bottom")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnd})
	if !m.follow || !m.vp.AtBottom() {
		t.Fatal("end should return to the bottom")
	}
}

func TestAgentModeCommands(t *testing.T) {
	m := testModel(t)
	m.command("/plan")
	if m.agentMode != "plan" || m.opts.Warden.AgentMode != "plan" {
		t.Fatalf("plan mode not selected: %q / %q", m.agentMode, m.opts.Warden.AgentMode)
	}
	if !strings.Contains(m.View(), "PLAN") {
		t.Fatalf("plan badge missing: %q", m.View())
	}
	m.command("/agent")
	if m.agentMode != "agent" || m.opts.Warden.AgentMode != "agent" {
		t.Fatalf("agent mode not selected: %q / %q", m.agentMode, m.opts.Warden.AgentMode)
	}
	m.command("/help")
	found := false
	for _, msg := range m.messages {
		if msg.role == roleNotice && strings.Contains(msg.text, "shift+tab") && strings.Contains(msg.text, "ctrl+j") {
			found = true
		}
	}
	if !found {
		t.Fatalf("help notice missing navigation: %+v", m.messages)
	}
}

func TestSidebarClippedToBody(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 90, 24
	m.messages = append(m.messages, message{role: roleUser, text: "hello"})
	m.resize()
	view := m.View()
	if lines := strings.Count(view, "\n") + 1; lines > m.height {
		t.Fatalf("view has %d lines for a %d-line terminal", lines, m.height)
	}
}

func TestAgentModeQueuedWhileStreaming(t *testing.T) {
	m := testModel(t)
	m.streaming = true
	m.session = &warden.Session{}
	if cmd := m.requestAgentMode("plan"); cmd != nil {
		t.Fatal("queued mode must not return a command")
	}
	if m.pendingAgentMode != "plan" || m.agentMode != "agent" {
		t.Fatalf("pending mode not queued: pending=%q current=%q", m.pendingAgentMode, m.agentMode)
	}
}
