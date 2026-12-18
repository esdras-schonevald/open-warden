package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/usage"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func TestClassifyToolCategories(t *testing.T) {
	cases := map[string]toolCategory{
		"execute":                  toolCommands,
		"shell":                    toolCommands,
		"bash":                     toolCommands,
		"read":                     toolReads,
		"grep":                     toolReads,
		"glob":                     toolReads,
		"edit":                     toolEdits,
		"write":                    toolEdits,
		"apply_patch":              toolEdits,
		"webfetch":                 toolRequests,
		"websearch":                toolRequests,
		"playwright_browser_click": toolRequests,
		"skill":                    toolOther,
	}
	for name, want := range cases {
		if got := classifyTool(name); got != want {
			t.Fatalf("classifyTool(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestFormatTurnBodyRatiosAndGrammar(t *testing.T) {
	tools := &turnTools{Counts: map[toolCategory]toolTally{
		toolCommands: {Done: 18, Total: 18},
		toolReads:    {Done: 20, Total: 20},
		toolEdits:    {Done: 1, Total: 1},
		toolRequests: {Done: 1, Total: 2},
	}}
	got := formatTurnBody(tools, 1200, 5*time.Second)
	want := "18/18 commands - 20/20 reads - 1/1 edit - 1/2 requests - 1.2k tokens - 5s"
	if got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	single := &turnTools{Counts: map[toolCategory]toolTally{toolCommands: {Done: 1, Total: 1}}}
	got = formatTurnBody(single, 1, 850*time.Millisecond)
	want = "1/1 command - 1 token - 850ms"
	if got != want {
		t.Fatalf("singular summary = %q, want %q", got, want)
	}
}

func TestFormatTurnDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0ms"},
		{850 * time.Millisecond, "850ms"},
		{5 * time.Second, "5s"},
		{5_250 * time.Millisecond, "5.2s"},
		{65 * time.Second, "1m05s"},
		{2 * time.Minute, "2m"},
	}
	for _, tc := range cases {
		if got := formatTurnDuration(tc.d); got != tc.want {
			t.Fatalf("formatTurnDuration(%s) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestLiveSummaryBecomesSingleFinalLine(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.snap.Usage = &usage.Report{Total: usage.Totals{Input: 400, Output: 400}}
	m.beginTurn()
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "t1", ToolName: "execute"})
	live := ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(live, "⚙ working · execute") {
		t.Fatalf("live line missing: %q", live)
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolSuccess, SessionID: "ses_test", ToolID: "t1", Text: "SECRET-OUTPUT"})
	m.snap.Usage.Total.Input = 1000
	m.snap.Usage.Total.Output = 1000
	live = ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(live, "1/1 command") || !strings.Contains(live, "1.2k tokens") {
		t.Fatalf("live summary missing: %q", live)
	}
	if strings.Contains(live, "SECRET-OUTPUT") || strings.Contains(live, "execute ok") {
		t.Fatalf("live line leaked details: %q", live)
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventExecutionOK, SessionID: "ses_test"})
	final := ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(final, "✓ 1/1 command - 1.2k tokens") {
		t.Fatalf("final summary missing: %q", final)
	}
	if strings.Contains(final, "⚙ working") || strings.Contains(final, "SECRET-OUTPUT") {
		t.Fatalf("final view kept transient tool state: %q", final)
	}
	if m.turn != nil || len(m.toolDetails) != 0 || len(m.toolIdx) != 0 {
		t.Fatalf("turn buffer not cleared")
	}
}

func TestToolDetailsVisibleOnlyDuringTurnWhenExpanded(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.details = true
	m.beginTurn()
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "t1", ToolName: "shell"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolInput, SessionID: "ses_test", ToolID: "t1", ToolInput: "go test ./..."})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolSuccess, SessionID: "ses_test", ToolID: "t1", Text: "SECRET-OUTPUT"})
	view := ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(view, "⚙ shell") || !strings.Contains(view, "SECRET-OUTPUT") {
		t.Fatalf("expanded details missing during turn: %q", view)
	}
	m.handleEvent(warden.SessionEvent{Kind: warden.EventExecutionOK, SessionID: "ses_test"})
	view = ansi.Strip(m.transcriptContent(120))
	if strings.Contains(view, "⚙ shell") || strings.Contains(view, "SECRET-OUTPUT") {
		t.Fatalf("details not cleared at turn end: %q", view)
	}
	if !strings.Contains(view, "✓ 1/1 command") {
		t.Fatalf("summary missing after details cleanup: %q", view)
	}
}

func TestFailedToolUsesWarningRatio(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.beginTurn()
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "r1", ToolName: "webfetch"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolSuccess, SessionID: "ses_test", ToolID: "r1"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "r2", ToolName: "webfetch"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolFailed, SessionID: "ses_test", ToolID: "r2", Text: "timeout"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventExecutionOK, SessionID: "ses_test"})
	if msg := m.messages[len(m.messages)-1]; msg.role != roleToolSummary || msg.toolStatus != "warn" || !strings.Contains(msg.text, "1/2 requests") {
		t.Fatalf("unexpected failed-tool summary: %+v", msg)
	}
	view := ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(view, "⚠ 1/2 requests") {
		t.Fatalf("warning ratio missing: %q", view)
	}
}

func TestInterruptedTurnCountsRunningToolAsFailed(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.beginTurn()
	m.handleEvent(warden.SessionEvent{Kind: warden.EventToolStart, SessionID: "ses_test", ToolID: "t1", ToolName: "execute"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInterrupted, SessionID: "ses_test"})
	msg := m.messages[len(m.messages)-1]
	if msg.role != roleToolSummary || msg.toolStatus != "error" || !strings.Contains(msg.text, "0/1 command") {
		t.Fatalf("unexpected interrupted summary: %+v", msg)
	}
	view := ansi.Strip(m.transcriptContent(120))
	if !strings.Contains(view, "! 0/1 command") {
		t.Fatalf("interrupted summary missing: %q", view)
	}
}
