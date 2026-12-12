package economy

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// StoreEntry describes one reversible tool-output side file.
type StoreEntry struct {
	Time       string `json:"time"`
	Tool       string `json:"tool"`
	Command    string `json:"command,omitempty"`
	Path       string `json:"path"`
	Bytes      int    `json:"bytes"`
	Lines      int    `json:"lines"`
	Mode       string `json:"mode,omitempty"`
	Summarized bool   `json:"summarized,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

var indexMu sync.Mutex

// ContextDir returns the side-file directory for a state file path.
func ContextDir(stateFile string) string {
	if strings.TrimSpace(stateFile) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(stateFile), "context")
}

// StoreOutput writes the original tool output to a deterministic side file and
// appends one metadata entry to index.jsonl. Existing files are not rewritten.
func StoreOutput(dir, tool, command, output string, mode Mode, summarized, truncated bool) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(tool + "\x00" + command + "\x00" + output))
	name := sanitizeName(tool) + "-" + hex.EncodeToString(sum[:8]) + ".log"
	path := filepath.Join(dir, name)
	abs := absolute(path)
	entry := StoreEntry{
		Time: time.Now().UTC().Format(time.RFC3339), Tool: tool, Command: command,
		Path: abs, Bytes: len(output), Lines: countLines(output),
		Mode: string(mode), Summarized: summarized, Truncated: truncated,
	}
	if _, err := os.Stat(path); err == nil {
		if !indexHas(dir, abs) {
			_ = appendIndex(dir, entry)
		}
		return abs, nil
	}
	if err := os.WriteFile(path, []byte(output), 0o600); err != nil {
		return "", err
	}
	if err := appendIndex(dir, entry); err != nil {
		// The side file is still useful without the index.
		return abs, nil
	}
	return abs, nil
}

func indexHas(dir, path string) bool {
	entries, err := ReadIndex(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Path == path {
			return true
		}
	}
	return false
}

func appendIndex(dir string, entry StoreEntry) error {
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return withIndexLock(dir, func() error {
		f, err := os.OpenFile(filepath.Join(dir, "index.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.Write(raw)
		return err
	})
}

// PruneStats summarizes a context retention pass.
type PruneStats struct {
	FilesRemoved   int   `json:"files_removed"`
	EntriesRemoved int   `json:"entries_removed"`
	EntriesKept    int   `json:"entries_kept"`
	BytesFreed     int64 `json:"bytes_freed"`
}

// PruneContext removes side files older than cutoff and rewrites the index.
// When dryRun is true it only reports what would be removed.
func PruneContext(dir string, cutoff time.Time, dryRun bool) (PruneStats, error) {
	var stats PruneStats
	if dir == "" {
		return stats, nil
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return stats, nil
		}
		return stats, err
	}
	err := withIndexLock(dir, func() error {
		entries, err := ReadIndex(dir)
		if err != nil {
			return err
		}
		keep := entries[:0]
		known := map[string]bool{}
		for _, entry := range entries {
			known[entry.Path] = true
			expired := false
			if t, err := time.Parse(time.RFC3339, entry.Time); err == nil && t.Before(cutoff) {
				expired = true
			}
			if _, err := os.Stat(entry.Path); err != nil {
				expired = true
			}
			if !expired {
				keep = append(keep, entry)
				continue
			}
			stats.EntriesRemoved++
			if info, err := os.Stat(entry.Path); err == nil {
				if dryRun {
					stats.FilesRemoved++
					stats.BytesFreed += info.Size()
				} else if os.Remove(entry.Path) == nil {
					stats.FilesRemoved++
					stats.BytesFreed += info.Size()
				}
			}
		}
		stats.EntriesKept = len(keep)
		// Orphaned .log files are pruned by modification time.
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			name := f.Name()
			if f.IsDir() || !strings.HasSuffix(name, ".log") {
				continue
			}
			path := filepath.Join(dir, name)
			abs := absolute(path)
			if known[abs] {
				continue
			}
			info, err := f.Info()
			if err != nil || !info.ModTime().Before(cutoff) {
				continue
			}
			if dryRun {
				stats.FilesRemoved++
				stats.BytesFreed += info.Size()
				continue
			}
			if os.Remove(path) == nil {
				stats.FilesRemoved++
				stats.BytesFreed += info.Size()
			}
		}
		if dryRun {
			return nil
		}
		return writeIndex(dir, keep)
	})
	return stats, err
}

func writeIndex(dir string, entries []StoreEntry) error {
	tmp := filepath.Join(dir, "index.jsonl.tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			f.Close()
			return err
		}
		if _, err := f.Write(append(raw, '\n')); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "index.jsonl"))
}

func withIndexLock(dir string, fn func() error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	indexMu.Lock()
	defer indexMu.Unlock()
	f, err := os.OpenFile(filepath.Join(dir, ".index.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// ReadIndex reads the metadata index, oldest first. Malformed lines are
// skipped so a partial write never breaks the interface.
func ReadIndex(dir string) ([]StoreEntry, error) {
	if dir == "" {
		return nil, nil
	}
	f, err := os.Open(filepath.Join(dir, "index.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []StoreEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry StoreEntry
		if json.Unmarshal([]byte(line), &entry) == nil {
			out = append(out, entry)
		}
	}
	return out, sc.Err()
}

// LastEntries returns the newest n entries (oldest first).
func LastEntries(dir string, n int) ([]StoreEntry, error) {
	entries, err := ReadIndex(dir)
	if err != nil || n <= 0 || len(entries) <= n {
		return entries, err
	}
	return entries[len(entries)-n:], nil
}

func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func sanitizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "tool"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "tool"
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}
