package state

import (
	"os"
	"path/filepath"
	"testing"
)

// Feature: per-directory persistent session store
// Scenario: save and load a session record atomically.
func TestFeatureSessionStoreSaveLoad(t *testing.T) {
	// Given a state file and a canonical workdir
	stateFile := filepath.Join(t.TempDir(), "state.json")
	workdir := filepath.Join(t.TempDir(), "project")
	store := NewSessionStore(stateFile, workdir)
	locked, err := store.Lock()
	if err != nil || !locked {
		t.Fatalf("lock: locked=%v err=%v", locked, err)
	}
	defer store.Unlock()

	// When saving a record with config and transcript
	rec := &SessionRecord{
		EngineSessionID: "ses_123",
		Config: SessionConfig{
			Model: "deepseek-flash", AgentMode: "plan", Budget: 7.5, PermissionMode: "guarded",
		},
		Transcript: []TranscriptMessage{{Role: "user", Text: "hello"}, {Role: "assistant", Text: "hi"}},
	}
	if err := store.Save(rec); err != nil {
		t.Fatal(err)
	}

	// Then it loads back with a versioned schema and private permissions
	got, found, err := store.Load()
	if err != nil || !found {
		t.Fatalf("load: found=%v err=%v", found, err)
	}
	if got.Version != sessionRecordVersion || got.Workdir != workdir || got.EngineSessionID != "ses_123" {
		t.Fatalf("unexpected record: %+v", got)
	}
	if got.Config.Model != "deepseek-flash" || got.Config.AgentMode != "plan" || got.Config.Budget != 7.5 || got.Config.PermissionMode != "guarded" {
		t.Fatalf("unexpected config: %+v", got.Config)
	}
	if len(got.Transcript) != 2 || got.Transcript[0].Text != "hello" {
		t.Fatalf("unexpected transcript: %+v", got.Transcript)
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(stateFile), "sessions", store.key+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %o, want 600", info.Mode().Perm())
	}
}

// Scenario: a second instance cannot acquire the same workdir lock.
func TestFeatureSessionStoreLockExclusive(t *testing.T) {
	// Given one instance holding the workdir lock
	stateFile := filepath.Join(t.TempDir(), "state.json")
	workdir := t.TempDir()
	first := NewSessionStore(stateFile, workdir)
	locked, err := first.Lock()
	if err != nil || !locked {
		t.Fatalf("first lock: locked=%v err=%v", locked, err)
	}
	second := NewSessionStore(stateFile, workdir)

	// When a second instance tries to lock the same workdir
	locked, err = second.Lock()
	// Then it is refused without blocking
	if err != nil || locked {
		t.Fatalf("second lock: locked=%v err=%v", locked, err)
	}

	// When the first releases the lock, the second can acquire it
	if err := first.Unlock(); err != nil {
		t.Fatal(err)
	}
	locked, err = second.Lock()
	if err != nil || !locked {
		t.Fatalf("second lock after unlock: locked=%v err=%v", locked, err)
	}
	_ = second.Unlock()
}

// Scenario: corrupt or unsupported records are reported instead of silently accepted.
func TestFeatureSessionStoreRejectsCorruptRecord(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	workdir := t.TempDir()
	store := NewSessionStore(stateFile, workdir)
	locked, err := store.Lock()
	if err != nil || !locked {
		t.Fatalf("lock: locked=%v err=%v", locked, err)
	}
	defer store.Unlock()
	if err := os.MkdirAll(store.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.recordPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load(); err == nil {
		t.Fatal("expected parse error for corrupt record")
	}
}

// Scenario: /new style removal deletes the active record.
func TestFeatureSessionStoreRemove(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	workdir := t.TempDir()
	store := NewSessionStore(stateFile, workdir)
	if err := store.Save(&SessionRecord{EngineSessionID: "ses_x"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(); err != nil {
		t.Fatal(err)
	}
	if has, err := store.HasRecord(); err != nil || has {
		t.Fatalf("record still present: has=%v err=%v", has, err)
	}
}
