package warden

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/engineserver"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
)

func TestPermissionAllowlistIncludesConfiguredAndSuppliedPaths(t *testing.T) {
	workdir := t.TempDir()
	extra := t.TempDir()
	allowed := t.TempDir()
	allowedFile := filepath.Join(allowed, "secret.txt")
	if err := os.WriteFile(allowedFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(t.TempDir(), "state.json")
	cfg := &config.Config{
		StateFile: stateFile,
		Permissions: config.Permissions{
			AllowedPaths: []string{allowedFile},
		},
	}
	cfg.Defaults()
	r := &Runner{Cfg: cfg, Lim: limiter.New(registry.LimitsFor, nil)}
	allow, err := r.permissionAllowlist(workdir, []string{extra})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(workdir, "a.txt"),
		filepath.Join(extra, "b.txt"),
		allowedFile,
		filepath.Join(filepath.Dir(stateFile), "state.json"),
	} {
		if !allow.AllowsPath(path) {
			t.Fatalf("path not allowlisted: %s", path)
		}
	}
	if allow.AllowsPath(filepath.Join(t.TempDir(), "outside.txt")) {
		t.Fatal("unrelated outside path must not be allowlisted")
	}
}

func TestShouldAutoAllowPermissionShellAndExternal(t *testing.T) {
	workdir := t.TempDir()
	extraFile := filepath.Join(t.TempDir(), "allowed.txt")
	if err := os.WriteFile(extraFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Permissions: config.Permissions{AllowedPaths: []string{extraFile}}}
	cfg.Defaults()
	r := &Runner{Cfg: cfg, Lim: limiter.New(registry.LimitsFor, nil)}
	allow, err := r.permissionAllowlist(workdir, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{
		Runner:         r,
		Cfg:            cfg,
		workdir:        workdir,
		allowlist:      allow,
		permissionMode: "open",
		toolInputs: map[string]string{
			"ses|msg|allowed": `{"path":"` + extraFile + `"}`,
			"ses|msg|outside": `{"path":"/etc/passwd"}`,
		},
	}
	if !s.shouldAutoAllowPermission("ses", "msg", "allowed", "shell", []string{"ls *"}) {
		t.Fatal("open mode should auto-allow shell requests")
	}
	if !s.shouldAutoAllowPermission("ses", "msg", "outside", "external_directory", []string{"/etc/*"}) {
		t.Fatal("open mode should auto-allow external requests")
	}
	if err := s.SetPermissionMode("guarded"); err != nil {
		t.Fatal(err)
	}
	if s.shouldAutoAllowPermission("ses", "msg", "allowed", "shell", []string{"ls *"}) {
		t.Fatal("guarded mode must ask for shell requests")
	}
	if !s.shouldAutoAllowPermission("ses", "msg", "allowed", "external_directory", []string{workdir + "/*"}) {
		t.Fatal("workdir subtree should be auto-allowed in guarded mode")
	}
	if s.shouldAutoAllowPermission("ses", "msg", "outside", "external_directory", []string{"/etc/*"}) {
		t.Fatal("resource pattern outside allowlist must ask in guarded mode")
	}
	if !s.shouldAutoAllowPermission("ses", "msg", "allowed", "external_directory", []string{filepath.Dir(extraFile) + "/*"}) {
		t.Fatal("exact allowlisted tool input should be auto-allowed in guarded mode")
	}
	if s.shouldAutoAllowPermission("ses", "msg", "outside", "external_directory", []string{filepath.Dir(extraFile) + "/*"}) {
		t.Fatal("non-allowlisted tool input must ask in guarded mode")
	}
}

func TestMoveWorkdirResolvesRelativeAndPersistsState(t *testing.T) {
	var moved string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_test/move" {
			var body struct {
				Directory string `json:"directory"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			moved = body.Directory
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "permission-state.json")
	cfg := &config.Config{StateFile: filepath.Join(t.TempDir(), "state.json")}
	cfg.Defaults()
	r := &Runner{Cfg: cfg, Lim: limiter.New(registry.LimitsFor, nil)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{
		Runner:    r,
		Cfg:       cfg,
		ID:        "ses_test",
		ctx:       ctx,
		server:    &engineserver.Server{URL: ts.URL, Password: "secret"},
		events:    make(chan SessionEvent, 8),
		workdir:   root,
		statePath: statePath,
		Options:   Options{Workdir: root},
		status:    "idle",
	}
	dir, err := s.MoveWorkdir(ctx, "sub")
	if err != nil {
		t.Fatalf("move workdir: %v", err)
	}
	if dir != sub || moved != sub {
		t.Fatalf("dir=%q moved=%q want %q", dir, moved, sub)
	}
	if s.Workdir() != sub {
		t.Fatalf("session workdir = %q", s.Workdir())
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("permission state not written: %v", err)
	}
	var st struct {
		Workdir string   `json:"workdir"`
		Dirs    []string `json:"dirs"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if st.Workdir != sub {
		t.Fatalf("permission state workdir = %q, want %q", st.Workdir, sub)
	}
}
