package economy

import (
	"os"
	"path/filepath"
	"testing"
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
