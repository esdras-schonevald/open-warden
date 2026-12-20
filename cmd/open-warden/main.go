// Command warden is a CLI that runs guarded, budgeted agents on top of an
// embedded inference engine, with proactive rate limiting and fallback routing.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/engine"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/registry"
	"github.com/esdras-schonevald/open-warden/internal/report"
	"github.com/esdras-schonevald/open-warden/internal/skills"
	"github.com/esdras-schonevald/open-warden/internal/state"
	"github.com/esdras-schonevald/open-warden/internal/ui"
	"github.com/esdras-schonevald/open-warden/internal/update"
	"github.com/esdras-schonevald/open-warden/internal/usage"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

var version = "0.23.0"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		if isInteractive() {
			return cmdTUI(nil)
		}
		usageText()
		return 2
	}
	cmd, rest := args[0], args[1:]
	var code int
	switch cmd {
	case "run":
		code = cmdRun(rest, false)
	case "agents":
		code = cmdRun(rest, true)
	case "tui", "interactive":
		code = cmdTUI(rest)
	case "report":
		code = cmdReport(rest)
	case "context":
		code = cmdContext(rest)
	case "skills":
		code = cmdSkills(rest)
	case "gc":
		code = cmdGC(rest)
	case "validate":
		code = cmdValidate(rest)
	case "models":
		code = cmdModels(rest)
	case "providers":
		code = cmdProviders(rest)
	case "doctor":
		code = cmdDoctor(rest)
	case "update":
		code = cmdUpdate(rest)
	case "version", "--version", "-v":
		fmt.Printf("warden %s\n", version)
	case "help", "--help", "-h":
		usageText()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usageText()
		code = 2
	}
	return code
}

func usageText() {
	fmt.Print(`warden — guarded agent execution

Usage:
  warden                       Open the interactive interface (TTY)
  warden tui                   Open the interactive interface
  warden run [prompt...]       Run one agent (proactive limits + fallback)
  warden agents [task...]      Run every configured agent in parallel
  warden models [--all]        List available models (alias, context, price)
  warden providers             Show provider credentials status
  warden doctor                Check engine, credentials and state
  warden update [--check]      Check for and install the latest release
  warden report                Show token/cost report from run history
  warden context               List compacted tool outputs (side files)
  warden skills [list|validate] List or validate SKILL.md files
  warden gc                    Prune old side files and engine sessions
  warden validate              Validate configuration and show effective policy
  warden help [command]        Show help
  warden version

Interactive flags:
  --ephemeral                do not persist or resume the directory session
  --permissions <mode>       override session permissions: open|guarded
  --keep-session             deprecated; interactive sessions persist by default
  --no-logo                  hide the ASCII logo

Common flags for run/agents/tui:
  -c, --config <file>        configuration file (default: ./warden.yaml)
      --agent <name>         agent profile to use
  -m, --model <model>        override primary model
      --fallback <model>     override first fallback model
  -b, --budget <usd>         per-run cost limit (e.g. 2.00)
  -w, --workdir <dir>        working directory for the agent
      --prompt-file <file>   read the task prompt from a file
      --timeout <duration>   run timeout (e.g. 20m)
      --base-url <url>       one-off OpenAI-compatible endpoint (requires -m)
      --api-key <key>        override the provider credential
      --api-key-file <file>  read the credential from a file
      --economy <mode>       token economy: off|balanced|aggressive|relaxed|generous
      --context-window <n>   hard context window in tokens (e.g. 64K, 2M)
      --max-output <n>       hard per-request output cap in tokens (e.g. 32K)
      --image-model <alias>  image generation model (e.g. z-image-turbo)
      --codemode <mode>      Code Mode: off|full|repl (tui defaults to full)
      --no-codemode          disable Code Mode in the interactive interface
      --no-economy           disable the economy mode
      --subagents-model <m>  model alias used by subagents
      --subagents-fallback <m>  subagent fallback model alias
      --report-file <file>   write the run report as JSON to a file
      --skills <dir>         extra skill root directory (repeatable)
      --allow-dir <path>     auto-allowed file or directory for the TUI (repeatable)
      --allow-path <path>    alias for --allow-dir (repeatable)
      --json                 machine-readable output (includes full report)
  -q, --quiet                do not stream assistant text

Prompt is taken from arguments, --prompt-file, or stdin (when piped).

Exit codes: 0 ok, 1 failure, 2 usage, 3 budget reached.

Examples:
  warden models
  warden models --all --json
  warden providers
  warden update --check
  warden run -m qwen-coder-30b "Fix the failing tests"
  warden run --base-url https://api.deepseek.com --api-key "$KEY" \
    -m deepseek-flash "Fix the failing tests"
  warden agents -c warden.yaml --budget 2.00 "Implement TASK.md"
  warden report -c warden.yaml --last 20
`)
}

