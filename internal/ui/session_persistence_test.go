package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/state"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

// Feature: persisted TUI transcript and session configuration
// Scenario: transcript entries round-trip and omit unsent queued messages.
func TestFeatureTranscriptRoundTrip(t *testing.T) {
	// Given a transcript with every role and one queued user message
	messages := []message{
		{role: roleUser, text: "hello"},
		{role: roleAssistant, text: "hi", complete: true},
		{role: roleReasoning, text: "thinking"},
		{role: roleTool, text: "out", toolID: "t1", toolName: "shell", toolInput: "ls", toolStatus: "ok"},
		{role: roleToolSummary, text: "done"},
		{role: roleCommand, text: "/cost"},
		{role: roleNotice, text: "note"},
		{role: roleError, text: "err"},
		{role: roleUser, text: "queued", delivery: "queued"},
	}
	// When converting to persisted entries and back
	entries := transcriptFromMessages(messages)
	restored := messagesFromTranscript(entries)
	// Then all non-queued entries survive with their rendering fields
	if len(restored) != 8 {
		t.Fatalf("restored %d messages, want 8: %+v", len(restored), restored)
	}
	if restored[1].role != roleAssistant || !restored[1].complete || restored[1].text != "hi" {
		t.Fatalf("assistant not restored complete: %+v", restored[1])
	}
	if restored[3].toolName != "shell" || restored[3].toolInput != "ls" || restored[3].toolStatus != "ok" {
		t.Fatalf("tool fields lost: %+v", restored[3])
	}
	for _, msg := range restored {
		if msg.delivery == "queued" {
			t.Fatal("queued message must not be persisted")
		}
	}
}

// Scenario: restored config applies defaults, while explicit flags win and update the record.
func TestFeatureSessionConfigPrecedence(t *testing.T) {
	// Given defaults from config and a stored session config
	m := testModel(t)
	cfg := &config.Config{
		Model:       "config-model",
		Budget:      5,
		Permissions: config.Permissions{Mode: "open"},
	}
	cfg.Defaults()
	m.opts.Cfg = cfg
	m.opts.Warden.Model = ""
	m.opts.Warden.Budget = 0
	m.opts.Warden.PermissionMode = "open"
	st := state.SessionConfig{Model: "stored-model", AgentMode: "plan", Budget: 7.5, PermissionMode: "guarded"}

	// When no explicit flags are present
	changed := m.reconcileStoredConfig(&st)
	// Then the stored session wins over config defaults
	if changed {
		t.Fatal("stored config should not be marked changed without explicit flags")
	}
	if cfg.Model != "stored-model" || m.opts.Warden.Model != "stored-model" {
		t.Fatalf("stored model not applied: cfg=%q opt=%q", cfg.Model, m.opts.Warden.Model)
	}
	if m.agentMode != "plan" || m.baseBudget != 7.5 || m.currentPermissionMode() != "guarded" {
		t.Fatalf("stored config not applied: agent=%q budget=%v perm=%q", m.agentMode, m.baseBudget, m.currentPermissionMode())
	}

	// When explicit CLI overrides are present
	m2 := testModel(t)
	cfg2 := &config.Config{Model: "cli-model", Budget: 3, Permissions: config.Permissions{Mode: "open"}}
	cfg2.Defaults()
	m2.opts.Cfg = cfg2
	m2.opts.ExplicitModel = true
	m2.opts.ExplicitBudget = true
	m2.opts.ExplicitPermissions = true
	m2.opts.Warden.Model = "cli-model"
	m2.opts.Warden.Budget = 3
	m2.opts.Warden.PermissionMode = "open"
	st2 := state.SessionConfig{Model: "stored-model", AgentMode: "plan", Budget: 7.5, PermissionMode: "guarded"}
	changed = m2.reconcileStoredConfig(&st2)
	// Then explicit flags win and require writing the updated record
	if !changed {
		t.Fatal("explicit flags should mark stored config changed")
	}
	if st2.Model != "cli-model" || st2.Budget != 3 || st2.PermissionMode != "open" {
		t.Fatalf("explicit overrides not applied: %+v", st2)
	}
	if m2.agentMode != "plan" {
		t.Fatalf("agent mode should stay restored: %q", m2.agentMode)
	}
}

