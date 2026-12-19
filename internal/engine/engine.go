// Package engine wraps the internal inference engine binary.
//
// The engine is an implementation detail of open-warden and is never surfaced
// to end users: process output is sanitized and errors are reported in
// warden's own vocabulary (rate_limit, quota, unavailable, budget...).
package engine

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
)

// Minimum engine versions for optional features. The plain one-shot path has
// no hard minimum, but the interactive server and image generation do.
const (
	MinInteractive = "2.5.1"
	MinImage       = "2.2.2"
	MinCodeMode    = "2.5.1"
	MinSkills      = "2.5.1"
)

// Version returns the engine version reported by `<binary> --version`.
func Version(ctx context.Context, binary string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, Sanitize(msg))
	}
	return parseVersion(string(out)), nil
}

func parseVersion(out string) string {
	for _, field := range strings.Fields(out) {
		field = strings.TrimSpace(field)
		if strings.HasPrefix(field, "v") {
			field = strings.TrimPrefix(field, "v")
		}
		if field != "" && field[0] >= '0' && field[0] <= '9' {
			return field
		}
	}
	return strings.TrimSpace(out)
}

// CompareVersions compares dotted versions numerically. Pre-release suffixes
// (e.g. -beta) are ignored for ordering. It returns -1, 0 or 1.
func CompareVersions(a, b string) int {
	as, bs := versionParts(a), versionParts(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	fields := strings.Split(v, ".")
	out := make([]int, 0, len(fields))
	for _, f := range fields {
		n := 0
		for _, r := range f {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		out = append(out, n)
	}
	return out
}

// Event is one streamed event from a run.
type Event struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionID"`
	Error     *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	Part struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"part"`
}

// SessionRef identifies the run session.
type SessionRef struct {
	ID string
}

// SubagentPolicy controls the models and instruction assigned to subagents.
type SubagentPolicy struct {
	Model    string
	Fallback string
	Enabled  bool
}

// Options for a single engine run.
type Options struct {
	Binary      string
	Workdir     string
	Model       string
	SessionID   string
	Prompt      string
	AutoApprove bool
	Standalone  bool
	Subagents   SubagentPolicy
	ExtraEnv    []string
}

// Result carries raw process outcome.
type Result struct {
	ExitCode  int
	Stderr    string
	Stdout    string
	SessionID string
	Duration  time.Duration
}

// ErrClass is a sanitized failure category.
type ErrClass string

const (
	ErrRateLimit   ErrClass = "rate_limit"
	ErrQuota       ErrClass = "quota"
	ErrUnavailable ErrClass = "unavailable"
	ErrTimeout     ErrClass = "timeout"
	ErrBudget      ErrClass = "budget_exceeded"
	ErrNone        ErrClass = ""
)

var rateMarkers = []string{"429", "rate limit", "rate_limit", "ratelimit", "too many requests", "rate-limited", "usage limit", "free-limit"}
var quotaMarkers = []string{"insufficient", "insufficient_balance", "balance", "credit", "quota", "billing", "payment", "402"}

// Classify maps raw stderr/exit code to a sanitized error class.
func Classify(stderr string, exit int, timedOut bool) ErrClass {
	low := strings.ToLower(stderr)
	if timedOut {
		return ErrTimeout
	}
	for _, m := range rateMarkers {
		if strings.Contains(low, m) {
			return ErrRateLimit
		}
	}
	for _, m := range quotaMarkers {
		if strings.Contains(low, m) {
			return ErrQuota
		}
	}
	if exit != 0 {
		return ErrUnavailable
	}
	return ErrNone
}

// Sanitize removes engine-specific branding from user-facing text.
func Sanitize(s string) string {
	s = strings.ReplaceAll(s, "opencode", "engine")
	s = strings.ReplaceAll(s, "OpenCode", "engine")
	s = strings.ReplaceAll(s, "OPENCODE", "ENGINE")
	return s
}

// NewSessionID returns a fresh unique session identifier.
func NewSessionID() string {
	return newID("ses")
}

// NewMessageID returns a fresh unique message identifier.
func NewMessageID() string {
	return newID("msg")
}

func newID(prefix string) string {
	buf := make([]byte, 16)
	if _, err := readRandom(buf); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s_%x", prefix, buf)
}

func readRandom(b []byte) (int, error) {
	f, err := os.Open("/dev/urandom")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Read(b)
}

// subagentNames enumerates the built-in subagent roles whose models the
// warden policy overrides. "plan" is a primary agent in the engine, so it is
// intentionally not in this list: the session model follows the user's choice.
var subagentNames = []string{"explore", "general"}

// toolAgentNames includes the primary agents plus the subagents so economy
// tool disabling stays consistent when the TUI switches to plan mode.
var toolAgentNames = []string{"build", "plan", "explore", "general"}

// ProviderOverride points one provider at warden's local gateway.
type ProviderOverride struct {
	BaseURL string
	Headers map[string]string
	Name    string
	Package string
	Env     []string
	Models  []string
	// ModelDefs carries full model definitions (type, capabilities) used for
	// image or other non-chat models.
	ModelDefs map[string]ModelDef
}

// ModelDef describes one model injected into the engine catalog.
type ModelDef struct {
	Name   string
	Type   string
	Input  []string
	Output []string
}

// PermissionState is the warden-owned allowlist shared with the browser-side
// workdir guard plugin. It mirrors the exact paths that the interactive policy
// treats as already permitted, so the plugin can detect symlink escapes that
// the engine's lexical external_directory check cannot see.
type PermissionState struct {
	Mode    string   `json:"mode,omitempty"`
	Workdir string   `json:"workdir"`
	Dirs    []string `json:"dirs"`
	Files   []string `json:"files"`
}

// ConfigOptions describes the scoped engine configuration generated per run.
type ConfigOptions struct {
	Subagents SubagentPolicy
	Providers map[string]ProviderOverride
	Economy   *config.Economy
	// DisableTools removes tools from the main and subagent agents. Removing a
	// tool also removes its schema and, for Code Mode, its catalog from the
	// system prompt, which is a direct token saving on every request.
	DisableTools []string
	// ImageModel is the engine model reference used by the native image tool.
	ImageModel string
	// CodeMode is off, full or repl.
	CodeMode string
	// MCP is the translated mcp.servers map.
	MCP map[string]any
	// Skills lists extra directories for native SKILL.md discovery. The
	// engine loads a skill body only when the model invokes it.
	Skills []string
	// Interactive loads warden's TUI tools plugin (question and confirm).
	Interactive bool
	// ToolTimeout and ToolRetries load the tool guard plugin that bounds
	// engine tool execution (timeout) and retries safe read-only tools.
	ToolTimeout time.Duration
	ToolRetries int
	// Permissions carries engine-native permission rules (for example
	// external_directory: ask). Applied only by interactive sessions.
	Permissions map[string]any
	// PermissionState is the initial allowlist written for the workdir guard
	// plugin. Required for interactive sessions to guard symlink escapes.
	PermissionState *PermissionState
}

//go:embed interactive_plugin.js
var interactivePluginJS string

//go:embed tool_guard_plugin.js
var toolGuardPluginJS string

//go:embed workdir_guard_plugin.js
var workdirGuardPluginJS string

// PrepareConfig writes a scoped engine config (subagent policy and provider
// gateway overrides) and returns env vars plus a cleanup function.
func PrepareConfig(opts ConfigOptions) ([]string, func(), error) {
	noop := func() {}
	cfg := map[string]any{}

	pol := opts.Subagents
	type agentDef struct {
		Model string          `json:"model,omitempty"`
		Tools map[string]bool `json:"tools,omitempty"`
	}
	agents := map[string]agentDef{}
	if pol.Enabled && pol.Model != "" {
		for _, name := range subagentNames {
			agents[name] = agentDef{Model: pol.Model}
		}
	}
	if len(opts.DisableTools) > 0 {
		tools := make(map[string]bool, len(opts.DisableTools))
		for _, name := range opts.DisableTools {
			if name != "" {
				tools[name] = false
			}
		}
		// Adding only tools keeps every other agent setting at the engine
		// default. Apply the same list to "plan" so switching the TUI to plan
		// mode does not re-enable the tools disabled by economy modes.
		for _, name := range toolAgentNames {
			def := agents[name]
			def.Tools = tools
			agents[name] = def
		}
	}
	if len(agents) > 0 {
		cfg["agent"] = agents
	}

	if eco := opts.Economy; eco != nil && eco.On() {
		if eco.ToolOutput != nil {
			cfg["tool_output"] = map[string]any{
				"max_lines": eco.ToolOutput.MaxLines,
				"max_bytes": eco.ToolOutput.MaxBytes,
			}
		}
		if eco.Compaction != nil {
			cfg["compaction"] = map[string]any{
				"auto":   eco.Compaction.Auto,
				"keep":   map[string]any{"tokens": eco.Compaction.KeepTokens},
				"buffer": eco.Compaction.Buffer,
			}
		}
		if eco.Media != nil {
			cfg["media"] = map[string]any{
				"image": map[string]any{
					"auto_resize":      eco.Media.ImageResize,
					"max_width":        eco.Media.MaxWidth,
					"max_height":       eco.Media.MaxHeight,
					"max_base64_bytes": 1048576,
				},
			}
		}
	}

	if len(opts.Providers) > 0 {
		providers := map[string]any{}
		for id, o := range opts.Providers {
			entry := map[string]any{}
			if o.Name != "" {
				entry["name"] = o.Name
			}
			if o.Package != "" {
				entry["package"] = o.Package
			}
			if len(o.Env) > 0 {
				entry["env"] = o.Env
			}
			if o.BaseURL != "" {
				entry["settings"] = map[string]any{"baseURL": o.BaseURL}
			}
			if len(o.Headers) > 0 {
				entry["headers"] = o.Headers
			}
			if len(o.Models) > 0 || len(o.ModelDefs) > 0 {
				models := map[string]any{}
				for _, m := range o.Models {
					models[m] = map[string]any{"name": m}
				}
				for name, def := range o.ModelDefs {
					model := map[string]any{}
					if def.Name != "" {
						model["name"] = def.Name
					}
					if def.Type != "" {
						model["type"] = def.Type
					}
					if len(def.Input) > 0 || len(def.Output) > 0 {
						caps := map[string]any{}
						if len(def.Input) > 0 {
							caps["input"] = def.Input
						}
						if len(def.Output) > 0 {
							caps["output"] = def.Output
						}
						model["capabilities"] = caps
					}
					models[name] = model
				}
				entry["models"] = models
			}
			providers[id] = entry
		}
		cfg["providers"] = providers
	}

	exp := map[string]any{}
	if opts.ImageModel != "" {
		exp["image_generate"] = map[string]any{"model": opts.ImageModel}
	}
	switch opts.CodeMode {
	case "full":
		exp["full_codemode"] = true
	case "repl":
		exp["full_codemode"] = true
		exp["codemode_vm"] = true
		exp["codemode_agents"] = true
		exp["codemode_repl"] = true
	}
	if len(exp) > 0 {
		cfg["experimental"] = exp
	}

	if len(opts.MCP) > 0 {
		cfg["mcp"] = map[string]any{"servers": opts.MCP}
	}
	if len(opts.Skills) > 0 {
		cfg["skills"] = map[string]any{"paths": opts.Skills}
	}
	if len(opts.Permissions) > 0 {
		cfg["permission"] = opts.Permissions
	}

	useToolGuard := opts.ToolTimeout > 0 || opts.ToolRetries > 0
	if len(cfg) == 0 && !opts.Interactive && !useToolGuard {
		return nil, noop, nil
	}
	dir, err := os.MkdirTemp("", "warden-cfg-*")
	if err != nil {
		return nil, noop, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	var pluginDirs []string
	writePlugin := func(name, body string) (string, error) {
		pluginDir := filepath.Join(dir, "plugins", name)
		if err := os.MkdirAll(pluginDir, 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "index.js"), []byte(body), 0o600); err != nil {
			return "", err
		}
		return pluginDir, nil
	}
	if opts.Interactive {
		pluginDir, err := writePlugin("interactive", interactivePluginJS)
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		pluginDirs = append(pluginDirs, pluginDir)
		guardDir, err := writePlugin("workdirguard", workdirGuardPluginJS)
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		pluginDirs = append(pluginDirs, guardDir)
	}
	if useToolGuard {
		pluginDir, err := writePlugin("toolguard", toolGuardPluginJS)
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		pluginDirs = append(pluginDirs, pluginDir)
	}
	if len(pluginDirs) > 0 {
		cfg["plugins"] = pluginDirs
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		cleanup()
		return nil, noop, err
	}
	path := filepath.Join(dir, "engine.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		cleanup()
		return nil, noop, err
	}
	env := []string{"OPENCODE_CONFIG=" + path}
	if opts.ToolTimeout > 0 {
		env = append(env, fmt.Sprintf("WARDEN_TOOL_TIMEOUT_MS=%d", opts.ToolTimeout.Milliseconds()))
	}
	if opts.ToolRetries > 0 {
		env = append(env, fmt.Sprintf("WARDEN_TOOL_RETRIES=%d", opts.ToolRetries))
	}
	if opts.Interactive && opts.PermissionState != nil {
		statePath := filepath.Join(dir, "permission-state.json")
		raw, err := json.Marshal(opts.PermissionState)
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		if err := os.WriteFile(statePath, raw, 0o600); err != nil {
			cleanup()
			return nil, noop, err
		}
		env = append(env, "WARDEN_PERMISSION_STATE="+statePath)
	}
	return env, cleanup, nil
}

// PrepareSubagents is a compatibility wrapper around PrepareConfig.
func PrepareSubagents(pol SubagentPolicy) ([]string, func(), error) {
	return PrepareConfig(ConfigOptions{Subagents: pol})
}

// Run executes one run against the engine, streaming events to onEvent.
func Run(ctx context.Context, opts Options, onEvent func(Event)) (*Result, ErrClass) {
	args := buildArgs(opts)
	cmd := exec.CommandContext(ctx, opts.Binary, args...)
	cmd.Dir = opts.Workdir
	cmd.Env = envFor(opts)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var mu sync.Mutex
	var stderr strings.Builder
	var streamed strings.Builder
	var streamErr strings.Builder

	cmd.Stderr = &redirectWriter{mu: &mu, sink: &stderr}
	var sessionMu sync.Mutex
	sessionID := opts.SessionID

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrUnavailable
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return &Result{ExitCode: -1, Stderr: Sanitize(err.Error()), Duration: 0}, ErrUnavailable
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 256*1024), 8*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			mu.Lock()
			streamed.Write(line)
			streamed.WriteByte('\n')
			mu.Unlock()
			var ev Event
			if json.Unmarshal(line, &ev) != nil {
				continue
			}
			if ev.Error != nil && ev.Error.Message != "" {
				mu.Lock()
				streamErr.WriteString(ev.Error.Type + ": " + ev.Error.Message + "\n")
				mu.Unlock()
			}
			if ev.SessionID != "" {
				sessionMu.Lock()
				sessionID = ev.SessionID
				sessionMu.Unlock()
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}()

	timedOut := false
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	var exit int
	var werr error
	select {
	case werr = <-waitErr:
	case <-ctxDone(ctx):
		timedOut = true
		killGroup(cmd)
		werr = <-waitErr
	}
	<-done

	duration := time.Since(start)
	if werr != nil {
		if ee, ok := werr.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			exit = -1
		}
	}
	mu.Lock()
	stderrText := stderr.String()
	if stderrText == "" {
		stderrText = streamErr.String()
	}
	mu.Unlock()
	sessionMu.Lock()
	sid := sessionID
	sessionMu.Unlock()

	res := &Result{
		ExitCode:  exit,
		Stderr:    stderrText,
		Stdout:    streamed.String(),
		SessionID: sid,
		Duration:  duration,
	}
	cls := ErrNone
	if timedOut {
		cls = ErrTimeout
	} else if exit != 0 {
		cls = Classify(stderrText, exit, false)
	}
	return res, cls
}

func ctxDone(ctx context.Context) <-chan struct{} { return ctx.Done() }

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	time.Sleep(500 * time.Millisecond)
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func buildArgs(opts Options) []string {
	args := []string{"run", "--format", "json"}
	if opts.Standalone {
		args = append(args, "--standalone")
	}
	if opts.AutoApprove {
		args = append(args, "--auto")
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	args = append(args, "--title", "warden-run")
	args = append(args, opts.Workdir, opts.Prompt)
	return args
}

// EnvWith overrides keys from base with extra entries, removing duplicates so
// the child process sees exactly one value per key.
func EnvWith(base, extra []string) []string {
	keys := map[string]bool{}
	for _, e := range extra {
		if i := strings.IndexByte(e, '='); i > 0 {
			keys[e[:i]] = true
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, e := range base {
		i := strings.IndexByte(e, '=')
		if i > 0 && keys[e[:i]] {
			continue
		}
		out = append(out, e)
	}
	return append(out, extra...)
}

func envFor(opts Options) []string {
	extra := append([]string{}, opts.ExtraEnv...)
	// silence engine logs so stderr carries only actionable errors
	extra = append(extra, "OPENCODE_LOG_LEVEL=error")
	return EnvWith(os.Environ(), extra)
}

// The redirectWriter funnels stderr into a buffered sink.
type redirectWriter struct {
	mu   *sync.Mutex
	sink *strings.Builder
}

func (w *redirectWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sink.Write(p)
}