type runFlags struct {
	config        string
	agent         string
	model         string
	fallback      string
	budget        float64
	workdir       string
	promptFile    string
	jsonOut       bool
	quiet         bool
	timeout       time.Duration
	baseURL       string
	apiKey        string
	apiKeyFile    string
	economy       string
	noEconomy     bool
	subModel      string
	subFallback   string
	reportFile    string
	contextWindow config.Tokens
	maxOutput     config.Tokens
	imageModel    string
	codeMode      string
	noCodeMode    bool
	permissions   string
	skills        stringList
	allowPaths    stringList
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func parseRunFlags(fs *flag.FlagSet) *runFlags {
	rf := &runFlags{}
	fs.StringVar(&rf.config, "config", "", "configuration file")
	fs.StringVar(&rf.config, "c", "", "configuration file")
	fs.StringVar(&rf.agent, "agent", "", "agent profile")
	fs.StringVar(&rf.model, "model", "", "primary model override")
	fs.StringVar(&rf.model, "m", "", "primary model override")
	fs.StringVar(&rf.fallback, "fallback", "", "first fallback override")
	fs.Float64Var(&rf.budget, "budget", 0, "per-run budget in USD")
	fs.Float64Var(&rf.budget, "b", 0, "per-run budget in USD")
	fs.StringVar(&rf.workdir, "workdir", "", "agent working directory")
	fs.StringVar(&rf.workdir, "w", "", "agent working directory")
	fs.StringVar(&rf.promptFile, "prompt-file", "", "prompt file")
	fs.BoolVar(&rf.jsonOut, "json", false, "JSON output")
	fs.BoolVar(&rf.quiet, "quiet", false, "do not stream text")
	fs.BoolVar(&rf.quiet, "q", false, "do not stream text")
	fs.DurationVar(&rf.timeout, "timeout", 0, "run timeout")
	fs.StringVar(&rf.baseURL, "base-url", "", "one-off OpenAI-compatible endpoint")
	fs.StringVar(&rf.apiKey, "api-key", "", "API key override (or WARDEN_API_KEY)")
	fs.StringVar(&rf.apiKeyFile, "api-key-file", "", "read API key from file")
	fs.StringVar(&rf.economy, "economy", "", "economy mode: off|balanced|aggressive|relaxed|generous")
	fs.BoolVar(&rf.noEconomy, "no-economy", false, "disable economy mode")
	fs.StringVar(&rf.subModel, "subagents-model", "", "model alias used by subagents")
	fs.StringVar(&rf.subFallback, "subagents-fallback", "", "subagent fallback model alias")
	fs.StringVar(&rf.reportFile, "report-file", "", "write the run report as JSON to this file")
	fs.Var(&rf.contextWindow, "context-window", "hard context window in tokens (e.g. 64K, 2M)")
	fs.Var(&rf.maxOutput, "max-output", "hard per-request output cap in tokens (e.g. 32K)")
	fs.StringVar(&rf.imageModel, "image-model", "", "image generation model alias (e.g. z-image-turbo)")
	fs.StringVar(&rf.codeMode, "codemode", "", "Code Mode: off|full|repl")
	fs.BoolVar(&rf.noCodeMode, "no-codemode", false, "disable Code Mode (tui default is full)")
	fs.Var(&rf.skills, "skills", "extra skill root directory (repeatable)")
	fs.Var(&rf.allowPaths, "allow-dir", "auto-allowed file or directory (repeatable)")
	fs.Var(&rf.allowPaths, "allow-path", "auto-allowed file or directory (repeatable)")
	fs.StringVar(&rf.permissions, "permissions", "", "interactive permissions: open|guarded")
	return rf
}

func cmdRun(args []string, multi bool) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	rf := parseRunFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cfg, err := loadConfig(rf.config, rf.model, rf.budget)
	if err != nil {
		return fail(err)
	}
	applySecretFiles()
	if rf.baseURL != "" {
		if rf.model == "" && cfg.Model == "" {
			return fail(fmt.Errorf("--base-url requires -m <model>"))
		}
		if u, err := url.Parse(rf.baseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fail(fmt.Errorf("invalid --base-url: %s", rf.baseURL))
		}
	}
	if rf.model == "" && cfg.Model == "" {
		return fail(fmt.Errorf("no model selected: pass -m <alias> or configure model"))
	}
	apiKey, err := resolveAPIKey(rf)
	if err != nil {
		return fail(err)
	}
	if rf.fallback != "" {
		cfg.Fallbacks = append([]string{rf.fallback}, cfg.Fallbacks...)
	}
	if rf.timeout > 0 {
		cfg.Run.Timeout = rf.timeout
	}
	if rf.subModel != "" {
		cfg.Subagents.Model = rf.subModel
	}
	if rf.subFallback != "" {
		cfg.Subagents.FallbackModel = rf.subFallback
	}
	if rf.noEconomy && rf.economy != "" {
		return fail(fmt.Errorf("use either --economy or --no-economy"))
	}
	if rf.noEconomy {
		cfg.Economy.Mode = "off"
		cfg.Economy.DisableTools = nil
		cfg.Economy.InputCompaction = "off"
	} else if rf.economy != "" {
		switch rf.economy {
		case "off", "balanced", "aggressive", "relaxed", "generous":
		default:
			return fail(fmt.Errorf("invalid --economy mode %q (use off, balanced, aggressive, relaxed or generous)", rf.economy))
		}
		cfg.Economy = config.Economy{Mode: rf.economy}
		cfg.Economy.Defaults()
	}
	if rf.contextWindow > 0 {
		cfg.ContextWindow = rf.contextWindow
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "max-output" {
			return
		}
		value := int(rf.maxOutput)
		cfg.Economy.MaxOutputTokens = &value
	})
	if err := applyImageModel(cfg, rf.imageModel); err != nil {
		return fail(err)
	}
	if err := applyCodeMode(cfg, rf, false); err != nil {
		return fail(err)
	}
	if cfg.Economy.CodeMode != "off" {
		if err := ensureEngineMin(cfg.EngineBin, engine.MinCodeMode, "Code Mode"); err != nil {
			return fail(err)
		}
	}
	if cfg.ImageModel != "" {
		if err := ensureEngineMin(cfg.EngineBin, engine.MinImage, "image generation"); err != nil {
			return fail(err)
		}
	}
	if err := validateContextWindow(cfg); err != nil {
		return fail(err)
	}
	prompt, err := readPrompt(fs.Args(), rf.promptFile)
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(prompt) == "" && !multi {
		return fail(fmt.Errorf("no prompt provided"))
	}

	runner, err := warden.New(cfg)
	if err != nil {
		return fail(err)
	}
	if rf.baseURL != "" {
		model := rf.model
		if model == "" {
			model = cfg.Model
		}
		if m, ok := registry.Resolve(model); ok {
			model = m.EngineModel
		} else if i := strings.Index(model, "/"); i > 0 {
			if _, known := registry.GetProvider(model[:i]); known {
				model = model[i+1:]
			}
		}
		runner.Custom = &warden.CustomRun{BaseURL: rf.baseURL, Model: model, APIKey: apiKey}
	} else if apiKey != "" {
		runner.APIKey = apiKey
		selected := rf.model
		if selected == "" {
			selected = cfg.Model
		}
		if m, ok := registry.Resolve(selected); ok {
			runner.APIKeyProvider = m.Provider
		} else if i := strings.Index(selected, "/"); i > 0 {
			runner.APIKeyProvider = selected[:i]
		}
	}

	gw, err := setupGateway(cfg, runner)
	if err != nil {
		return fail(err)
	}
	defer gw.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := warden.Options{
		Agent:   rf.agent,
		Prompt:  prompt,
		Model:   rf.model,
		Budget:  rf.budget,
		Workdir: rf.workdir,
		JSON:    rf.jsonOut,
		Quiet:   rf.quiet,
	}

	if !multi {
		before := gw.Stats()
		rep, err := runner.Run(ctx, opts)
		if rep != nil {
			after := gw.Stats()
			rep.OutputCapApplied = after.Capped - before.Capped
			rep.OutputCapTokens = cfg.Economy.OutputCap()
			rep.OutputTruncated = after.Truncated - before.Truncated
			rep.ContextWindow = int(cfg.ContextWindow)
			rep.ContextTrimmed = after.Trimmed - before.Trimmed
			rep.ContextTrimmedTok = after.TrimmedTokens - before.TrimmedTokens
			rep.ContextOutputCap = after.EffectiveOutput
			rep.InputCompacted = after.CompactedResults - before.CompactedResults
			rep.InputBytesBefore = after.InputBytesBefore - before.InputBytesBefore
			rep.InputBytesAfter = after.InputBytesAfter - before.InputBytesAfter
			rep.InputTokensSaved = after.InputTokensSaved - before.InputTokensSaved
			rep.InputByTool = diffToolStats(before.ByTool, after.ByTool)
		}
		if rf.reportFile != "" && rep != nil {
			if werr := writeReport(rf.reportFile, rep); werr != nil {
				fmt.Fprintln(os.Stderr, "error: write report:", werr)
			}
		}
		printRun(rep, rf.jsonOut, rf.quiet)
		return exitFor(rep, err)
	}

	runs, err := runner.RunAgents(ctx, prompt, opts)
	printAgents(runs, rf.jsonOut)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	for _, rep := range runs {
		if rep != nil && rep.BudgetExceeded {
			return 3
		}
	}
	if err != nil {
		return 1
	}
	return 0
}

