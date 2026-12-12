package economy

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreIndex(t *testing.T) {
	dir := t.TempDir()
	output := "line one\nline two\n"
	path, err := StoreOutput(dir, "shell", "go test ./...", output, ModeBalanced, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if mode := fileMode(t, path); mode != 0o600 {
		t.Fatalf("side file mode = %o", mode)
	}
	entries, err := ReadIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	entry := entries[0]
	if entry.Path != path || entry.Tool != "shell" || entry.Command != "go test ./..." ||
		entry.Bytes != len(output) || entry.Lines != 2 || !entry.Summarized {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	last, err := LastEntries(dir, 1)
	if err != nil || len(last) != 1 || last[0].Path != path {
		t.Fatalf("last entries: %+v %v", last, err)
	}
	// Storing the same output again must not grow the index.
	if _, err := StoreOutput(dir, "shell", "go test ./...", output, ModeBalanced, true, false); err != nil {
		t.Fatal(err)
	}
	entries, _ = ReadIndex(dir)
	if len(entries) != 1 {
		t.Fatalf("duplicate index entries: %+v", entries)
	}
}

func TestContextDir(t *testing.T) {
	if got := ContextDir("/data/state/state.json"); got != "/data/state/context" {
		t.Fatalf("ContextDir = %q", got)
	}
	if got := ContextDir(""); got != "" {
		t.Fatalf("empty ContextDir = %q", got)
	}
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestContextDirRelative(t *testing.T) {
	got := ContextDir(filepath.Join("tmp", "state.json"))
	if got != filepath.Join("tmp", "context") {
		t.Fatalf("relative ContextDir = %q", got)
	}
}

func TestPruneContext(t *testing.T) {
	dir := t.TempDir()
	oldPath, err := StoreOutput(dir, "shell", "old", "old output\n", ModeBalanced, true, false)
	if err != nil {
		t.Fatal(err)
	}
	newPath, err := StoreOutput(dir, "shell", "new", "new output\n", ModeBalanced, true, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := ReadIndex(dir)
	for i := range entries {
		if entries[i].Path == oldPath {
			entries[i].Time = time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
		}
	}
	if err := writeIndex(dir, entries); err != nil {
		t.Fatal(err)
	}
	stats, err := PruneContext(dir, time.Now().Add(-24*time.Hour), false)
	if err != nil {
		t.Fatal(err)
	}
	if stats.FilesRemoved != 1 || stats.EntriesRemoved != 1 || stats.EntriesKept != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("old side file still exists")
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatal("new side file was removed")
	}
	left, _ := ReadIndex(dir)
	if len(left) != 1 || left[0].Path != newPath {
		t.Fatalf("index: %+v", left)
	}
}
