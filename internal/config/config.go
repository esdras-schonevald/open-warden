// Package config loads and validates warden configuration.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Pricing expresses USD per 1M tokens; Image is USD per generated image.
type Pricing struct {
	Input      float64 `yaml:"input"`
	Output     float64 `yaml:"output"`
	Reasoning  float64 `yaml:"reasoning"`
	CacheRead  float64 `yaml:"cache_read"`
	CacheWrite float64 `yaml:"cache_write"`
	Image      float64 `yaml:"image"`
}

// Limits holds proactive rate limits applied per model.
type Limits struct {
	RPM    int                `yaml:"rpm"`
	TPM    int                `yaml:"tpm"`
	RPD    int                `yaml:"rpd"`
	TPD    int                `yaml:"tpd"`
	Models map[string]*Limits `yaml:"models"`
}

// For returns the effective limits for a model (model-specific overrides global).
func (l *Limits) For(model string) Limits {
	out := Limits{RPM: l.RPM, TPM: l.TPM, RPD: l.RPD, TPD: l.TPD}
	key := model
	if i := strings.Index(key, "#"); i >= 0 {
		key = key[:i]
	}
	m, ok := l.Models[key]
	if !ok {
		m, ok = l.Models[model]
	}
	if ok && m != nil {
		if m.RPM > 0 {
			out.RPM = m.RPM
		}
		if m.TPM > 0 {
			out.TPM = m.TPM
		}
		if m.RPD > 0 {
			out.RPD = m.RPD
		}
		if m.TPD > 0 {
			out.TPD = m.TPD
		}
	}
	return out
}

// AgentSpec describes one named agent.
type AgentSpec struct {
	Name       string `yaml:"name"`
	Workdir    string `yaml:"workdir"`
	Model      string `yaml:"model"`
	Fallback   string `yaml:"fallback"`
	PromptFile string `yaml:"prompt_file"`
	Prompt     string `yaml:"prompt"`
}

// FallbackTrigger names the failure classes that activate the fallback chain.
type FallbackTrigger string

const (
	TriggerRateLimit   FallbackTrigger = "rate_limit"
	TriggerQuota       FallbackTrigger = "quota"
	TriggerUnavailable FallbackTrigger = "unavailable"
)

// Subagents defines the subagent model policy. Prompts are fixed by the
// application and cannot be configured by users.
type Subagents struct {
	Model         string `yaml:"model"`
	FallbackModel string `yaml:"fallback_model"`
}

// ToolOutput caps tool output before it enters the context.
type ToolOutput struct {
	MaxLines int `yaml:"max_lines"`
	MaxBytes int `yaml:"max_bytes"`
}

// Compaction controls automatic context compaction.
type Compaction struct {
	Auto       bool `yaml:"auto"`
	KeepTokens int  `yaml:"keep_tokens"`
	Buffer     int  `yaml:"buffer"`
}

// Media controls attachment downscaling.
type Media struct {
	ImageResize bool `yaml:"image_resize"`
	MaxWidth    int  `yaml:"max_width"`
	MaxHeight   int  `yaml:"max_height"`
}

// Economy is the application-defined token economy policy.
type Economy struct {
	Mode            string      `yaml:"mode"` // off | balanced | aggressive | relaxed | generous
	ToolOutput      *ToolOutput `yaml:"tool_output"`
	Compaction      *Compaction `yaml:"compaction"`
	Media           *Media      `yaml:"media"`
	MaxOutputTokens *int        `yaml:"max_output_tokens"`
	MaxInputTokens  int         `yaml:"max_input_tokens"`
	// DisableTools removes tools from the agent. By default the economy modes
	// disable "question" (useless without an interactive user) and "execute"
	// (the engine's Code Mode catalog, which is verbose and, in the current
	// engine, only exposes management tools). Set an explicit empty list to
	// keep them.
	DisableTools []string `yaml:"disable_tools"`
	// InputCompaction controls proxy-side tool-output compaction:
	// off | lossless | balanced | aggressive. Empty means the economy default.
	InputCompaction string `yaml:"input_compaction"`
	// CodeMode enables the engine's Code Mode: off | full | repl. Empty leaves
	// the mode-dependent default (off for run, full for tui).
	CodeMode string `yaml:"codemode"`
}