func setupGateway(cfg *config.Config, runner *warden.Runner) (*gateway.Server, error) {
	providers := map[string]registry.Provider{}
	for _, p := range registry.Providers() {
		if p.Protocol == registry.Free || p.Upstream == "" {
			continue
		}
		providers[p.ID] = p
	}
	if runner.Custom != nil {
		providers["custom"] = registry.Provider{
			ID: "custom", Name: "Custom", Upstream: runner.Custom.BaseURL,
			Env: []string{"WARDEN_CUSTOM_API_KEY"}, Protocol: registry.OpenAI,
		}
	}
	if m, ok := registry.Resolve(cfg.ImageModel); ok && m.Type == "image" {
		if p, ok := registry.ImageProvider(m); ok {
			providers[p.ID] = p
		}
	}
	gw, err := gateway.New(providers, runner.Lim, gateway.Options{
		MaxWait:       20 * time.Second,
		Headroom:      cfg.Run.OutputHeadroom,
		MaxOutput:     cfg.Economy.OutputCap(),
		MaxInput:      cfg.Economy.MaxInputTokens,
		ContextWindow: int(cfg.ContextWindow),
		Compaction:    cfg.Economy.InputCompaction,
		StoreDir:      economy.ContextDir(cfg.StateFile),
	})
	if err != nil {
		return nil, err
	}
	runner.GatewayURL = gw.URL
	runner.GatewayToken = gw.Token
	runner.Gateway = gw
	return gw, nil
}

// applyOverrides applies the shared run/tui flags to a loaded config.
func applyOverrides(cfg *config.Config, rf *runFlags) error {
	if rf.fallback != "" {
		cfg.Fallbacks = append([]string{rf.fallback}, cfg.Fallbacks...)
	}
	if rf.timeout > 0 {
		cfg.Run.Timeout = rf.timeout
	}
	if rf.subModel != "" {
		cfg.Subagents.Model = rf.subModel
	}
	if rf.subFallback != "" {
		cfg.Subagents.FallbackModel = rf.subFallback
	}
	if rf.noEconomy && rf.economy != "" {
		return fmt.Errorf("use either --economy or --no-economy")
	}
	if rf.noEconomy {
		cfg.Economy.Mode = "off"
		cfg.Economy.DisableTools = nil
		cfg.Economy.InputCompaction = "off"
	} else if rf.economy != "" {
		switch rf.economy {
		case "off", "balanced", "aggressive", "relaxed", "generous":
		default:
			return fmt.Errorf("invalid --economy mode %q (use off, balanced, aggressive, relaxed or generous)", rf.economy)
		}
		cfg.Economy = config.Economy{Mode: rf.economy}
		cfg.Economy.Defaults()
	}
	if rf.contextWindow > 0 {
		cfg.ContextWindow = rf.contextWindow
	}
	for _, raw := range rf.skills {
		if path := absFlagPath(raw); path != "" {
			cfg.Skills.Paths = append(cfg.Skills.Paths, path)
		}
	}
	for _, raw := range rf.allowPaths {
		if path := absFlagPath(raw); path != "" {
			cfg.Permissions.AllowedPaths = append(cfg.Permissions.AllowedPaths, path)
		}
	}
	if rf.permissions != "" {
		mode := strings.ToLower(strings.TrimSpace(rf.permissions))
		if mode != "open" && mode != "guarded" {
			return fmt.Errorf("invalid --permissions mode %q (use open or guarded)", rf.permissions)
		}
		cfg.Permissions.Mode = mode
	}
	return nil
}