// Scenario: a second instance or --ephemeral runs isolated without persistent artifacts.
func TestFeatureEphemeralAndLockedInstanceAreIsolated(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Model: "m", StateFile: filepath.Join(t.TempDir(), "state.json")}
	cfg.Defaults()
	runner := &warden.Runner{Cfg: cfg}

	// Given --ephemeral
	m := &Model{opts: Options{Cfg: cfg, Runner: runner, Ephemeral: true, Warden: warden.Options{Workdir: dir}}}
	if err := m.bootstrapPersistence(); err != nil {
		t.Fatal(err)
	}
	// Then it does not lock or persist
	if m.persistent || m.store != nil || !m.opts.Warden.Ephemeral {
		t.Fatalf("ephemeral bootstrap persisted state: persistent=%v store=%v", m.persistent, m.store)
	}

	// Given another persistent instance already owns the workdir lock
	owner := state.NewSessionStore(cfg.StateFile, dir)
	locked, err := owner.Lock()
	if err != nil || !locked {
		t.Fatalf("owner lock: %v %v", locked, err)
	}
	defer owner.Unlock()
	m2 := &Model{opts: Options{Cfg: cfg, Runner: runner, Warden: warden.Options{Workdir: dir}}}
	if err := m2.bootstrapPersistence(); err != nil {
		t.Fatal(err)
	}
	// When the second instance starts, Then it degrades to ephemeral with a notice
	if m2.persistent || m2.store != nil || !m2.opts.Warden.Ephemeral {
		t.Fatalf("second instance did not degrade to ephemeral: persistent=%v", m2.persistent)
	}
	found := false
	for _, msg := range m2.messages {
		if strings.Contains(msg.text, "ephemeral") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing ephemeral notice: %+v", m2.messages)
	}
}

// Scenario: /new removes the persisted record and /workdir refuses a directory with a saved session.
func TestFeatureNewAndWorkdirCollisionPersistence(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	current := t.TempDir()
	target := t.TempDir()
	storeA := state.NewSessionStore(stateFile, current)
	if locked, err := storeA.Lock(); err != nil || !locked {
		t.Fatalf("lock A: %v %v", locked, err)
	}
	defer storeA.Unlock()
	if err := storeA.Save(&state.SessionRecord{EngineSessionID: "ses_a"}); err != nil {
		t.Fatal(err)
	}
	m := testModel(t)
	m.opts.Cfg.StateFile = stateFile
	m.store = storeA
	m.persistent = true
	m.opts.Warden.Workdir = current
	m.snap.Workdir = current

	// Given a persisted session in the target directory
	storeB := state.NewSessionStore(stateFile, target)
	if err := storeB.Save(&state.SessionRecord{EngineSessionID: "ses_b"}); err != nil {
		t.Fatal(err)
	}
	// When /workdir points to it, Then the move is refused and current stays intact
	if cmd := m.command("/workdir " + target); cmd != nil {
		t.Fatal("colliding workdir command should be refused synchronously")
	}
	if m.currentWorkdir() != current {
		t.Fatalf("workdir changed to %q, want %q", m.currentWorkdir(), current)
	}
	if !strings.Contains(m.messages[len(m.messages)-1].text, "already has a persisted session") {
		t.Fatalf("missing collision notice: %+v", m.messages[len(m.messages)-1])
	}

	// When /new runs, Then the current persisted record is removed
	if cmd := m.command("/new"); cmd != nil {
		t.Fatal("/new without a live session should be synchronous")
	}
	if has, err := storeA.HasRecord(); err != nil || has {
		t.Fatalf("/new did not remove record: has=%v err=%v", has, err)
	}
}
