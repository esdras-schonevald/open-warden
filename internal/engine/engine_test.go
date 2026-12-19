package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		stderr string
		exit   int
		want   ErrClass
	}{
		{"Error: 429 Too Many Requests", 1, ErrRateLimit},
		{"insufficient_balance", 1, ErrQuota},
		{"payment required", 1, ErrQuota},
		{"connection reset", 1, ErrUnavailable},
		{"", 0, ErrNone},
	}
	for _, c := range cases {
		if got := Classify(c.stderr, c.exit, false); got != c.want {
			t.Errorf("Classify(%q)=%s want %s", c.stderr, got, c.want)
		}
	}
	if got := Classify("", 0, true); got != ErrTimeout {
		t.Errorf("timeout not detected: %s", got)
	}
}

func TestSanitize(t *testing.T) {
	in := "opencode failed (OpenCode v2) OPENCODE_TOKEN"
	out := Sanitize(in)
	if strings.Contains(strings.ToLower(out), "opencode") {
		t.Fatalf("engine branding leaked: %s", out)
	}
}

func TestBuildArgs(t *testing.T) {
	args := buildArgs(Options{
		Model: "p/m", SessionID: "ses_1", Prompt: "hi",
		Workdir: "/w", AutoApprove: true, Standalone: true,
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{"run", "--format json", "--standalone", "--auto",
		"--model p/m", "/w hi"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
}

func TestPrepareSubagents(t *testing.T) {
	env, cleanup, err := PrepareSubagents(SubagentPolicy{Enabled: true, Model: "p/sub"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(env) != 1 || !strings.HasPrefix(env[0], "OPENCODE_CONFIG=") {
		t.Fatalf("unexpected env: %v", env)
	}
	if _, err := os.Stat(strings.TrimPrefix(env[0], "OPENCODE_CONFIG=")); err != nil {
		t.Fatalf("config file missing: %v", err)
	}
}

func TestPrepareConfigEconomy(t *testing.T) {
	eco := &config.Economy{Mode: "balanced"}
	eco.Defaults()
	env, cleanup, err := PrepareConfig(ConfigOptions{Economy: eco})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(env) != 1 {
		t.Fatalf("expected config env, got %v", env)
	}
	path := strings.TrimPrefix(env[0], "OPENCODE_CONFIG=")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tool_output", "max_lines", "compaction", "keep", "media"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("config missing %q: %s", want, raw)
		}
	}

	off := &config.Economy{Mode: "off"}
	env, cleanup, err = PrepareConfig(ConfigOptions{Economy: off})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(env) != 0 {
		t.Fatalf("economy off should not generate config: %v", env)
	}
}

func TestPrepareConfigSubagentModelOnly(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		Subagents: SubagentPolicy{Enabled: true, Model: "siliconflow/zai-org/GLM-5.3-Flash"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	raw, _ := os.ReadFile(strings.TrimPrefix(env[0], "OPENCODE_CONFIG="))
	if !strings.Contains(string(raw), `"agent"`) ||
		!strings.Contains(string(raw), "siliconflow/zai-org/GLM-5.3-Flash") {
		t.Fatalf("subagent model missing: %s", raw)
	}
	if strings.Contains(string(raw), `"prompt"`) {
		t.Fatalf("subagent prompt must not be user-configurable: %s", raw)
	}
}

func TestPrepareConfigDisablesTools(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		DisableTools: []string{"question", "execute"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var path string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
		}
	}
	if path == "" {
		t.Fatal("config path missing")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Agent map[string]struct {
			Tools map[string]bool `json:"tools"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	build, ok := doc.Agent["build"]
	if !ok || build.Tools["execute"] || build.Tools["question"] {
		t.Fatalf("build tools not disabled: %s", string(raw))
	}
	if _, ok := doc.Agent["explore"]; !ok {
		t.Fatalf("subagent tools not disabled: %s", string(raw))
	}
}

func TestPrepareConfigInteractivePlugin(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	var path string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
		}
	}
	if path == "" {
		t.Fatal("config path missing")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Plugins []string `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Plugins) != 2 {
		t.Fatalf("plugin path missing: %s", raw)
	}
	pluginFile := filepath.Join(doc.Plugins[0], "index.js")
	js, err := os.ReadFile(pluginFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`name: "question"`, `name: "confirm"`, "only_options"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("plugin missing %q", want)
		}
	}
	guardFile := filepath.Join(doc.Plugins[1], "index.js")
	guardJS, err := os.ReadFile(guardFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guardJS), "warden.workdir-guard") {
		t.Fatalf("workdir guard body missing: %s", guardJS)
	}
	cleanup()
	for _, dir := range doc.Plugins {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("cleanup did not remove plugin dir: %v", err)
		}
	}
}

func TestPrepareConfigInteractivePermissions(t *testing.T) {
	state := &PermissionState{Mode: "guarded", Workdir: "/tmp/project", Dirs: []string{"/tmp/project"}, Files: []string{"/tmp/project/a.txt"}}
	env, cleanup, err := PrepareConfig(ConfigOptions{
		Interactive:     true,
		Permissions:     map[string]any{"external_directory": "ask", "shell": "ask"},
		PermissionState: state,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	values := map[string]string{}
	for _, kv := range env {
		if i := strings.Index(kv, "="); i > 0 {
			values[kv[:i]] = kv[i+1:]
		}
	}
	raw, err := os.ReadFile(values["OPENCODE_CONFIG"])
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permission map[string]string `json:"permission"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Permission["external_directory"] != "ask" || doc.Permission["shell"] != "ask" {
		t.Fatalf("permission config missing: %s", raw)
	}
	statePath := values["WARDEN_PERMISSION_STATE"]
	if statePath == "" {
		t.Fatalf("permission state env missing: %v", env)
	}
	stateRaw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var got PermissionState
	if err := json.Unmarshal(stateRaw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Workdir != state.Workdir || got.Mode != state.Mode || len(got.Files) != 1 || got.Files[0] != state.Files[0] {
		t.Fatalf("permission state = %+v, want %+v", got, state)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.0.29", "2.0.29", 0},
		{"2.5.1", "2.0.29", 1},
		{"2.2.1", "2.2.2", -1},
		{"v2.5.1", "2.5.0", 1},
		{"2.5.1-beta", "2.5.1", 0},
		{"3.0.0", "2.99.99", 1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
	if got := parseVersion("opencode v2.5.1\n"); got != "2.5.1" {
		t.Errorf("parseVersion = %q", got)
	}
}

func TestPrepareConfigImageModel(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		Providers: map[string]ProviderOverride{
			"siliconflow-images": {
				BaseURL: "http://127.0.0.1/gw/siliconflow-images/v1",
				Package: "@opencode/ai/providers/openai-compatible",
				ModelDefs: map[string]ModelDef{
					"Tongyi-MAI/Z-Image-Turbo": {Name: "Z-Image Turbo", Type: "image", Input: []string{"text"}, Output: []string{"image"}},
				},
			},
		},
		ImageModel: "siliconflow-images/Tongyi-MAI/Z-Image-Turbo",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var path string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	exp, _ := doc["experimental"].(map[string]any)
	img, _ := exp["image_generate"].(map[string]any)
	if img["model"] != "siliconflow-images/Tongyi-MAI/Z-Image-Turbo" {
		t.Fatalf("image model missing: %s", raw)
	}
	providers, _ := doc["providers"].(map[string]any)
	p, _ := providers["siliconflow-images"].(map[string]any)
	models, _ := p["models"].(map[string]any)
	def, _ := models["Tongyi-MAI/Z-Image-Turbo"].(map[string]any)
	if def["type"] != "image" {
		t.Fatalf("image model def missing: %s", raw)
	}
}

func TestPrepareConfigCodeMode(t *testing.T) {
	cases := []struct {
		mode string
		want map[string]bool
	}{
		{"full", map[string]bool{"full_codemode": true}},
		{"repl", map[string]bool{"full_codemode": true, "codemode_vm": true, "codemode_agents": true, "codemode_repl": true}},
		{"off", map[string]bool{}},
	}
	for _, c := range cases {
		env, cleanup, err := PrepareConfig(ConfigOptions{CodeMode: c.mode})
		if err != nil {
			t.Fatal(err)
		}
		var path string
		for _, kv := range env {
			if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
				path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
			}
		}
		if path == "" {
			if len(c.want) > 0 {
				t.Fatalf("mode %s: config path missing", c.mode)
			}
			continue
		}
		raw, err := os.ReadFile(path)
		cleanup()
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		exp, _ := doc["experimental"].(map[string]any)
		for key, on := range c.want {
			if got, _ := exp[key].(bool); got != on {
				t.Fatalf("mode %s: %s=%v, want %v (%s)", c.mode, key, got, on, raw)
			}
		}
		if c.mode == "off" && len(exp) > 0 {
			t.Fatalf("off should not set experimental: %s", raw)
		}
	}
}

func TestPrepareConfigSkills(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{Skills: []string{"/skills/a", "/skills/b"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(env) != 1 {
		t.Fatalf("env = %v", env)
	}
	raw, err := os.ReadFile(strings.TrimPrefix(env[0], "OPENCODE_CONFIG="))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Skills struct {
			Paths []string `json:"paths"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Skills.Paths) != 2 || cfg.Skills.Paths[0] != "/skills/a" {
		t.Fatalf("skills paths = %v", cfg.Skills.Paths)
	}
}

func TestPrepareConfigMCP(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		MCP: map[string]any{
			"playwright": map[string]any{"type": "local", "command": []string{"npx", "@playwright/mcp"}, "codemode": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var path string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	mcp, _ := doc["mcp"].(map[string]any)
	servers, _ := mcp["servers"].(map[string]any)
	if _, ok := servers["playwright"]; !ok {
		t.Fatalf("mcp server missing: %s", raw)
	}
}

func TestPrepareConfigToolGuard(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		ToolTimeout: 30 * time.Second,
		ToolRetries: 2,
		Interactive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	values := map[string]string{}
	for _, kv := range env {
		if i := strings.Index(kv, "="); i > 0 {
			values[kv[:i]] = kv[i+1:]
		}
	}
	if values["WARDEN_TOOL_TIMEOUT_MS"] != "30000" || values["WARDEN_TOOL_RETRIES"] != "2" {
		t.Fatalf("tool guard env missing: %v", env)
	}
	raw, err := os.ReadFile(values["OPENCODE_CONFIG"])
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Plugins []string `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Plugins) != 3 {
		t.Fatalf("plugins = %v", doc.Plugins)
	}
	for _, dir := range doc.Plugins {
		if _, err := os.Stat(filepath.Join(dir, "index.js")); err != nil {
			t.Fatalf("plugin file missing in %s: %v", dir, err)
		}
	}
	guard, _ := os.ReadFile(filepath.Join(doc.Plugins[2], "index.js"))
	if !strings.Contains(string(guard), "warden.tool-guard") {
		t.Fatalf("tool guard body missing: %s", guard)
	}
}

func TestPrepareConfigPlanStaysPrimary(t *testing.T) {
	env, cleanup, err := PrepareConfig(ConfigOptions{
		Subagents:    SubagentPolicy{Enabled: true, Model: "p/sub"},
		DisableTools: []string{"execute"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var path string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			path = strings.TrimPrefix(kv, "OPENCODE_CONFIG=")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Agent map[string]struct {
			Model string          `json:"model"`
			Tools map[string]bool `json:"tools"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	plan := doc.Agent["plan"]
	if plan.Model != "" {
		t.Fatalf("plan must follow the session model, got %q", plan.Model)
	}
	if plan.Tools["execute"] {
		t.Fatal("plan should inherit disabled tools")
	}
	if doc.Agent["explore"].Model != "p/sub" {
		t.Fatalf("subagent model missing: %s", string(raw))
	}
}

func TestVersionIncludesStderr(t *testing.T) {
	dir := t.TempDir()
	bin := dir + "/fake-engine"
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'EACCES: permission denied /data/share/opencode/log' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Version(context.Background(), bin)
	if err == nil || !strings.Contains(err.Error(), "permission denied /data/share/engine/log") {
		t.Fatalf("version error = %v", err)
	}
}