// absFlagPath expands ~ and environment variables and makes a CLI path
// absolute relative to the process cwd.
func absFlagPath(raw string) string {
	raw = warden.ExpandPath(raw)
	if raw == "" {
		return ""
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(raw)
}

func isInteractive() bool {
	return isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
}

func applyImageModel(cfg *config.Config, name string) error {
	if strings.TrimSpace(name) == "" {
		name = cfg.ImageModel
	}
	if strings.TrimSpace(name) == "" {
		return nil
	}
	m, ok := registry.Resolve(name)
	if !ok || m.Type != "image" {
		return fmt.Errorf("image model %q is not an image model (try z-image-turbo)", name)
	}
	cfg.ImageModel = m.Alias
	return nil
}

func applyCodeMode(cfg *config.Config, rf *runFlags, tui bool) error {
	if rf.noCodeMode && rf.codeMode != "" {
		return fmt.Errorf("use either --codemode or --no-codemode")
	}
	mode := cfg.Economy.CodeMode
	if rf.noCodeMode {
		mode = "off"
	} else if rf.codeMode != "" {
		mode = rf.codeMode
	}
	if mode == "" {
		if tui {
			mode = "full"
		} else {
			mode = "off"
		}
	}
	switch mode {
	case "off", "full", "repl":
	default:
		return fmt.Errorf("invalid --codemode %q (use off, full or repl)", mode)
	}
	cfg.Economy.CodeMode = mode
	return nil
}

func ensureEngineMin(bin, min, feature string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := engine.Version(ctx, bin)
	if err != nil {
		return fmt.Errorf("check engine version for %s: %w\nhint: if this is a Docker run with --user, the /data volume must be writable by that UID (run as root or chown the volume)", feature, err)
	}
	if engine.CompareVersions(v, min) < 0 {
		return fmt.Errorf("%s requires engine >= %s (found %s)", feature, min, v)
	}
	return nil
}

func cmdTUI(args []string) int {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	rf := parseRunFlags(fs)
	var keepSession, noLogo, ephemeral bool
	fs.BoolVar(&keepSession, "keep-session", false, "deprecated: sessions persist by default")
	fs.BoolVar(&ephemeral, "ephemeral", false, "do not persist or resume the project session")
	fs.BoolVar(&noLogo, "no-logo", false, "hide the ASCII logo")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	explicitModel := visited["model"] || visited["m"]
	explicitBudget := visited["budget"] || visited["b"]
	explicitPermissions := visited["permissions"]
	if len(fs.Args()) > 0 {
		return fail(fmt.Errorf("interactive mode takes no prompt argument; type it in the interface"))
	}
	if rf.jsonOut || rf.quiet || rf.promptFile != "" || rf.reportFile != "" {
		return fail(fmt.Errorf("--json, --quiet, --prompt-file and --report-file are not available in interactive mode"))
	}
	if rf.timeout > 0 {
		return fail(fmt.Errorf("--timeout is not available in interactive mode yet"))
	}
	if !isInteractive() {
		return fail(fmt.Errorf("interactive mode requires a terminal (stdin and stdout must be a TTY)"))
	}
	if rf.baseURL != "" {
		if u, err := url.Parse(rf.baseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fail(fmt.Errorf("invalid --base-url: %s", rf.baseURL))
		}
	}
	cfg, err := loadConfig(rf.config, rf.model, rf.budget)
	if err != nil {
		return fail(err)
	}
	if rf.baseURL != "" && !cfg.HasModel() {
		return fail(fmt.Errorf("--base-url requires -m <model> or a configured model"))
	}
	if err := applyOverrides(cfg, rf); err != nil {
		return fail(err)
	}
	addAllowed := func(raw string) {
		if path := absFlagPath(raw); path != "" {
			cfg.Permissions.AllowedPaths = append(cfg.Permissions.AllowedPaths, path)
		}
	}
	addAllowed(resolveConfigPath(rf.config))
	addAllowed(rf.workdir)
	addAllowed(rf.apiKeyFile)
	if explicitBudget {
		cfg.Budget = rf.budget
	}
	if err := applyImageModel(cfg, rf.imageModel); err != nil {
		return fail(err)
	}
	if err := applyCodeMode(cfg, rf, true); err != nil {
		return fail(err)
	}
	if cfg.Economy.CodeMode != "off" {
		if err := ensureEngineMin(cfg.EngineBin, engine.MinCodeMode, "Code Mode"); err != nil {
			return fail(err)
		}
	}
	if cfg.ImageModel != "" {
		if err := ensureEngineMin(cfg.EngineBin, engine.MinImage, "image generation"); err != nil {
			return fail(err)
		}
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "max-output" {
			return
		}
		value := int(rf.maxOutput)
		cfg.Economy.MaxOutputTokens = &value
	})
	if !cfg.HasModel() {
		return fail(fmt.Errorf("no model selected: pass -m <alias> or configure model"))
	}
	if err := validateContextWindow(cfg); err != nil {
		return fail(err)
	}
	applySecretFiles()
	apiKey, err := resolveAPIKey(rf)
	if err != nil {
		return fail(err)
	}
	runner, err := warden.New(cfg)
	if err != nil {
		return fail(err)
	}
	if rf.baseURL != "" {
		model := rf.model
		if model == "" {
			model = cfg.Model
		}
		if m, ok := registry.Resolve(model); ok {
			model = m.EngineModel
		} else if i := strings.Index(model, "/"); i > 0 {
			if _, known := registry.GetProvider(model[:i]); known {
				model = model[i+1:]
			}
		}
		runner.Custom = &warden.CustomRun{BaseURL: rf.baseURL, Model: model, APIKey: apiKey}
	} else if apiKey != "" {
		runner.APIKey = apiKey
		selected := rf.model
		if selected == "" {
			selected = cfg.Model
		}
		if m, ok := registry.Resolve(selected); ok {
			runner.APIKeyProvider = m.Provider
		} else if i := strings.Index(selected, "/"); i > 0 {
			runner.APIKeyProvider = selected[:i]
		}
	}
	gw, err := setupGateway(cfg, runner)
	if err != nil {
		return fail(err)
	}
	defer gw.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := ui.Options{
		Runner:              runner,
		Cfg:                 cfg,
		Gateway:             gw,
		Version:             version,
		Logo:                !noLogo,
		Context:             ctx,
		Ephemeral:           ephemeral,
		ExplicitModel:       explicitModel,
		ExplicitBudget:      explicitBudget,
		ExplicitPermissions: explicitPermissions,
		Warden: warden.Options{
			Agent:       rf.agent,
			Model:       rf.model,
			Fallback:    rf.fallback,
			Budget:      rf.budget,
			Workdir:     rf.workdir,
			KeepSession: keepSession,
			Ephemeral:   ephemeral,
		},
	}
	if err := ui.Run(ctx, opts); err != nil {
		return fail(err)
	}
	return 0
}

func writeReport(path string, rep *report.Run) error {
	raw, err := rep.JSON()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(raw+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func printRun(rep *report.Run, jsonOut, quiet bool) {
	if rep == nil {
		return
	}
	if jsonOut {
		out, _ := rep.JSON()
		fmt.Println(out)
		return
	}
	if quiet {
		fmt.Println(rep.Output)
	}
	fmt.Print(rep.Text())
}

func printAgents(runs []*report.Run, jsonOut bool) {
	if jsonOut {
		type agg struct {
			Runs  []*report.Run `json:"runs"`
			Total usage.Totals  `json:"total"`
		}
		a := agg{Runs: runs}
		for _, r := range runs {
			if r != nil && r.Usage != nil {
				a.Total.Add(r.Usage.Total)
			}
		}
		raw, _ := json.MarshalIndent(a, "", "  ")
		fmt.Println(string(raw))
		return
	}
	for _, r := range runs {
		if r == nil {
			continue
		}
		fmt.Printf("\n===== agent: %s =====\n%s", r.Agent, r.Output)
		fmt.Print(r.Text())
	}
	fmt.Printf("\n===== consolidated =====\n")
	printTotals(runs)
}

func printTotals(runs []*report.Run) {
	var total usage.Totals
	for _, r := range runs {
		if r != nil && r.Usage != nil {
			total.Add(r.Usage.Total)
		}
	}
	fmt.Printf("agents=%d requests=%d in=%d out=%d reasoning=%d cache_read=%d cache_write=%d cost=$%.6f\n",
		len(runs), total.Requests, total.Input, total.Output, total.Reasoning,
		total.CacheRead, total.CacheWrite, total.Cost)
}

func exitFor(rep *report.Run, err error) int {
	if rep != nil && rep.BudgetExceeded {
		return 3
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if rep != nil && rep.Status != "ok" && rep.Status != "ok_with_fallback" {
		return 1
	}
	return 0
}

func readPrompt(args []string, file string) (string, error) {
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read prompt file: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	if len(args) > 0 {
		return strings.Join(args, " "), nil
	}
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(raw)), nil
	}
	return "", nil
}

// resolveConfigPath finds the configuration file used by loadConfig.
func resolveConfigPath(path string) string {
	if path == "" {
		path = os.Getenv("WARDEN_CONFIG")
	}
	if path == "" {
		for _, c := range []string{"warden.yaml", "warden.yml", "open-warden.yaml"} {
			if _, err := os.Stat(c); err == nil {
				path = c
				break
			}
		}
	}
	if path != "" {
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) && path == os.Getenv("WARDEN_CONFIG") {
			// The image sets WARDEN_CONFIG by default; a missing mount should
			// fall back to defaults instead of blocking ad-hoc runs.
			return ""
		}
	}
	return path
}

// loadConfig finds and loads configuration; CLI overrides win.
func loadConfig(path, model string, budget float64) (*config.Config, error) {
	path = resolveConfigPath(path)
	var cfg *config.Config
	if path != "" {
		var err error
		cfg, err = config.Load(path)
		if err != nil {
			return nil, err
		}
	} else {
		cfg = &config.Config{}
		cfg.Defaults()
	}
	if model != "" {
		cfg.Model = model
	}
	if budget > 0 {
		cfg.Budget = budget
	}
	return cfg, nil
}

func cmdUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var cfgPath string
	var checkOnly, assumeYes, asJSON bool
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.BoolVar(&checkOnly, "check", false, "only check; do not install")
	fs.BoolVar(&assumeYes, "yes", false, "do not ask for confirmation")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(fs.Args()) > 0 {
		return fail(fmt.Errorf("unexpected argument %q", fs.Args()[0]))
	}

	cfg, err := loadConfig(cfgPath, "", 0)
	if err != nil {
		return fail(err)
	}
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 20*time.Second)
	exe, _ := os.Executable()
	install := update.Detect(checkCtx, exe)
	if warning := update.ShadowWarning(); warning != "" {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	info, err := update.Check(checkCtx, version, cfg.StateFile, update.DefaultTTL, true)
	checkCancel()
	if err != nil {
		if info.Latest == "" {
			return fail(err)
		}
		fmt.Fprintf(os.Stderr, "warning: %v (using cached result)\n", err)
	}

	if asJSON {
		payload := struct {
			Current string         `json:"current"`
			Install update.Install `json:"install"`
			Info    update.Info    `json:"info"`
		}{Current: version, Install: install, Info: info}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(raw))
		return 0
	}

	fmt.Printf("warden %s\n", strings.TrimPrefix(version, "v"))
	fmt.Printf("install: %s", install.Kind)
	if install.Path != "" {
		fmt.Printf(" (%s)", install.Path)
	}
	fmt.Println()
	if info.Latest != "" {
		fmt.Printf("latest:  %s\n", info.Latest)
	}
	if info.Dev {
		fmt.Println("status:  development build; update check skipped")
		return 0
	}
	if !info.Available {
		fmt.Println("status:  up to date")
		return 0
	}
	fmt.Println("status:  update available")
	if checkOnly {
		printUpdateInstructions(info, install)
		return 0
	}
	if !assumeYes {
		fmt.Printf("\nUpdate to %s? [y/N] ", info.Latest)
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
		default:
			fmt.Println("cancelled")
			return 0
		}
	}

	installCtx, installCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer installCancel()
	switch install.Kind {
	case update.KindAppImage:
		if err := applyAppImageUpdate(installCtx, info, install.Path); err != nil {
			return fail(err)
		}
		fmt.Println("updated AppImage; restart warden to use the new version")
		return 0
	case update.KindRPM:
		if err := applyRPMUpdate(installCtx, info); err != nil {
			return fail(err)
		}
		fmt.Println("RPM updated; restart warden to use the new version")
		return 0
	default:
		printUpdateInstructions(info, install)
		return 0
	}
}

func printUpdateInstructions(info update.Info, install update.Install) {
	fmt.Println(update.Instructions(info, install))
}

func applyAppImageUpdate(ctx context.Context, info update.Info, path string) error {
	return update.ApplyAppImage(ctx, info, path)
}

func applyRPMUpdate(ctx context.Context, info update.Info) error {
	path, cleanup, err := update.PrepareRPM(ctx, info)
	if err != nil {
		return err
	}
	defer cleanup()
	cmd := exec.Command("sudo", "zypper", "--no-gpg-checks", "--non-interactive", "install", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("zypper install failed: %w\nmanual: sudo zypper --no-gpg-checks install %s", err, path)
	}
	return nil
}

func cmdReport(args []string) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.Usage = usageText
	var cfgPath, statePath string
	var asJSON bool
	var last int
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.StringVar(&statePath, "state", "", "state file")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	fs.IntVar(&last, "last", 20, "number of recent runs")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if statePath == "" {
		cfg, err := loadConfig(cfgPath, "unused", 0)
		if err == nil {
			statePath = cfg.StateFile
		} else {
			c := &config.Config{}
			c.Defaults()
			statePath = c.StateFile
		}
	}
	st, err := state.Load(statePath)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		raw, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	printHistory(st.History, last)
	return 0
}

func printHistory(history []state.RunRecord, last int) {
	if len(history) == 0 {
		fmt.Println("no runs recorded yet")
		return
	}
	var total state.RunRecord
	for _, r := range history {
		total.Input += r.Input
		total.Output += r.Output
		total.Reasoning += r.Reasoning
		total.CacheRead += r.CacheRead
		total.CacheWrite += r.CacheWrite
		total.SubInput += r.SubInput
		total.SubOutput += r.SubOutput
		total.SubReasoning += r.SubReasoning
		total.SubCacheRead += r.SubCacheRead
		total.SubCacheWrite += r.SubCacheWrite
		total.Cost += r.Cost
		total.Requests += r.Requests
	}
	fmt.Printf("runs=%d requests=%d cost=$%.6f\n", len(history), total.Requests, total.Cost)
	fmt.Printf("tokens: in=%d out=%d reasoning=%d cache_read=%d cache_write=%d\n",
		total.Input, total.Output, total.Reasoning, total.CacheRead, total.CacheWrite)
	fmt.Printf("subagents: in=%d out=%d reasoning=%d cache_read=%d cache_write=%d\n\n",
		total.SubInput, total.SubOutput, total.SubReasoning, total.SubCacheRead, total.SubCacheWrite)

	start := 0
	if last > 0 && len(history) > last {
		start = len(history) - last
	}
	fmt.Printf("%-22s %-12s %-18s %9s %9s %8s %10s %10s\n",
		"run", "agent", "status", "in", "out", "reason", "cost", "dur")
	for _, r := range history[start:] {
		fmt.Printf("%-22s %-12s %-18s %9d %9d %8d %10.6f %9.1fs  %s\n",
			short(r.ID), r.Agent, r.Status, r.Input, r.Output, r.Reasoning, r.Cost, r.DurationSec,
			registry.PublicName(r.Model))
	}
}

func short(id string) string {
	if len(id) > 20 {
		return id[:20]
	}
	return id
}