// On reports whether the economy mode is active.
func (e *Economy) On() bool { return e.Mode != "" && e.Mode != "off" }

// DefaultMaxOutputTokens is the hard per-request output cap used when the
// configuration does not set one. A zero value disables the cap explicitly.
const DefaultMaxOutputTokens = 32768

// OutputCap returns the per-request output token cap (0 = none).
func (e *Economy) OutputCap() int {
	if e.MaxOutputTokens == nil {
		return DefaultMaxOutputTokens
	}
	return *e.MaxOutputTokens
}

// Prompt carries global and per-agent prompts.
type Prompt struct {
	Global     string               `yaml:"global"`
	GlobalFile string               `yaml:"global_file"`
	Agents     map[string]AgentSpec `yaml:"agents"`
}

// RunOptions tunes a single run.
type RunOptions struct {
	Timeout        time.Duration `yaml:"timeout"`
	ToolTimeout    time.Duration `yaml:"tool_timeout"`
	ToolRetries    int           `yaml:"tool_retries"`
	PollInterval   time.Duration `yaml:"poll_interval"`
	AutoApprove    *bool         `yaml:"auto_approve"`
	EstDivisor     float64       `yaml:"estimate_divisor"`
	OutputHeadroom int           `yaml:"output_headroom"`
}

// Auto reports whether tool permissions are auto-approved (default true).
func (r RunOptions) Auto() bool { return r.AutoApprove == nil || *r.AutoApprove }

// MCPServer describes one optional MCP server. The schema is warden-owned and
// translated to the engine's MCP configuration. Extra carries advanced fields
// that warden does not model; core fields win over Extra.
type MCPServer struct {
	Transport string            `yaml:"transport"` // local | remote (inferred when empty)
	URL       string            `yaml:"url"`
	Command   []string          `yaml:"command"`
	Headers   map[string]string `yaml:"headers"`
	Env       map[string]string `yaml:"env"`
	CWD       string            `yaml:"cwd"`
	Enabled   *bool             `yaml:"enabled"`
	CodeMode  *bool             `yaml:"code_mode"`
	Extra     map[string]any    `yaml:"extra"`
}

// MCP carries optional Model Context Protocol servers.
type MCP struct {
	Servers map[string]MCPServer `yaml:"servers"`
}

// Skills adds skill roots for the engine's native progressive-disclosure
// catalog. Warden also discovers <workdir>/.warden/skills and the user config
// directory without configuration.
type Skills struct {
	Paths []string `yaml:"paths"`
}

// Permissions carries explicit allowlist exceptions for the interactive
// session. Paths may be files or directories; relative entries resolve against
// the active workdir.
type Permissions struct {
	// Mode controls interactive approvals: "open" allows all tools without
	// confirmation; "guarded" asks for shell and non-allowlisted paths.
	Mode         string   `yaml:"mode"`
	AllowedPaths []string `yaml:"allowed_paths"`
}

// Config is the top-level warden configuration.
type Config struct {
	EngineBin     string         `yaml:"engine_bin"`
	Model         string         `yaml:"model"`
	Fallbacks     []string       `yaml:"fallbacks"`
	Budget        float64        `yaml:"budget"`
	MaxParallel   int            `yaml:"max_parallel"`
	Fallback      FallbackPolicy `yaml:"fallback"`
	Prompt        Prompt         `yaml:"prompt"`
	Subagents     Subagents      `yaml:"subagents"`
	Run           RunOptions     `yaml:"run"`
	Economy       Economy        `yaml:"economy"`
	ContextWindow Tokens         `yaml:"context_window"`
	StateFile     string         `yaml:"state_file"`
	// ImageModel enables the engine's native image-generation tool and selects
	// the public image-model alias (default: z-image-turbo).
	ImageModel  string      `yaml:"image_model"`
	MCP         *MCP        `yaml:"mcp"`
	Skills      Skills      `yaml:"skills"`
	Permissions Permissions `yaml:"permissions"`
	Instruction string      `yaml:"-"`
}

