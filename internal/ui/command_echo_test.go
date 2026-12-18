package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func TestSlashCommandClearsInputAndEchoes(t *testing.T) {
	m := testModel(t)
	m.ta.SetValue("/help")
	m.ta.SetHeight(8)
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("/help should not return a command")
	}
	if m.ta.Value() != "" {
		t.Fatalf("input was not cleared: %q", m.ta.Value())
	}
	if m.ta.Height() != inputMin {
		t.Fatalf("input height = %d, want %d", m.ta.Height(), inputMin)
	}
	if len(m.messages) < 2 || m.messages[0].role != roleCommand || m.messages[0].text != "/help" {
		t.Fatalf("command echo missing or wrong: %+v", m.messages)
	}
	view := ansi.Strip(m.transcriptContent(100))
	if !strings.Contains(view, "⌘ /help") || !strings.Contains(view, "commands: /model") {
		t.Fatalf("command echo or help output missing: %q", view)
	}
}

func TestSlashCommandErrorClearsInputAndKeepsEcho(t *testing.T) {
	m := testModel(t)
	m.ta.SetValue("/does-not-exist")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ta.Value() != "" {
		t.Fatalf("input was not cleared after command error: %q", m.ta.Value())
	}
	view := ansi.Strip(m.transcriptContent(100))
	if !strings.Contains(view, "⌘ /does-not-exist") || !strings.Contains(view, "unknown command") {
		t.Fatalf("command error echo or message missing: %q", view)
	}
}

func TestSlashClearAndNewRemoveCommandEcho(t *testing.T) {
	for _, command := range []string{"/clear", "/new"} {
		t.Run(command, func(t *testing.T) {
			m := testModel(t)
			m.messages = append(m.messages, message{role: roleUser, text: "previous"})
			m.ta.SetValue(command)
			_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
			if m.ta.Value() != "" {
				t.Fatalf("input was not cleared: %q", m.ta.Value())
			}
			if len(m.messages) != 0 {
				t.Fatalf("%s kept messages/echo: %+v", command, m.messages)
			}
		})
	}
}

func TestSlashPlanEchoesCommandBeforeModeNotice(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.ta.SetValue("/plan")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ta.Value() != "" {
		t.Fatalf("input was not cleared: %q", m.ta.Value())
	}
	if len(m.messages) < 1 || m.messages[0].role != roleCommand || m.messages[0].text != "/plan" {
		t.Fatalf("plan command echo missing: %+v", m.messages)
	}
}
