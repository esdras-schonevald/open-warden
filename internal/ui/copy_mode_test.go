package ui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func TestF2TogglesCopyModeAndMouseCapture(t *testing.T) {
	m := testModel(t)
	if m.copyMode {
		t.Fatal("copy mode should start disabled")
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "f2 copy") {
		t.Fatalf("default footer missing f2 copy hint: %q", view)
	}
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyF2})
	if cmd == nil {
		t.Fatal("F2 did not return a mouse command")
	}
	if !m.copyMode {
		t.Fatal("copy mode should be enabled")
	}
	if reflect.TypeOf(cmd()) != reflect.TypeOf(tea.DisableMouse()) {
		t.Fatalf("expected DisableMouse command, got %T", cmd())
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "copy mode") || !strings.Contains(view, "f2 restore mouse") {
		t.Fatalf("copy mode hints missing: %q", view)
	}
	if !strings.Contains(view, "copy mode: drag to select text") {
		t.Fatalf("copy mode notice missing: %q", view)
	}
	_, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyF2})
	if cmd == nil {
		t.Fatal("second F2 did not return a mouse command")
	}
	if m.copyMode {
		t.Fatal("copy mode should be disabled")
	}
	if reflect.TypeOf(cmd()) != reflect.TypeOf(tea.EnableMouseCellMotion()) {
		t.Fatalf("expected EnableMouseCellMotion command, got %T", cmd())
	}
	view = ansi.Strip(m.View())
	if strings.Contains(view, "copy mode · drag to select") || !strings.Contains(view, "f2 copy") {
		t.Fatalf("mouse mode did not restore footer: %q", view)
	}
}

func TestF2WorksDuringOnlyOptionsQuestion(t *testing.T) {
	m := testModel(t)
	m.interaction = &warden.Interaction{
		ID:      "frm_1",
		Kind:    "question",
		Title:   "Pick",
		Options: []warden.QuestionOption{{Value: "Go", Label: "Go"}},
	}
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyF2})
	if cmd == nil || !m.copyMode {
		t.Fatalf("F2 did not toggle copy mode during interaction: cmd=%v copy=%v", cmd != nil, m.copyMode)
	}
	if m.interaction == nil {
		t.Fatal("F2 dismissed the interaction")
	}
}