// FallbackPolicy lists triggers handled by the fallback chain.
type FallbackPolicy struct {
	On          []FallbackTrigger `yaml:"on"`
	Subagents   bool              `yaml:"subagents"`
	WaitBlocked bool              `yaml:"wait_when_all_blocked"`
	MaxRetries  int               `yaml:"max_retries"`
}

// Defaults fills unset fields with sane values.
func (c *Config) Defaults() {
	if c.EngineBin == "" {
		c.EngineBin = "opencode"
	}
	if c.Model == "" && len(c.Fallbacks) > 0 {
		c.Model = c.Fallbacks[0]
	}
	if c.Permissions.Mode == "" {
		c.Permissions.Mode = "open"
	}
	if len(c.Fallback.On) == 0 {
		c.Fallback.On = []FallbackTrigger{
			TriggerRateLimit, TriggerQuota, TriggerUnavailable,
		}
	}
	if c.Fallback.MaxRetries == 0 {
		c.Fallback.MaxRetries = len(c.Fallbacks) + 1
		c.Fallback.MaxRetries *= 2
	}
	if c.Run.Timeout == 0 {
		c.Run.Timeout = 30 * time.Minute
	}
	if c.Run.ToolTimeout == 0 {
		c.Run.ToolTimeout = 5 * time.Minute
	}
	if c.Run.ToolRetries == 0 {
		c.Run.ToolRetries = 1
	}
	if c.Run.PollInterval == 0 {
		c.Run.PollInterval = 2 * time.Second
	}
	if c.Run.EstDivisor == 0 {
		c.Run.EstDivisor = 4
	}
	if c.Run.OutputHeadroom == 0 {
		c.Run.OutputHeadroom = 4096
	}
	c.Economy.Defaults()
	if c.StateFile == "" {
		c.StateFile = defaultStatePath()
	}
}

func defaultStatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = home + "/.local/state"
	}
	return base + "/open-warden/state.json"
}

// Load reads a YAML config file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	c := &Config{}
	if err := yaml.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.Defaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Validate checks mandatory fields.
func (c *Config) Validate() error {
	if c.Model == "" {
		return fmt.Errorf("config: model is required")
	}
	switch c.Economy.Mode {
	case "off", "balanced", "aggressive", "relaxed", "generous":
	default:
		return fmt.Errorf("config: economy.mode must be off, balanced, aggressive, relaxed or generous")
	}
	switch c.Economy.InputCompaction {
	case "", "off", "lossless", "balanced", "aggressive":
	default:
		return fmt.Errorf("config: economy.input_compaction must be off, lossless, balanced or aggressive")
	}
	switch c.Economy.CodeMode {
	case "", "off", "full", "repl":
	default:
		return fmt.Errorf("config: economy.codemode must be off, full or repl")
	}
	if c.ContextWindow < 0 {
		return fmt.Errorf("config: context_window must not be negative")
	}
	if c.Run.ToolTimeout < 0 {
		return fmt.Errorf("config: run.tool_timeout must not be negative")
	}
	if c.Run.ToolRetries < 0 {
		return fmt.Errorf("config: run.tool_retries must not be negative")
	}
	for i, path := range c.Skills.Paths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("config: skills.paths[%d] is empty", i)
		}
	}
	if c.Economy.MaxOutputTokens != nil && *c.Economy.MaxOutputTokens < 0 {
		return fmt.Errorf("config: economy.max_output_tokens must not be negative")
	}
	switch strings.ToLower(strings.TrimSpace(c.Permissions.Mode)) {
	case "", "open", "guarded":
	default:
		return fmt.Errorf("config: permissions.mode must be open or guarded")
	}
	if c.MCP != nil {
		for name, server := range c.MCP.Servers {
			transport := strings.ToLower(strings.TrimSpace(server.Transport))
			if transport == "" {
				switch {
				case server.URL != "" && len(server.Command) > 0:
					return fmt.Errorf("config: mcp server %q has both url and command; set transport explicitly", name)
				case server.URL != "":
					transport = "remote"
				case len(server.Command) > 0:
					transport = "local"
				}
			}
			switch transport {
			case "local":
				if len(server.Command) == 0 {
					return fmt.Errorf("config: mcp server %q is local but has no command", name)
				}
			case "remote":
				if server.URL == "" {
					return fmt.Errorf("config: mcp server %q is remote but has no url", name)
				}
			default:
				return fmt.Errorf("config: mcp server %q transport must be local or remote", name)
			}
		}
	}
	return nil
}