func cmdContext(args []string) int {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var cfgPath, statePath string
	var asJSON bool
	var last int
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.StringVar(&statePath, "state", "", "state file")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	fs.IntVar(&last, "last", 20, "number of recent entries")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if statePath == "" {
		cfg, err := loadConfig(cfgPath, "unused", 0)
		if err == nil {
			statePath = cfg.StateFile
		} else {
			c := &config.Config{}
			c.Defaults()
			statePath = c.StateFile
		}
	}
	dir := economy.ContextDir(statePath)
	entries, err := economy.LastEntries(dir, last)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		raw, _ := json.MarshalIndent(entries, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	if len(entries) == 0 {
		fmt.Println("no compacted tool outputs recorded")
		return 0
	}
	fmt.Printf("%-19s %-8s %9s %7s  %s\n", "TIME", "TOOL", "BYTES", "LINES", "COMMAND / PATH")
	for _, e := range entries {
		when := e.Time
		if t, err := time.Parse(time.RFC3339, e.Time); err == nil {
			when = t.Local().Format("2006-01-02 15:04:05")
		}
		what := e.Command
		if what == "" {
			what = e.Path
		}
		fmt.Printf("%-19s %-8s %9d %7d  %s\n", when, e.Tool, e.Bytes, e.Lines, cutText(what, 60))
		if e.Command != "" {
			fmt.Printf("%62s%s\n", "", cutText(e.Path, 80))
		}
	}
	fmt.Printf("\n%d entr(y/ies) in %s\n", len(entries), dir)
	return 0
}

func cmdSkills(args []string) int {
	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(args[0])
		args = args[1:]
	}
	if action != "list" && action != "validate" {
		return fail(fmt.Errorf("usage: warden skills [list|validate]"))
	}

	fs := flag.NewFlagSet("skills", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var cfgPath, workdir string
	var asJSON bool
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.StringVar(&workdir, "workdir", "", "working directory")
	fs.StringVar(&workdir, "w", "", "working directory")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(fs.Args()) > 0 {
		return fail(fmt.Errorf("unexpected argument %q", fs.Args()[0]))
	}

	cfg, err := loadConfig(cfgPath, "", 0)
	if err != nil {
		return fail(err)
	}
	if workdir == "" {
		workdir = "."
	}
	roots, err := skills.Resolve(workdir, cfg.Skills.Paths)
	if err != nil {
		return fail(err)
	}
	res := skills.Discover(roots)

	if asJSON {
		raw, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(raw))
		if action == "validate" && len(res.Warnings) > 0 {
			return 1
		}
		return 0
	}

	if action == "validate" {
		if len(res.Warnings) > 0 {
			for _, warning := range res.Warnings {
				fmt.Fprintf(os.Stderr, "warning: %s\n", warning)
			}
			return 1
		}
		fmt.Printf("skills: ok (%d)\n", len(res.Skills))
		return 0
	}

	if len(res.Roots) == 0 {
		fmt.Println("skills: no roots found (add .warden/skills/<name>/SKILL.md)")
		return 0
	}
	fmt.Printf("roots: %s\n", strings.Join(res.Roots, ", "))
	if len(res.Skills) == 0 {
		fmt.Println("skills: none found")
	} else {
		fmt.Printf("skills: %d\n", len(res.Skills))
		for _, s := range res.Skills {
			mode := "autoinvoke"
			switch {
			case s.Description == "":
				mode = "no-desc"
			case !s.AutoInvoke:
				mode = "user-only"
			}
			fmt.Printf("  %-20s %-10s %s\n", s.Name, mode, cutText(s.Description, 70))
		}
	}
	for _, warning := range res.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", warning)
	}
	return 0
}

