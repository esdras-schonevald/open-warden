package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/balance"
	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/update"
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
			Version: "0.14.0",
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
	if !strings.Contains(view, "open-warden v0.14.0") {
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
	if len(m.messages) != 2 || m.messages[0].role != roleAssistant || m.messages[1].role != roleToolSummary {
		t.Fatalf("unexpected messages: %+v", m.messages)
	}
	if m.messages[1].toolStatus != "ok" || !strings.Contains(m.messages[1].text, "2/2 commands") {
		t.Fatalf("summary state wrong: %+v", m.messages[1])
	}
	if len(m.toolDetails) != 0 || len(m.toolIdx) != 0 || m.turn != nil {
		t.Fatalf("tool buffer not cleared: details=%d idx=%d turn=%v", len(m.toolDetails), len(m.toolIdx), m.turn)
	}
	view := m.View()
	if !strings.Contains(view, "✓") || !strings.Contains(view, "2/2 commands") || !strings.Contains(view, "shell done") {
		t.Fatalf("summary or text missing: %q", view)
	}
	if strings.Contains(view, "⚙ shell") {
		t.Fatalf("collapsed view leaked tool card: %q", view)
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

func TestAssistantMarkdown(t *testing.T) {
	m := testModel(t)
	msg := message{
		role:     roleAssistant,
		text:     "# Title\n\n- one\n- two\n\n```go\nfmt.Println(1)\n```\n",
		complete: true,
	}
	out := ansi.Strip(m.renderMessage(&msg, 60))
	if !strings.Contains(out, "Title") || strings.Contains(out, "# Title") {
		t.Fatalf("heading not rendered: %q", out)
	}
	if !strings.Contains(out, "• one") {
		t.Fatalf("list not rendered: %q", out)
	}
	if !strings.Contains(out, "fmt.Println(1)") {
		t.Fatalf("code block missing: %q", out)
	}
	if msg.rendered == "" || msg.renderedWidth != 60 {
		t.Fatalf("render not cached: %+v", msg)
	}
	for _, line := range strings.Split(out, "\n") {
		if ansi.StringWidth(line) > 60 {
			t.Fatalf("line exceeds width: %q (%d)", line, ansi.StringWidth(line))
		}
	}
}

func TestAssistantMarkdownStreamsPlain(t *testing.T) {
	m := testModel(t)
	msg := message{role: roleAssistant, text: "# Title"}
	out := ansi.Strip(m.renderMessage(&msg, 60))
	if !strings.Contains(out, "# Title") {
		t.Fatalf("streaming should stay plain: %q", out)
	}
}

func TestSidebarLabelSpacing(t *testing.T) {
	m := testModel(t)
	m.messages = append(m.messages, message{role: roleUser, text: "hello"})
	m.balance = balance.Snapshot{Available: true, Provider: "deepseek", Amount: 3.35}
	out := ansi.Strip(m.sidebarView(60))
	if !strings.Contains(out, "budget  $") {
		t.Fatalf("top-level label padding missing: %q", out)
	}
	if !strings.Contains(out, "  mode    ") {
		t.Fatalf("indented label padding missing: %q", out)
	}
	if !strings.Contains(out, "balance $") || !strings.Contains(out, "3.3500") {
		t.Fatalf("balance line missing: %q", out)
	}
	if !strings.Contains(out, "limit   balance") {
		t.Fatalf("limit source missing: %q", out)
	}
}

func TestSkillSummary(t *testing.T) {
	workdir := t.TempDir()
	dir := filepath.Join(workdir, ".warden", "skills", "go-edit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: go-edit\ndescription: Use when editing Go code.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := testModel(t)
	m.opts.Warden.Workdir = workdir
	out := m.skillSummary()
	if !strings.Contains(out, "go-edit") || !strings.Contains(out, "autoinvoke") {
		t.Fatalf("skill summary missing skill: %q", out)
	}
}

func TestDetailsCollapsedByDefault(t *testing.T) {
	m := testModel(t)
	m.messages = []message{
		{role: roleUser, text: "do it"},
		{role: roleReasoning, text: "SECRET-REASONING"},
		{role: roleTool, toolName: "shell", toolStatus: "ok", toolInput: "go test ./...", text: "PASS\nSECRET-OUTPUT"},
		{role: roleAssistant, complete: true, text: "all done"},
	}
	out := ansi.Strip(m.transcriptContent(60))
	if strings.Contains(out, "SECRET-REASONING") || strings.Contains(out, "SECRET-OUTPUT") || strings.Contains(out, "go test") {
		t.Fatalf("collapsed details leaked: %q", out)
	}
	if strings.Contains(out, "shell") {
		t.Fatalf("collapsed view leaked tool card: %q", out)
	}
	if !strings.Contains(out, "all done") {
		t.Fatalf("assistant text missing: %q", out)
	}

	m.details = true
	out = ansi.Strip(m.transcriptContent(60))
	for _, want := range []string{"SECRET-REASONING", "SECRET-OUTPUT", "go test"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expanded details missing %q: %q", want, out)
		}
	}
}

func TestEffectiveBudget(t *testing.T) {
	m := testModel(t)
	m.balance = balance.Snapshot{Available: false}
	m.baseBudget = 0
	if got := m.effectiveBudget(); got != warden.DefaultSessionBudget {
		t.Fatalf("default budget = %v", got)
	}
	m.balance = balance.Snapshot{Available: true, Amount: 3.38}
	if got := m.effectiveBudget(); got != 3.38 {
		t.Fatalf("balance budget = %v", got)
	}
	m.baseBudget = 5
	if got := m.effectiveBudget(); got != 3.38 {
		t.Fatalf("balance should cap budget: %v", got)
	}
	m.baseBudget = 2
	if got := m.effectiveBudget(); got != 2 {
		t.Fatalf("configured budget below balance = %v", got)
	}
	m.balance.Amount = 0
	if got := m.effectiveBudget(); got <= 0 {
		t.Fatalf("zero balance must not mean unlimited: %v", got)
	}
}

func TestJumpToLatest(t *testing.T) {
	m := testModel(t)
	for i := 0; i < 80; i++ {
		m.messages = append(m.messages, message{role: roleUser, text: "line"})
	}
	m.render()
	m.vp.SetYOffset(0)
	m.follow = false
	if got, want := m.jumpBarY(), 1+m.vp.Height; got != want {
		t.Fatalf("jumpBarY = %d want %d", got, want)
	}
	if !m.jumpBarClicked(m.jumpBarY()) {
		t.Fatal("jump bar should be clickable")
	}
	m.jumpToLatest()
	if !m.follow || !m.vp.AtBottom() {
		t.Fatal("jump did not pin the viewport to the bottom")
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

func TestInteractionQuestionPanelAndClick(t *testing.T) {
	m := testModel(t)
	inter := &warden.Interaction{
		ID:        "frm_1",
		Kind:      "question",
		Title:     "Language",
		Message:   "Which language?",
		AllowText: true,
		Options: []warden.QuestionOption{
			{Value: "Go", Label: "Go", Description: "Go language"},
			{Value: "Rust", Label: "Rust", Description: "Rust language"},
		},
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: inter})
	if m.interaction == nil {
		t.Fatal("interaction not set")
	}
	view := m.View()
	for _, want := range []string{"Language", "Which language?", "Go", "Rust", "type your own answer"} {
		if !strings.Contains(view, want) {
			t.Fatalf("question view missing %q: %s", want, view)
		}
	}
	if lines := strings.Count(view, "\n") + 1; lines > m.height {
		t.Fatalf("question view has %d lines for %d rows", lines, m.height)
	}
	var optionY int = -1
	for y, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Rust") {
			optionY = y
			break
		}
	}
	if optionY < 0 {
		t.Fatal("Rust option line not found")
	}
	if got := m.interactionClickRows[optionY]; got != "option:1" {
		t.Fatalf("click row %d = %q, want option:1", optionY, got)
	}
	m.ta.SetValue("Ruby")
	m.submitInteraction()
	if m.interaction != nil {
		t.Fatal("answered interaction was not cleared")
	}
}

func TestInteractionOnlyOptionsAndConfirmPanel(t *testing.T) {
	m := testModel(t)
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: &warden.Interaction{
		ID: "frm_only", Kind: "question", Title: "Mode", Message: "Pick one", AllowText: false,
		Options: []warden.QuestionOption{{Value: "Fast", Label: "Fast"}, {Value: "Safe", Label: "Safe"}},
	}})
	view := m.View()
	if strings.Contains(view, "type your own answer") {
		t.Fatalf("only-options question should not allow text: %q", view)
	}
	if !strings.Contains(view, "click an option or press 1-3") {
		t.Fatalf("only-options hint missing: %q", view)
	}
	m.clearInteraction()
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: &warden.Interaction{
		ID: "frm_confirm", Kind: "confirm", Title: "Confirmation", Message: "Start implementation?",
	}})
	confirmView := m.View()
	if !strings.Contains(confirmView, "Start implementation?") || !strings.Contains(confirmView, "Confirm") {
		t.Fatalf("confirm panel missing text/button: %q", confirmView)
	}
	if strings.Contains(confirmView, "type your own answer") {
		t.Fatalf("confirm panel should not show free-text answer: %q", confirmView)
	}
	var confirmY int = -1
	for y, action := range m.interactionClickRows {
		if action == "confirm" {
			confirmY = y
			break
		}
	}
	if confirmY < 0 {
		t.Fatal("confirm click row missing")
	}
	lines := strings.Split(confirmView, "\n")
	if confirmY >= len(lines) || !strings.Contains(lines[confirmY], "Confirm") {
		t.Fatalf("confirm row %d does not point at the button: %q", confirmY, lines[confirmY])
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

func TestStreamFailureUnlocksStreamingUI(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.status = "streaming"
	m.handleEvent(warden.SessionEvent{
		Kind:      warden.EventExecutionFailed,
		SessionID: "ses_test",
		Err:       "engine event stream lost",
	})
	if m.streaming {
		t.Fatal("streaming flag stayed set after stream failure")
	}
	if m.status != "error" {
		t.Fatalf("status = %q, want error", m.status)
	}
	if !m.canRetry {
		t.Fatal("retry should be enabled after a failed turn")
	}
	if !strings.Contains(m.View(), "engine event stream lost") {
		t.Fatalf("stream failure not shown: %q", m.View())
	}
}

func TestInterruptErrorRestoresStreamingStatus(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.status = "interrupting"
	_, _ = m.Update(interruptMsg{err: errors.New("timeout")})
	if !m.streaming || m.status != "streaming" {
		t.Fatalf("interrupt failure left status=%q streaming=%v", m.status, m.streaming)
	}
	if !strings.Contains(m.View(), "interrupt: timeout") {
		t.Fatalf("interrupt error not shown: %q", m.View())
	}
}

func TestUpdateCommandForcesFreshCheckAndIgnoresStaleResult(t *testing.T) {
	m := testModel(t)
	m.updateChecked = true
	m.updateInfo = update.Info{Current: "0.14.0", Latest: "v0.14.0", Available: false}
	m.ta.SetValue("/update")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/update did not start a fresh check")
	}
	if !m.pendingUpdate || !m.updateChecking {
		t.Fatalf("update state not armed: pending=%v checking=%v", m.pendingUpdate, m.updateChecking)
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "checking for updates") || strings.Contains(view, "up to date") {
		t.Fatalf("unexpected update feedback: %q", view)
	}
	// A stale background result must not satisfy the pending forced check.
	_, _ = m.Update(updateMsg{info: update.Info{Current: "0.14.0", Latest: "v0.14.0", Available: false}, forced: false})
	if !m.pendingUpdate || m.updateInfo.Latest != "v0.14.0" {
		t.Fatalf("stale background result consumed pending update: %+v", m.updateInfo)
	}
	_, _ = m.Update(updateMsg{info: update.Info{Current: "0.14.0", Latest: "v0.18.2", Available: true}, forced: true})
	if m.pendingUpdate || m.updateChecking || m.updateInfo.Latest != "v0.18.2" || !m.updateChecked {
		t.Fatalf("forced result not applied: %+v pending=%v checking=%v", m.updateInfo, m.pendingUpdate, m.updateChecking)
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

func TestPermissionPanelButtonsQueueAndEscDeny(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	first := &warden.Interaction{
		ID: "per_1", SessionID: "ses_sub", Kind: "permission", Title: "Permission required",
		Action: "external_directory", Resources: []string{"/etc/passwd"},
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: first})
	view := ansi.Strip(m.View())
	for _, want := range []string{"Permission required", "external_directory", "/etc/passwd", "Confirm", "Deny"} {
		if !strings.Contains(view, want) {
			t.Fatalf("permission view missing %q: %s", want, view)
		}
	}
	allowY, denyY := -1, -1
	for y, action := range m.interactionClickRows {
		switch action {
		case "permission_allow":
			allowY = y
		case "permission_deny":
			denyY = y
		}
	}
	if allowY < 0 || denyY < 0 {
		t.Fatalf("permission click actions missing: %v", m.interactionClickRows)
	}
	// Typed text must never grant permission; Enter is the keyboard confirm.
	m.ta.SetValue("allow")
	if cmd := m.submitInteraction(); cmd != nil || m.interaction == nil {
		t.Fatal("typed text answered permission panel")
	}
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || m.interaction != nil {
		t.Fatal("enter did not confirm permission panel")
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: first})
	m.View()
	second := &warden.Interaction{ID: "per_2", Kind: "permission", Title: "Second"}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: second})
	if len(m.interactionQueue) != 1 || m.interactionQueue[0].ID != "per_2" {
		t.Fatalf("second permission not queued: %+v", m.interactionQueue)
	}
	cmd, ok := m.handleInteractionClick(0, denyY)
	if !ok || cmd == nil {
		t.Fatal("deny click did not produce a command")
	}
	if m.interaction == nil || m.interaction.ID != "per_2" {
		t.Fatalf("next queued permission not shown: %+v", m.interaction)
	}
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEsc}); cmd == nil || m.interaction != nil {
		t.Fatal("esc did not deny permission")
	}
}

