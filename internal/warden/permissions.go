package warden

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/esdras-schonevald/open-warden/internal/engine"
)

// Allowlist is the set of paths an interactive session may access without a
// formal confirmation. Directories cover their whole subtree; files match the
// exact path only.
type Allowlist struct {
	Dirs  []string
	Files []string
}

// State returns the JSON-friendly snapshot shared with the engine plugin.
func (a Allowlist) State(workdir, mode string) engine.PermissionState {
	return engine.PermissionState{
		Mode:    NormalizePermissionMode(mode),
		Workdir: workdir,
		Dirs:    append([]string(nil), a.Dirs...),
		Files:   append([]string(nil), a.Files...),
	}
}

// AllowlistFromState reconstructs an Allowlist from a permission state.
func AllowlistFromState(st engine.PermissionState) Allowlist {
	return Allowlist{Dirs: append([]string(nil), st.Dirs...), Files: append([]string(nil), st.Files...)}
}

// ExpandPath expands a leading ~ and environment variables. Relative paths
// are left for ResolvePath to anchor.
func ExpandPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			raw = home
		}
	} else if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
		}
	}
	return os.ExpandEnv(raw)
}

// ResolvePath expands raw and makes it absolute relative to base.
func ResolvePath(raw, base string) string {
	raw = ExpandPath(raw)
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		if strings.TrimSpace(base) == "" {
			base = "."
		}
		raw = filepath.Join(base, raw)
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(raw)
}

// canonicalizePath resolves symlinks on the deepest existing ancestor and
// preserves the remaining suffix. This makes not-yet-created files comparable
// with created ones and resolves symlinked parent directories.
func canonicalizePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	path = filepath.Clean(path)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	cur := path
	var suffix []string
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				real = filepath.Join(real, suffix[i])
			}
			return filepath.Clean(real)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// NormalizeWorkdir resolves a workdir to an existing absolute canonical
// directory. Empty input falls back to fallback, then to the current directory.
func NormalizeWorkdir(raw, fallback string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = strings.TrimSpace(fallback)
	}
	if raw == "" {
		raw = "."
	}
	abs := ResolvePath(raw, ".")
	if abs == "" {
		return "", fmt.Errorf("invalid workdir %q", raw)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("workdir %s: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %s is not a directory", abs)
	}
	return canonicalizePath(abs), nil
}

func pathWithin(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func (a Allowlist) dedupe() Allowlist {
	out := Allowlist{}
	seenDir := map[string]bool{}
	for _, d := range a.Dirs {
		if d == "" || seenDir[d] {
			continue
		}
		seenDir[d] = true
		out.Dirs = append(out.Dirs, d)
	}
	seenFile := map[string]bool{}
	for _, f := range a.Files {
		if f == "" || seenDir[f] || seenFile[f] {
			continue
		}
		seenFile[f] = true
		out.Files = append(out.Files, f)
	}
	return out
}

// AllowsDir reports whether a directory is inside an allowlisted directory.
func (a Allowlist) AllowsDir(dir string) bool {
	dir = canonicalizePath(dir)
	if dir == "" {
		return false
	}
	for _, allowed := range a.Dirs {
		if pathWithin(dir, allowed) {
			return true
		}
	}
	return false
}

// AllowsPath reports whether a file or directory path is allowlisted.
func (a Allowlist) AllowsPath(path string) bool {
	candidates := []string{filepath.Clean(path), canonicalizePath(path)}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		for _, dir := range a.Dirs {
			if pathWithin(candidate, dir) {
				return true
			}
		}
		for _, file := range a.Files {
			if candidate == file {
				return true
			}
		}
	}
	return false
}

// AllowsInputPath reports whether a tool-supplied path argument is allowlisted.
// Relative paths resolve against the active workdir; glob prefixes are checked
// by their concrete directory footprint.
func (a Allowlist) AllowsInputPath(raw, workdir string) bool {
	raw = ExpandPath(raw)
	if raw == "" {
		return false
	}
	if strings.ContainsAny(raw, "*?[") {
		idx := strings.IndexAny(raw, "*?[")
		prefix := raw[:idx]
		if slash := strings.LastIndex(prefix, string(os.PathSeparator)); slash >= 0 {
			prefix = prefix[:slash]
			if prefix == "" {
				prefix = string(os.PathSeparator)
			}
		} else {
			prefix = "."
		}
		resolved := ResolvePath(prefix, workdir)
		return resolved != "" && (a.AllowsPath(resolved) || a.AllowsDir(resolved))
	}
	resolved := ResolvePath(raw, workdir)
	return resolved != "" && a.AllowsPath(resolved)
}