// Defaults applies the economy profile defaults only where the user did not
// provide an explicit override.
func (e *Economy) Defaults() {
	if e.Mode == "" {
		e.Mode = "balanced"
	}
	if e.MaxOutputTokens == nil {
		v := DefaultMaxOutputTokens
		e.MaxOutputTokens = &v
	}
	if e.InputCompaction == "" {
		if e.Mode == "off" {
			e.InputCompaction = "off"
		} else {
			e.InputCompaction = "balanced"
		}
	}
	if e.Mode == "off" {
		return
	}
	if e.DisableTools == nil {
		e.DisableTools = []string{
			"question", "execute",
			"experimental_image_generate", "generate_image", "generate_video",
			"automation_create", "automation_delete", "automation_list",
			"automation_pause", "automation_resume", "classify",
			"opencode_list_mcp_events", "opencode_list_mcp_resources", "opencode_models",
			"opencode_read_mcp_resource", "opencode_session_interrupt",
			"opencode_session_move", "opencode_session_rename",
			"opencode_worktree_create", "opencode_worktree_list", "opencode_worktree_remove",
		}
	}
	if e.ToolOutput == nil {
		if e.Mode == "aggressive" {
			e.ToolOutput = &ToolOutput{MaxLines: 100, MaxBytes: 10240}
		} else {
			e.ToolOutput = &ToolOutput{MaxLines: 200, MaxBytes: 20480}
		}
	}
	if e.Compaction == nil {
		switch e.Mode {
		case "aggressive":
			e.Compaction = &Compaction{Auto: true, KeepTokens: 4000, Buffer: 8000}
		case "relaxed":
			e.Compaction = &Compaction{Auto: true, KeepTokens: 16000, Buffer: 32000}
		case "generous":
			e.Compaction = &Compaction{Auto: true, KeepTokens: 32000, Buffer: 64000}
		default:
			e.Compaction = &Compaction{Auto: true, KeepTokens: 8000, Buffer: 16000}
		}
	}
	if e.Media == nil {
		e.Media = &Media{ImageResize: true, MaxWidth: 1000, MaxHeight: 1000}
	}
}

// GlobalPrompt returns the global prompt text, loading from file when needed.
func (c *Config) GlobalPrompt() (string, error) {
	if c.Prompt.GlobalFile != "" {
		raw, err := os.ReadFile(c.Prompt.GlobalFile)
		if err != nil {
			return "", fmt.Errorf("read global prompt: %w", err)
		}
		return strings.TrimRight(string(raw), "\n"), nil
	}
	return c.Prompt.Global, nil
}

// Agent returns the agent spec by name.
func (c *Config) Agent(name string) (AgentSpec, bool) {
	a, ok := c.Prompt.Agents[name]
	return a, ok
}

// HasModel reports whether a model selection is configured.
func (c *Config) HasModel() bool { return strings.TrimSpace(c.Model) != "" }