func TestWorkdirAndShellCommands(t *testing.T) {
	m := testModel(t)
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m.opts.Warden.Workdir = base
	if cmd := m.command("/workdir sub"); cmd != nil {
		t.Fatal("pre-session workdir change should be synchronous")
	}
	if got := m.currentWorkdir(); got != sub {
		t.Fatalf("currentWorkdir = %q, want %q", got, sub)
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, sub) {
		t.Fatalf("canonical workdir missing from view: %q", view)
	}
	if m.currentPermissionMode() != "open" {
		t.Fatalf("default permission mode = %q, want open", m.currentPermissionMode())
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "PERMS OPEN") || !strings.Contains(view, "perms   open") {
		t.Fatalf("permission mode not visible in view: %q", view)
	}
	m.command("/permissions guarded")
	if m.currentPermissionMode() != "guarded" || m.opts.Warden.PermissionMode != "guarded" {
		t.Fatalf("permission mode not toggled: %q opts=%q", m.currentPermissionMode(), m.opts.Warden.PermissionMode)
	}
	m.command("/permissions invalid")
	if m.currentPermissionMode() != "guarded" {
		t.Fatal("invalid permission mode changed state")
	}
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlG}); cmd != nil || m.currentPermissionMode() != "open" {
		t.Fatalf("ctrl+g did not toggle permissions back to open: %q", m.currentPermissionMode())
	}
	m.command("/permissions guarded")
	if m.currentPermissionMode() != "guarded" {
		t.Fatalf("permission mode not restored: %q", m.currentPermissionMode())
	}
}