// CoversResourcePattern reports whether every path matched by an engine
// external_directory resource pattern is inside an allowed directory.
func (a Allowlist) CoversResourcePattern(resource string) bool {
	resource = strings.TrimSpace(resource)
	if resource == "" || resource == "*" {
		return false
	}
	if strings.HasSuffix(resource, "/*") {
		resource = strings.TrimSuffix(resource, "/*")
	} else if strings.HasSuffix(resource, string(os.PathSeparator)+"*") {
		resource = strings.TrimSuffix(resource, string(os.PathSeparator)+"*")
	}
	if strings.ContainsAny(resource, "*?[") {
		return false
	}
	if !filepath.IsAbs(resource) {
		return false
	}
	return a.AllowsDir(resource)
}

func wardenConfigDir() string {
	if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, "open-warden")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "open-warden")
	}
	return ""
}

func engineXDGDirs() []string {
	home, _ := os.UserHomeDir()
	base := func(env, fallback string) string {
		if v := os.Getenv(env); v != "" {
			return v
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, filepath.FromSlash(fallback))
	}
	var out []string
	if dir := base("XDG_CONFIG_HOME", ".config"); dir != "" {
		out = append(out, filepath.Join(dir, "opencode"))
	}
	if dir := base("XDG_DATA_HOME", ".local/share"); dir != "" {
		out = append(out, filepath.Join(dir, "opencode"))
	}
	if dir := base("XDG_CACHE_HOME", ".cache"); dir != "" {
		out = append(out, filepath.Join(dir, "opencode"))
	}
	if dir := base("XDG_STATE_HOME", ".local/state"); dir != "" {
		out = append(out, filepath.Join(dir, "opencode"))
	}
	return out
}

// permissionAllowlist builds the interactive allowlist from the active
// workdir, configured exceptions, execution parameters and the standard
// directories used by warden and the engine.
func (r *Runner) permissionAllowlist(workdir string, extra []string) (Allowlist, error) {
	var allow Allowlist
	addDir := func(path string) {
		if path == "" {
			return
		}
		allow.Dirs = append(allow.Dirs, canonicalizePath(path))
	}
	addFile := func(path string) {
		if path == "" {
			return
		}
		allow.Files = append(allow.Files, canonicalizePath(path))
	}
	addPath := func(raw, base string) {
		resolved := ResolvePath(raw, base)
		if resolved == "" {
			return
		}
		if info, err := os.Stat(resolved); err == nil && info.IsDir() {
			addDir(resolved)
			return
		}
		addFile(resolved)
	}

	addDir(workdir)
	if cfgDir := wardenConfigDir(); cfgDir != "" {
		addDir(cfgDir)
	}
	if r != nil && r.Cfg != nil {
		if r.Cfg.StateFile != "" {
			addDir(filepath.Dir(ResolvePath(r.Cfg.StateFile, workdir)))
		}
		if roots, err := r.skillPaths(workdir); err == nil {
			for _, root := range roots {
				addDir(root)
			}
		} else {
			return Allowlist{}, err
		}
		for _, raw := range r.Cfg.Permissions.AllowedPaths {
			addPath(raw, workdir)
		}
		if global := r.Cfg.Prompt.GlobalFile; global != "" {
			addPath(global, workdir)
		}
		for _, spec := range r.Cfg.Prompt.Agents {
			if spec.PromptFile != "" {
				addPath(spec.PromptFile, workdir)
			}
		}
		if r.Cfg.MCP != nil {
			for _, server := range r.Cfg.MCP.Servers {
				if server.CWD != "" {
					addPath(ExpandPath(server.CWD), workdir)
				}
			}
		}
	}
	for _, dir := range engineXDGDirs() {
		addDir(dir)
	}
	for _, raw := range extra {
		addPath(raw, workdir)
	}
	return allow.dedupe(), nil
}

// extractInputPaths pulls path-like arguments from a stored tool input
// payload. It is used to auto-allow explicitly supplied files whose parent
// directory is not itself allowlisted.
func extractInputPaths(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var decoded any
	if json.Unmarshal([]byte(raw), &decoded) != nil {
		return nil
	}
	var out []string
	var walk func(value any)
	walk = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, item := range v {
				switch key {
				case "path", "filePath", "file_path", "filepath", "file", "directory", "dir", "cwd", "target", "paths", "files":
					collectStrings(item, &out)
				case "pattern":
					if s, ok := item.(string); ok {
						trimmed := strings.TrimSpace(s)
						if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") || strings.Contains(trimmed, "..") {
							out = append(out, trimmed)
						}
					}
				default:
					walk(item)
				}
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(decoded)
	return out
}

func collectStrings(value any, out *[]string) {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			*out = append(*out, v)
		}
	case []any:
		for _, item := range v {
			collectStrings(item, out)
		}
	}
}

func writePermissionState(statePath string, st engine.PermissionState) error {
	if statePath == "" {
		return nil
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, statePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