func cutText(s string, n int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

type gcResult struct {
	DryRun            bool                `json:"dry_run"`
	Context           economy.PruneStats  `json:"context"`
	SessionsCandidate int                 `json:"sessions_candidate"`
	SessionsDeleted   int                 `json:"sessions_deleted"`
	SessionsFailed    int                 `json:"sessions_failed"`
	Sessions          []usage.SessionInfo `json:"sessions,omitempty"`
}

func cmdGC(args []string) int {
	fs := flag.NewFlagSet("gc", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var cfgPath, statePath, older string
	var dryRun, noContext, noSessions, asJSON bool
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.StringVar(&statePath, "state", "", "state file")
	fs.StringVar(&older, "older-than", "7d", "remove entries older than this (e.g. 7d, 48h)")
	fs.BoolVar(&dryRun, "dry-run", false, "only report what would be removed")
	fs.BoolVar(&noContext, "no-context", false, "do not prune compacted tool outputs")
	fs.BoolVar(&noSessions, "no-sessions", false, "do not prune engine sessions")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	age, err := parseAge(older)
	if err != nil {
		return fail(err)
	}
	cutoff := time.Now().Add(-age)
	cfg, cfgErr := loadConfig(cfgPath, "unused", 0)
	if statePath == "" {
		if cfgErr == nil {
			statePath = cfg.StateFile
		} else {
			c := &config.Config{}
			c.Defaults()
			statePath = c.StateFile
		}
	}
	result := gcResult{DryRun: dryRun}
	if !noContext {
		stats, err := economy.PruneContext(economy.ContextDir(statePath), cutoff, dryRun)
		if err != nil {
			return fail(err)
		}
		result.Context = stats
	}
	if !noSessions {
		sessions, err := usage.OldSessions(cutoff)
		if err == nil {
			result.SessionsCandidate = len(sessions)
			result.Sessions = sessions
			if !dryRun {
				bin := "opencode"
				if cfg != nil && cfg.EngineBin != "" {
					bin = cfg.EngineBin
				}
				for _, s := range sessions {
					if err := deleteEngineSession(bin, s.ID); err != nil {
						result.SessionsFailed++
						continue
					}
					result.SessionsDeleted++
				}
			}
		}
	}
	if asJSON {
		raw, _ := json.MarshalIndent(result, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	fmt.Printf("context: kept %d, removed %d file(s) (%s) [dry-run=%v]\n",
		result.Context.EntriesKept, result.Context.FilesRemoved, humanBytes(result.Context.BytesFreed), dryRun)
	fmt.Printf("sessions: candidates=%d deleted=%d failed=%d\n",
		result.SessionsCandidate, result.SessionsDeleted, result.SessionsFailed)
	return 0
}

func deleteEngineSession(bin, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "session", "delete", "--standalone", id)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func parseAge(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 7 * 24 * time.Hour, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return 0, fmt.Errorf("age must be positive")
		}
		return d, nil
	}
	unit := s[len(s)-1]
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid age %q (use e.g. 7d, 48h)", s)
	}
	switch unit {
	case 'd':
		return time.Duration(n) * 24 * time.Hour, nil
	case 'w':
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	}
	return 0, fmt.Errorf("invalid age %q (use e.g. 7d, 48h)", s)
}

func diffToolStats(before, after map[string]economy.ToolStats) map[string]economy.ToolStats {
	if len(after) == 0 {
		return nil
	}
	out := map[string]economy.ToolStats{}
	for tool, a := range after {
		b := before[tool]
		d := economy.ToolStats{
			Results: a.Results - b.Results, BytesBefore: a.BytesBefore - b.BytesBefore,
			BytesAfter: a.BytesAfter - b.BytesAfter, TokensSaved: a.TokensSaved - b.TokensSaved,
			Stored: a.Stored - b.Stored, Summarized: a.Summarized - b.Summarized,
		}
		if d.Results > 0 || d.BytesBefore > 0 {
			out[tool] = d
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func dirSize(dir string) (int64, int) {
	var total int64
	var files int
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		files++
	}
	return total, files
}

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.Usage = usageText
	var cfgPath string
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cfg, err := loadConfig(cfgPath, "", 0)
	if err != nil {
		return fail(err)
	}
	if !cfg.HasModel() {
		return fail(fmt.Errorf("no model configured: set model in config"))
	}
	if err := validateContextWindow(cfg); err != nil {
		return fail(err)
	}
	fmt.Printf("config: %s\n", coalesce(cfgPath, "defaults"))
	fmt.Printf("model:  %s\n", cfg.Model)
	fmt.Printf("fallbacks: %s\n", strings.Join(cfg.Fallbacks, " -> "))
	fmt.Printf("budget/run: $%.2f\n", cfg.Budget)
	for _, name := range append([]string{cfg.Model}, cfg.Fallbacks...) {
		ref := resolveModelRef(name)
		l := registry.LimitsFor(ref)
		p := registry.PriceFor(ref)
		fmt.Printf("  %-45s rpm=%d tpm=%d rpd=%d tpd=%d  $%.2f/$%.2f per 1M\n",
			name, l.RPM, l.TPM, l.RPD, l.TPD, p.Input, p.Output)
	}
	fmt.Printf("subagents: model=%s fallback=%s\n", coalesce(cfg.Subagents.Model, "-"), coalesce(cfg.Subagents.FallbackModel, "-"))
	if cfg.ImageModel != "" {
		if m, ok := registry.Resolve(cfg.ImageModel); ok {
			fmt.Printf("image_model: %s (%s, $%.3f/image)\n", m.Alias, m.Label, m.Price.Image)
		} else {
			fmt.Printf("image_model: %s\n", cfg.ImageModel)
		}
	}
	fmt.Printf("economy: mode=%s output_cap=%d input_cap=%d context_window=%d\n",
		cfg.Economy.Mode, cfg.Economy.OutputCap(), cfg.Economy.MaxInputTokens, cfg.ContextWindow)
	fmt.Printf("gateway: always on (free-tier direct)\n")
	fmt.Printf("registry: %d providers, %d models\n", len(registry.Providers()), len(registry.Models()))
	agents := (&warden.Runner{Cfg: cfg}).AgentNames("")
	fmt.Printf("agents: %s\n", strings.Join(agents, ", "))
	return 0
}

func validateContextWindow(cfg *config.Config) error {
	if cfg.ContextWindow <= 0 {
		return nil
	}
	model, ok := registry.Resolve(cfg.Model)
	if !ok {
		return nil
	}
	if context := registry.ContextFor(model.Ref()); context > 0 && int(cfg.ContextWindow) > context {
		return fmt.Errorf("context_window %d exceeds the model context %d", cfg.ContextWindow, context)
	}
	return nil
}

func resolveModelRef(name string) string {
	if m, ok := registry.Resolve(name); ok {
		return m.Ref()
	}
	return name
}

type publicModel struct {
	Alias      string  `json:"alias"`
	Label      string  `json:"label"`
	Type       string  `json:"type,omitempty"`
	Context    int     `json:"context"`
	Input      float64 `json:"input_per_million"`
	Output     float64 `json:"output_per_million"`
	ImagePrice float64 `json:"image_price,omitempty"`
}

func cmdModels(args []string) int {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var asJSON, all bool
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	fs.BoolVar(&all, "all", false, "include models whose provider key is not set")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	entries := publicModels(all)
	if len(fs.Args()) > 0 {
		want := fs.Args()[0]
		for _, m := range registry.Models() {
			if m.Alias != want {
				continue
			}
			e := toPublicModel(m)
			if asJSON {
				raw, _ := json.MarshalIndent(e, "", "  ")
				fmt.Println(string(raw))
				return 0
			}
			if e.Type == "image" {
				fmt.Printf("alias:   %s\nlabel:   %s\ntype:    image\nprice:   $%.3f/image\n",
					e.Alias, e.Label, e.ImagePrice)
				return 0
			}
			fmt.Printf("alias:   %s\nlabel:   %s\ncontext: %s\ninput:   $%.2f/M\noutput:  $%.2f/M\n",
				e.Alias, e.Label, fmtContext(e.Context), e.Input, e.Output)
			return 0
		}
		return fail(fmt.Errorf("unknown model alias %q", want))
	}
	if asJSON {
		raw, _ := json.MarshalIndent(entries, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	fmt.Printf("%-22s %-30s %8s %10s %10s\n", "ALIAS", "LABEL", "CTX", "$IN/M", "$OUT/M")
	var images []publicModel
	for _, e := range entries {
		if e.Type == "image" {
			images = append(images, e)
			continue
		}
		fmt.Printf("%-22s %-30s %8s %10.2f %10.2f\n",
			e.Alias, e.Label, fmtContext(e.Context), e.Input, e.Output)
	}
	if len(images) > 0 {
		fmt.Printf("\nIMAGE MODELS\n%-22s %-30s %12s\n", "ALIAS", "LABEL", "$IMAGE")
		for _, e := range images {
			fmt.Printf("%-22s %-30s %12.3f\n", e.Alias, e.Label, e.ImagePrice)
		}
	}
	return 0
}

func publicModels(all bool) []publicModel {
	src := registry.AvailableModels()
	if all {
		src = registry.Models()
	}
	out := make([]publicModel, 0, len(src))
	for _, m := range src {
		out = append(out, toPublicModel(m))
	}
	return out
}

func toPublicModel(m registry.Model) publicModel {
	return publicModel{
		Alias: m.Alias, Label: m.Label, Type: m.Type, Context: m.Context,
		Input: m.Price.Input, Output: m.Price.Output, ImagePrice: m.Price.Image,
	}
}

func fmtContext(n int) string {
	if n <= 0 {
		return "-"
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

type publicProvider struct {
	Provider string   `json:"provider"`
	Upstream string   `json:"upstream"`
	Env      []string `json:"env"`
	Status   string   `json:"status"`
	KeyURL   string   `json:"key_url,omitempty"`
}

func cmdProviders(args []string) int {
	fs := flag.NewFlagSet("providers", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	applySecretFiles()
	var views []publicProvider
	for _, p := range registry.Providers() {
		status := "missing"
		if p.Protocol == registry.Free {
			status = "managed"
		} else {
			for _, env := range p.Env {
				if os.Getenv(env) != "" {
					status = "configured"
					break
				}
			}
		}
		views = append(views, publicProvider{
			Provider: p.ID, Upstream: coalesce(p.Upstream, "managed"),
			Env: p.Env, Status: status, KeyURL: p.KeyURL,
		})
	}
	if asJSON {
		raw, _ := json.MarshalIndent(views, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	fmt.Printf("%-14s %-38s %-32s %s\n", "PROVIDER", "UPSTREAM", "ENV", "STATUS")
	for _, v := range views {
		fmt.Printf("%-14s %-38s %-32s %s\n", v.Provider, v.Upstream, strings.Join(v.Env, ","), v.Status)
	}
	fmt.Println("\nSet keys through the environment, an env file, or Docker secrets:")
	fmt.Println("  docker run --env-file ./warden.env ...")
	fmt.Println("  docker run -e SILICONFLOW_API_KEY=... ...")
	fmt.Println("  docker run -e SILICONFLOW_API_KEY_FILE=/run/secrets/siliconflow ...")
	fmt.Println("Never put key values in warden.yaml.")
	return 0
}

type doctorCheck struct {
	Check  string `json:"check"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func cmdDoctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usageText
	var cfgPath, workdir string
	var asJSON bool
	fs.StringVar(&cfgPath, "config", "", "configuration file")
	fs.StringVar(&cfgPath, "c", "", "configuration file")
	fs.StringVar(&workdir, "workdir", "", "working directory")
	fs.StringVar(&workdir, "w", "", "working directory")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cfg, err := loadConfig(cfgPath, "", 0)
	if err != nil {
		return fail(err)
	}
	applySecretFiles()

	var checks []doctorCheck
	status := "ok"
	add := func(name, st, detail string) {
		checks = append(checks, doctorCheck{name, st, detail})
		if st == "fail" {
			status = "fail"
		}
	}

	if _, err := exec.LookPath(cfg.EngineBin); err != nil {
		add("engine", "fail", "engine binary not found in PATH")
	} else {
		add("engine", "ok", "engine binary available")
		vctx, vcancel := context.WithTimeout(context.Background(), 5*time.Second)
		version, verr := engine.Version(vctx, cfg.EngineBin)
		vcancel()
		if verr != nil {
			add("engine-version", "warn", "could not read version: "+verr.Error())
		} else {
			estatus := "ok"
			detail := version
			if engine.CompareVersions(version, engine.MinInteractive) < 0 {
				estatus = "warn"
				detail += " (interactive mode requires >= " + engine.MinInteractive + ")"
			} else if engine.CompareVersions(version, engine.MinImage) < 0 {
				detail += " (image generation requires >= " + engine.MinImage + ")"
			}
			if engine.CompareVersions(version, engine.MinCodeMode) < 0 {
				detail += " (Code Mode requires >= " + engine.MinCodeMode + ")"
			}
			if engine.CompareVersions(version, engine.MinSkills) < 0 {
				detail += " (skills require >= " + engine.MinSkills + ")"
			}
			add("engine-version", estatus, detail)
		}
	}

	updateCtx, updateCancel := context.WithTimeout(context.Background(), 8*time.Second)
	info, updateErr := update.Check(updateCtx, version, cfg.StateFile, update.DefaultTTL, false)
	updateCancel()
	switch {
	case updateErr != nil && info.Latest == "":
		add("update", "warn", "check failed: "+updateErr.Error())
	case info.Dev:
		add("update", "ok", "development build; update check skipped")
	case info.Available:
		add("update", "warn", info.Latest+" available; run `warden update`")
	default:
		add("update", "ok", "up to date")
	}

	dir := filepath.Dir(cfg.StateFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		add("state", "fail", "cannot create "+dir+": "+err.Error())
	} else {
		f, err := os.CreateTemp(dir, ".warden-check-*")
		if err != nil {
			add("state", "fail", "cannot write to "+dir)
		} else {
			f.Close()
			os.Remove(f.Name())
			add("state", "ok", cfg.StateFile)
		}
	}

	if workdir == "" {
		workdir = "."
	}
	if roots, err := skills.Resolve(workdir, cfg.Skills.Paths); err != nil {
		add("skills", "fail", err.Error())
	} else {
		res := skills.Discover(roots)
		status := "ok"
		detail := fmt.Sprintf("%d skill(s) in %d root(s)", len(res.Skills), len(res.Roots))
		if len(res.Warnings) > 0 {
			status = "warn"
			detail += fmt.Sprintf(", %d warning(s)", len(res.Warnings))
		}
		add("skills", status, detail)
	}

	ctxDir := economy.ContextDir(cfg.StateFile)
	entries, _ := economy.ReadIndex(ctxDir)
	ctxSize, ctxFiles := dirSize(ctxDir)
	ctxStatus := "ok"
	if ctxSize > 100<<20 {
		ctxStatus = "warn"
	}
	add("context", ctxStatus, fmt.Sprintf("%d file(s), %s, %d index entry(ies): %s",
		ctxFiles, humanBytes(ctxSize), len(entries), ctxDir))

	if dbPath, err := usage.DBPath(); err == nil {
		if st, err := os.Stat(dbPath); err == nil {
			add("engine-db", "ok", fmt.Sprintf("%s %s", humanBytes(st.Size()), dbPath))
		} else {
			add("engine-db", "warn", "not created yet: "+dbPath)
		}
		if n, err := usage.CountSessions(); err == nil {
			st := "ok"
			if n > 5000 {
				st = "warn"
			}
			add("engine-sessions", st, fmt.Sprintf("%d session(s)", n))
		}
	}

	routed := 0
	for _, p := range registry.Providers() {
		if p.Protocol == registry.Free || p.Upstream == "" {
			continue
		}
		routed++
	}
	add("gateway", "ok", fmt.Sprintf("always on; %d provider(s) routed, free-tier direct", routed))

	for _, p := range registry.Providers() {
		if p.Protocol == registry.Free {
			add("provider/"+p.ID, "ok", "managed, no key required")
			continue
		}
		found := false
		for _, env := range p.Env {
			if os.Getenv(env) != "" {
				found = true
				break
			}
		}
		if found {
			add("provider/"+p.ID, "ok", p.Upstream)
		} else {
			add("provider/"+p.ID, "warn", "missing credentials: "+strings.Join(p.Env, ", "))
		}
	}

	seen := map[string]bool{}
	for _, m := range registry.Models() {
		if m.Alias == "" || m.Ref() == "" {
			add("registry", "fail", "model entry with empty alias or reference")
			continue
		}
		if seen[m.Alias] {
			add("registry/"+m.Alias, "fail", "duplicate alias")
		}
		seen[m.Alias] = true
	}
	add("registry", "ok", fmt.Sprintf("%d providers, %d models", len(registry.Providers()), len(registry.Models())))

	if !cfg.HasModel() {
		add("model", "warn", "no model selected in config; pass -m at run time")
	} else if _, ok := registry.Resolve(cfg.Model); ok {
		add("model", "ok", cfg.Model)
	} else {
		add("model", "warn", "model is not in the built-in registry: "+cfg.Model)
	}

	if asJSON {
		raw, _ := json.MarshalIndent(checks, "", "  ")
		fmt.Println(string(raw))
	} else {
		for _, c := range checks {
			fmt.Printf("%-5s %-20s %s\n", strings.ToUpper(c.Status), c.Check, c.Detail)
		}
	}
	if status == "fail" {
		return 1
	}
	return 0
}

func coalesce(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// applySecretFiles resolves <ENV>_FILE variables (Docker secrets) into the
// environment used by the engine and gateway. Key values are never logged.
func applySecretFiles() {
	names := map[string]bool{}
	for _, p := range registry.Providers() {
		for _, env := range p.Env {
			names[env] = true
		}
	}
	names["WARDEN_API_KEY"] = true
	for name := range names {
		if os.Getenv(name) != "" {
			continue
		}
		path := os.Getenv(name + "_FILE")
		if path == "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if v := strings.TrimSpace(string(raw)); v != "" {
			os.Setenv(name, v)
		}
	}
}

func resolveAPIKey(rf *runFlags) (string, error) {
	if rf.apiKey != "" && rf.apiKeyFile != "" {
		return "", fmt.Errorf("use either --api-key or --api-key-file")
	}
	if rf.apiKeyFile != "" {
		raw, err := os.ReadFile(rf.apiKeyFile)
		if err != nil {
			return "", fmt.Errorf("read api key file: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	if rf.apiKey != "" {
		return rf.apiKey, nil
	}
	return strings.TrimSpace(os.Getenv("WARDEN_API_KEY")), nil
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "error:", err)
	return 1
}