func TestQuestionClickSelectsOptionThroughUpdate(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.messages = append(m.messages, message{role: roleUser, text: "question context"})
	m.interactionClickRows = nil
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: &warden.Interaction{
		ID: "frm_click", Kind: "question", Title: "Language", Message: "Which language?",
		AllowText: true,
		Options: []warden.QuestionOption{
			{Value: "Go", Label: "Go"},
			{Value: "Rust", Label: "Rust"},
		},
	}})
	view := ansi.Strip(m.View())
	optionY := -1
	for y, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Rust") {
			optionY = y
			break
		}
	}
	if optionY < 0 {
		t.Fatalf("Rust option row not found: %q", view)
	}
	_, cmd := m.Update(tea.MouseMsg{X: 4, Y: optionY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if cmd == nil {
		t.Fatal("option click did not produce a reply command")
	}
	if m.interaction != nil {
		t.Fatalf("option click did not clear interaction: %+v", m.interaction)
	}
}

func TestQuestionNumberKeysSelectOptionsWithFreeText(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: &warden.Interaction{
		ID: "frm_keys", Kind: "question", Title: "Language", AllowText: true,
		Options: []warden.QuestionOption{{Value: "Go", Label: "Go"}, {Value: "Rust", Label: "Rust"}},
	}})
	m.ta.SetValue("typed text")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if cmd == nil || m.interaction != nil {
		t.Fatal("number key did not select the question option")
	}
}

func TestConfirmPanelEnterConfirms(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteraction, Interaction: &warden.Interaction{
		ID: "frm_confirm", Kind: "confirm", Title: "Confirmation", Message: "Proceed?",
	}})
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || m.interaction != nil {
		t.Fatal("enter did not confirm confirm panel")
	}
}
