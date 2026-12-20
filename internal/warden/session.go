package warden

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/engine"
	"github.com/esdras-schonevald/open-warden/internal/engineserver"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
	"github.com/esdras-schonevald/open-warden/internal/report"
	"github.com/esdras-schonevald/open-warden/internal/review"
	"github.com/esdras-schonevald/open-warden/internal/usage"
)

// DefaultSessionBudget is the fallback TUI ceiling when neither the caller
// nor the config sets a budget and the provider balance is unavailable.
const DefaultSessionBudget = 2.00

const (
	streamReconnectAttempts = 5
	streamReconnectMin      = 200 * time.Millisecond
	streamReconnectMax      = 2 * time.Second
)

// SessionEventKind classifies a streamed interactive event.
type SessionEventKind string

const (
	EventTextStart           SessionEventKind = "text_start"
	EventTextDelta           SessionEventKind = "text_delta"
	EventTextEnd             SessionEventKind = "text_end"
	EventReasoningStart      SessionEventKind = "reasoning_start"
	EventReasoningDelta      SessionEventKind = "reasoning_delta"
	EventReasoningEnd        SessionEventKind = "reasoning_end"
	EventToolStart           SessionEventKind = "tool_start"
	EventToolInput           SessionEventKind = "tool_input"
	EventToolCall            SessionEventKind = "tool_call"
	EventToolSuccess         SessionEventKind = "tool_success"
	EventToolFailed          SessionEventKind = "tool_failed"
	EventStepStarted         SessionEventKind = "step_started"
	EventStepEnded           SessionEventKind = "step_ended"
	EventUsage               SessionEventKind = "usage"
	EventExecutionStart      SessionEventKind = "execution_started"
	EventExecutionOK         SessionEventKind = "execution_succeeded"
	EventExecutionFailed     SessionEventKind = "execution_failed"
	EventInterrupted         SessionEventKind = "interrupted"
	EventBudget              SessionEventKind = "budget_exceeded"
	EventInteraction         SessionEventKind = "interaction"
	EventInteractionResolved SessionEventKind = "interaction_resolved"
	EventNotice              SessionEventKind = "notice"
)

// QuestionOption is one clickable option in an interaction.
type QuestionOption struct {
	Value       string
	Label       string
	Description string
}

// Interaction is a pending prompt from an interactive tool call: a
// "question" with 2-3 options (plus an optional free-text answer), a
// "confirm" request rendered as a confirm button, or a "permission" request
// for external access rendered with formal Confirm/Deny buttons.
type Interaction struct {
	ID        string
	SessionID string
	Kind      string
	Title     string
	Message   string
	Options   []QuestionOption
	AllowText bool

	// Permission-only fields.
	Action           string
	Resources        []string
	Save             []string
	EnginePermission bool

	// Review-only fields.
	Review *review.RoundView
}

// SessionEvent is a UI-facing event from an interactive session. Engine
// specifics (SSE field names, HTTP) never leave this package.
type SessionEvent struct {
	Kind        SessionEventKind
	SessionID   string
	MessageID   string
	Text        string
	ToolID      string
	ToolName    string
	ToolInput   string
	ToolOK      bool
	Model       string
	Cost        float64
	Tokens      usage.Totals
	Err         string
	Interaction *Interaction
	FormID      string
}

// ModelWindow pairs a model alias with its live rate-limit windows.
type ModelWindow struct {
	Model string
	Usage limiter.WindowUsage
}

// Snapshot is the data the UI needs to render the consumption panel.
type Snapshot struct {
	SessionID      string
	Model          string
	Agent          string
	Status         string
	Turns          int
	Elapsed        time.Duration
	Budget         float64
	Cost           float64
	Usage          *usage.Report
	Images         int
	ImageCost      float64
	Workdir        string
	PermissionMode string
	Windows        []ModelWindow
	Fallbacks      []report.FallbackEvent
	RateWaits      int
}

// Session is a long-lived interactive engine session. It is additive: the
// one-shot Runner.Run path is untouched.
type Session struct {
	Runner  *Runner
	Options Options
	Cfg     *config.Config

	ID      string
	Started time.Time

	server    *engineserver.Server
	cleanup   func()
	chain     []string
	ephemeral bool

	ctx      context.Context
	cancel   context.CancelFunc
	events   chan SessionEvent
	evCancel context.CancelFunc

	mu             sync.Mutex
	model          string
	agent          string
	status         string
	workdir        string
	permissionMode string
	allowlist      Allowlist
	statePath      string
	toolInputs     map[string]string
	turns          int
	budget         float64
	spent          float64
	imageBase      float64
	imageCount     int
	usage          *usage.Report
	fallbacks      []report.FallbackEvent
	rateWaits      int
	lastPrompt     string
	lastInput      string
	lastMsgID      string
	lastFailure    engine.ErrClass
	attempt        int
	awaitingStart  bool
	turnStarted    int64
	lastEvent      time.Time
	streamRetry    time.Duration
	terminalSeq    int
	closed         bool
	wg             sync.WaitGroup

	reviewMu            sync.Mutex
	reviewCommitMu      sync.Mutex
	reviewBase          review.Baseline
	reviewBaselineSet   bool
	reviewActive        *review.Review
	reviewFormID        string
	reviewFormSessionID string
	reviewProvider      review.DiagramProvider
	reviewSeq           uint64
}

// ErrSessionNotFound reports that a resumed session no longer exists in the engine.
var ErrSessionNotFound = errors.New("engine session not found")

// SessionWorkdir resolves the canonical workdir used as the interactive
// session key for the given options.
func (r *Runner) SessionWorkdir(opts Options) (string, error) {
	spec, _ := r.Cfg.Agent(opts.Agent)
	return NormalizeWorkdir(firstNonEmpty(opts.Workdir, spec.Workdir, "."), ".")
}

// StartSession starts a private engine server and creates a session.
func (r *Runner) StartSession(parent context.Context, opts Options) (*Session, error) {
	return r.startSession(parent, opts, "")
}

// ResumeSession starts a private engine server and attaches to an existing
// persisted engine session instead of creating a new one.
func (r *Runner) ResumeSession(parent context.Context, opts Options, sessionID string) (*Session, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("resume session: missing session id")
	}
	return r.startSession(parent, opts, sessionID)
}

func (r *Runner) startSession(parent context.Context, opts Options, resumeID string) (*Session, error) {
	if r.GatewayURL == "" {
		return nil, errors.New("interactive session requires the request gateway")
	}
	spec, _ := r.Cfg.Agent(opts.Agent)
	chain := r.chain(opts, spec)
	if len(chain) == 0 {
		return nil, errors.New("no model configured")
	}
	for _, m := range chain {
		if r.Custom != nil && strings.HasPrefix(m, "custom/") {
			continue
		}
		if _, ok := registry.ProviderForRef(m); !ok {
			return nil, fmt.Errorf("unsupported provider in model %q; run `open-warden models` to list supported models", m)
		}
	}
	primary := chain[0]
	if m, _, _, err := r.admission(chain, r.estimateTokens("")); err == nil && m != "" {
		primary = m
	}
	_ = spec
	workdir, err := r.SessionWorkdir(opts)
	if err != nil {
		return nil, err
	}
	permissionMode := opts.PermissionMode
	if permissionMode == "" && r.Cfg != nil {
		permissionMode = r.Cfg.Permissions.Mode
	}
	permissionMode = NormalizePermissionMode(permissionMode)
	allow, err := r.permissionAllowlist(workdir, opts.AllowedPaths)
	if err != nil {
		return nil, fmt.Errorf("permissions: %w", err)
	}
	env, cleanup, err := r.prepareEngineConfig(primary, workdir, allow, permissionMode)
	if err != nil {
		return nil, err
	}
	if r.Custom != nil {
		env = append(env, "WARDEN_CUSTOM_API_KEY="+r.Custom.APIKey)
	} else if name, value := r.apiKeyEnv(primary); name != "" {
		env = append(env, name+"="+value)
	}
	sctx, cancel := context.WithCancel(parent)
	srv, err := engineserver.Start(sctx, engineserver.Options{
		Binary:  r.Cfg.EngineBin,
		Workdir: workdir,
		Env:     env,
	})
	if err != nil {
		cleanup()
		cancel()
		return nil, err
	}
	id := resumeID
	resuming := resumeID != ""
	if resuming {
		exists, err := srv.SessionExists(sctx, id)
		if err != nil {
			_ = srv.Close()
			cleanup()
			cancel()
			return nil, fmt.Errorf("check session: %w", err)
		}
		if !exists {
			_ = srv.Close()
			cleanup()
			cancel()
			return nil, ErrSessionNotFound
		}
	} else {
		id, err = srv.CreateSession(sctx, "open-warden")
		if err != nil {
			_ = srv.Close()
			cleanup()
			cancel()
			return nil, err
		}
	}
	pid, mid := modelParts(registry.EngineRef(primary))
	if err := srv.SetModel(sctx, id, pid, mid); err != nil {
		if !resuming {
			_ = srv.DeleteSession(sctx, id)
		}
		_ = srv.Close()
		cleanup()
		cancel()
		return nil, err
	}
	agent := normalizeAgentMode(opts.AgentMode)
	if resuming || agent == "plan" {
		if err := srv.SwitchAgent(sctx, id, agent); err != nil {
			if !resuming {
				_ = srv.DeleteSession(sctx, id)
			}
			_ = srv.Close()
			cleanup()
			cancel()
			return nil, fmt.Errorf("select %s agent: %w", agent, err)
		}
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = r.Cfg.Budget
	}
	if budget <= 0 {
		budget = DefaultSessionBudget
	}
	imageBase, imageCount := r.imageSnapshot()
	s := &Session{
		Runner:         r,
		Options:        opts,
		Cfg:            r.Cfg,
		ID:             id,
		Started:        time.Now(),
		server:         srv,
		cleanup:        cleanup,
		chain:          chain,
		ephemeral:      opts.Ephemeral,
		ctx:            sctx,
		cancel:         cancel,
		events:         make(chan SessionEvent, 256),
		model:          primary,
		agent:          agent,
		status:         "idle",
		workdir:        workdir,
		permissionMode: permissionMode,
		allowlist:      allow,
		statePath:      envValue(env, "WARDEN_PERMISSION_STATE"),
		toolInputs:     map[string]string{},
		budget:         budget,
		imageBase:      imageBase,
		imageCount:     imageCount,
	}
	evCtx, evCancel := context.WithCancel(sctx)
	s.evCancel = evCancel
	stream, errc, ready := srv.Events(evCtx)
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.consume(evCtx, stream, errc, ready)
	}()
	go func() {
		defer s.wg.Done()
		s.watchBudget(sctx)
	}()
	return s, nil
}

// prepareEngineConfig builds the scoped engine config (gateway overrides,
// subagent policy, economy, disabled tools and skill roots).
func (r *Runner) prepareEngineConfig(primary, workdir string, allow Allowlist, mode string) ([]string, func(), error) {
	pol := engine.SubagentPolicy{}
	if r.subagentEnabled() {
		sub := r.subagentModel(primary)
		if sub != "" {
			pol = engine.SubagentPolicy{Enabled: true, Model: registry.EngineRef(sub)}
		}
	}
	skillPaths, err := r.skillPaths(workdir)
	if err != nil {
		return nil, nil, fmt.Errorf("skills: %w", err)
	}
	state := allow.State(workdir, mode)
	return engine.PrepareConfig(engine.ConfigOptions{
		Subagents:    pol,
		Providers:    r.providerOverrides(),
		Economy:      &r.Cfg.Economy,
		DisableTools: r.disabledToolsFor(true),
		ImageModel:   r.engineImageModel(),
		CodeMode:     r.Cfg.Economy.CodeMode,
		MCP:          r.mcpServers(),
		Skills:       skillPaths,
		Interactive:  true,
		ToolTimeout:  r.Cfg.Run.ToolTimeout,
		ToolRetries:  r.Cfg.Run.ToolRetries,
		Permissions: map[string]any{
			"external_directory": "ask",
			"shell":              "ask",
		},
		PermissionState: &state,
	})
}

// NormalizePermissionMode maps a permission mode to "open" or "guarded".
// Unknown values default to open, the permissive interactive default.
func NormalizePermissionMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "guarded") {
		return "guarded"
	}
	return "open"
}

func normalizePermissionMode(mode string) string {
	return NormalizePermissionMode(mode)
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

// Workdir returns the canonical working directory of the session.
func (s *Session) Workdir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workdir
}

// PermissionMode returns the interactive permission mode ("open" or "guarded").
func (s *Session) PermissionMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return normalizePermissionMode(s.permissionMode)
}

// SetPermissionMode changes the interactive permission mode for the current
// session and updates the workdir guard state so the plugin follows live.
func (s *Session) SetPermissionMode(mode string) error {
	mode = NormalizePermissionMode(mode)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session is closed")
	}
	s.permissionMode = mode
	s.Options.PermissionMode = mode
	workdir := s.workdir
	allow := s.allowlist
	statePath := s.statePath
	s.mu.Unlock()
	if statePath != "" {
		return writePermissionState(statePath, allow.State(workdir, mode))
	}
	return nil
}

// MoveWorkdir switches the active working directory without discarding the
// conversation. The engine session is moved server-side and the permission
// allowlist is recomputed for the new tree.
func (s *Session) MoveWorkdir(ctx context.Context, raw string) (string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("session is closed")
	}
	if s.status == "streaming" {
		s.mu.Unlock()
		return "", errors.New("wait for the current turn to finish before switching workdir")
	}
	current := s.workdir
	mode := normalizePermissionMode(s.permissionMode)
	s.mu.Unlock()
	resolved := ResolvePath(raw, current)
	dir, err := NormalizeWorkdir(resolved, current)
	if err != nil {
		return "", err
	}
	if dir == current {
		return dir, nil
	}
	allow, err := s.Runner.permissionAllowlist(dir, s.Options.AllowedPaths)
	if err != nil {
		return "", fmt.Errorf("permissions: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.server.MoveSession(ctx, s.ID, dir); err != nil {
		return "", err
	}
	stateErr := writePermissionState(s.statePath, allow.State(dir, mode))
	s.mu.Lock()
	s.workdir = dir
	s.allowlist = allow
	s.Options.Workdir = dir
	s.mu.Unlock()
	if stateErr != nil {
		return dir, fmt.Errorf("workdir moved but permission state update failed: %w", stateErr)
	}
	return dir, nil
}

// Events returns the UI event stream.
func (s *Session) Events() <-chan SessionEvent { return s.events }

// Send admits a model, selects it on the engine session and submits a prompt.
// The first prompt includes the global/agent policy, exactly like a one-shot
// run; later prompts are the user's text only.
func (s *Session) Send(ctx context.Context, text string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session is closed")
	}
	if s.status == "streaming" {
		s.mu.Unlock()
		return errors.New("a turn is already running")
	}
	first := s.lastPrompt == ""
	s.mu.Unlock()

	prompt := text
	if first {
		composed, err := s.Runner.composePrompt(s.Options.Agent, text)
		if err != nil {
			return err
		}
		prompt = composed
	}
	est := s.Runner.estimateTokens(prompt)
	model, idx, wait, err := s.Runner.admission(s.chain, est)
	if err != nil {
		return err
	}
	if wait > 0 {
		return fmt.Errorf("all models are rate-limited; the nearest window opens in %s", wait.Round(time.Second))
	}
	s.mu.Lock()
	current := s.model
	s.mu.Unlock()
	if idx > 0 {
		s.addFallback(current, model, string(engine.ErrRateLimit), "main")
		s.rateWaits++
	}
	if model != current {
		pid, mid := modelParts(registry.EngineRef(model))
		if err := s.server.SetModel(ctx, s.ID, pid, mid); err != nil {
			return fmt.Errorf("select model: %w", err)
		}
		s.setModel(model)
	}
	if !s.Runner.routed(model) {
		s.Runner.Lim.Consume(registry.LimiterKey(model), est)
	}
	msgID := engine.NewMessageID()
	s.mu.Lock()
	s.status = "streaming"
	s.turnStarted = time.Now().UnixMilli()
	s.awaitingStart = true
	s.mu.Unlock()
	s.captureTurnBaseline(ctx, true)
	if err := s.server.Prompt(ctx, s.ID, prompt, msgID); err != nil {
		s.mu.Lock()
		s.status = "error"
		s.awaitingStart = false
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	s.lastPrompt = prompt
	s.lastInput = text
	s.lastMsgID = msgID
	s.lastFailure = engine.ErrNone
	s.attempt = 0
	s.turns++
	s.mu.Unlock()
	return nil
}

// Retry resends the last prompt on the next available model in the chain.
func (s *Session) Retry(ctx context.Context) error {
	s.mu.Lock()
	if s.lastPrompt == "" {
		s.mu.Unlock()
		return errors.New("nothing to retry")
	}
	if s.status == "streaming" {
		s.mu.Unlock()
		return errors.New("a turn is already running")
	}
	reason := s.lastFailure
	s.mu.Unlock()
	if reason == engine.ErrNone {
		reason = engine.ErrUnavailable
	}
	return s.retryNext(ctx, reason)
}

// retryNext switches to the next model admitted by the limiter and resubmits
// the last prompt under a fresh message id. A fresh id is required: reusing the
// failed user message id makes the engine treat the retry as a duplicate.
func (s *Session) retryNext(ctx context.Context, reason engine.ErrClass) error {
	s.mu.Lock()
	if s.lastPrompt == "" {
		s.mu.Unlock()
		return errors.New("nothing to retry")
	}
	current := s.model
	s.attempt++
	attempt := s.attempt
	prompt := s.lastPrompt
	s.mu.Unlock()
	limit := len(s.chain)
	if s.Cfg != nil && s.Cfg.Fallback.MaxRetries > 0 && s.Cfg.Fallback.MaxRetries < limit {
		limit = s.Cfg.Fallback.MaxRetries
	}
	if attempt > limit {
		return errors.New("retry limit reached")
	}
	est := 0
	if s.Runner != nil {
		est = s.Runner.estimateTokens(prompt)
	}
	next := s.nextAvailableModel(current, est)
	if next == "" || next == current {
		return errors.New("no other model available for retry")
	}
	pid, mid := modelParts(registry.EngineRef(next))
	if err := s.server.SetModel(ctx, s.ID, pid, mid); err != nil {
		return err
	}
	msgID := engine.NewMessageID()
	s.mu.Lock()
	s.model = next
	s.lastMsgID = msgID
	s.status = "streaming"
	s.turnStarted = time.Now().UnixMilli()
	s.awaitingStart = true
	s.mu.Unlock()
	s.addFallback(current, next, string(reason), "main")
	s.captureTurnBaseline(ctx, false)
	if err := s.server.Prompt(ctx, s.ID, prompt, msgID); err != nil {
		s.mu.Lock()
		s.status = "error"
		s.awaitingStart = false
		s.mu.Unlock()
		return err
	}
	return nil
}

// nextAvailableModel returns the next model after current that the limiter
// admits right now, skipping blocked or exhausted models.
func (s *Session) nextAvailableModel(current string, est int) string {
	n := len(s.chain)
	if n == 0 {
		return ""
	}
	start := 0
	for i, m := range s.chain {
		if m == current {
			start = i + 1
			break
		}
	}
	for i := 0; i < n; i++ {
		m := s.chain[(start+i)%n]
		if m == current {
			continue
		}
		if s.Runner != nil && s.Runner.Lim != nil {
			if !s.Runner.Lim.Admit(registry.LimiterKey(m), est).Allowed {
				continue
			}
		}
		return m
	}
	return ""
}

func executionFailureClass(typ, msg string, status int) engine.ErrClass {
	text := strings.TrimSpace(typ + " " + msg + " " + fmt.Sprintf("%d", status))
	if class := engine.Classify(text, 0, false); class != engine.ErrNone {
		return class
	}
	switch {
	case status == 429:
		return engine.ErrRateLimit
	case status == 402:
		return engine.ErrQuota
	case status >= 500:
		return engine.ErrUnavailable
	}
	return engine.ErrNone
}

// maybeFallback records a provider cooldown and automatically retries on the
// next admitted model for failures covered by fallback.on.
func (s *Session) maybeFallback(class engine.ErrClass, retryAfterMs int64) bool {
	if class == engine.ErrNone || s.Runner == nil || s.Cfg == nil || !s.Runner.shouldFallback(class) {
		return false
	}
	s.mu.Lock()
	ready := s.lastPrompt != ""
	streaming := s.status == "streaming"
	current := s.model
	s.mu.Unlock()
	if !ready || !streaming {
		return false
	}
	s.blockModel(current, class, retryAfterMs)
	return s.retryNext(s.ctx, class) == nil
}

func (s *Session) blockModel(model string, class engine.ErrClass, retryAfterMs int64) {
	if s.Runner == nil || s.Runner.Lim == nil {
		return
	}
	if class != engine.ErrRateLimit && class != engine.ErrQuota {
		return
	}
	cooldown := time.Duration(retryAfterMs) * time.Millisecond
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	s.Runner.Lim.Block(registry.LimiterKey(model), time.Now().Add(cooldown))
	if s.Runner.Cfg != nil && s.Runner.Cfg.StateFile != "" {
		_ = s.Runner.persist(nil)
	}
}

// Interrupt stops the current execution and cancels any pending review.
func (s *Session) Interrupt(ctx context.Context) error {
	s.cancelActiveReview(ctx, "interrupt")
	if err := s.server.Interrupt(ctx, s.ID); err != nil {
		return err
	}
	s.mu.Lock()
	wasStreaming := s.status == "streaming"
	if wasStreaming {
		s.status = "interrupted"
	}
	s.mu.Unlock()
	if wasStreaming {
		s.emit(SessionEvent{Kind: EventInterrupted})
	}
	return nil
}

// SetModel switches the session to a public model alias or reference.
func (s *Session) SetModel(ctx context.Context, name string) error {
	m, ok := registry.Resolve(name)
	if !ok {
		return fmt.Errorf("unknown model %q", name)
	}
	ref := m.Ref()
	pid, mid := modelParts(ref)
	if err := s.server.SetModel(ctx, s.ID, pid, mid); err != nil {
		return err
	}
	s.setModel(ref)
	s.emit(SessionEvent{Kind: EventNotice, Text: "model set to " + m.Alias})
	return nil
}

// SetBudget updates the session budget in USD (0 disables the ceiling).
func (s *Session) SetBudget(usd float64) {
	s.mu.Lock()
	s.budget = usd
	s.mu.Unlock()
}

// SetAgentMode switches the engine's primary agent. "plan" denies file edits;
// any other value selects the default "build" agent. The engine applies the
// change from its next model call.
func (s *Session) SetAgentMode(ctx context.Context, mode string) error {
	target := normalizeAgentMode(mode)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session is closed")
	}
	if s.agent == target {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	if err := s.server.SwitchAgent(ctx, s.ID, target); err != nil {
		return err
	}
	s.mu.Lock()
	s.agent = target
	s.mu.Unlock()
	return nil
}

// AgentMode returns the public mode name ("plan" or "agent").
func (s *Session) AgentMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return publicAgentMode(s.agent)
}

func normalizeAgentMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "plan") {
		return "plan"
	}
	return "build"
}

func publicAgentMode(agent string) string {
	if agent == "plan" {
		return "plan"
	}
	return "agent"
}

// ReplyInteraction answers a pending question or confirm prompt for the main
// session. Forms emitted by subagent sessions use ReplyInteractionFor.
func (s *Session) ReplyInteraction(ctx context.Context, formID string, answer map[string]any) error {
	return s.ReplyInteractionFor(ctx, s.ID, formID, answer)
}

// ReplyInteractionFor answers a pending form on the given engine session.
func (s *Session) ReplyInteractionFor(ctx context.Context, sessionID, formID string, answer map[string]any) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session is closed")
	}
	if strings.TrimSpace(formID) == "" {
		return errors.New("missing interaction id")
	}
	if strings.TrimSpace(sessionID) == "" {
		sessionID = s.ID
	}
	return s.server.ReplyForm(ctx, sessionID, formID, answer)
}

// CancelInteraction dismisses a pending question or confirm prompt.
func (s *Session) CancelInteraction(ctx context.Context, formID, reason string) error {
	return s.CancelInteractionFor(ctx, s.ID, formID, reason)
}

// CancelInteractionFor dismisses a form on the given engine session.
func (s *Session) CancelInteractionFor(ctx context.Context, sessionID, formID, reason string) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session is closed")
	}
	if strings.TrimSpace(formID) == "" {
		return errors.New("missing interaction id")
	}
	if strings.TrimSpace(sessionID) == "" {
		sessionID = s.ID
	}
	return s.server.CancelForm(ctx, sessionID, formID, reason)
}

// ReplyPermissionRequest answers an engine-native permission.asked request.
// Allowed requests are answered with "once" and denials with "reject";
// persistent "always" grants are never issued from the TUI.
func (s *Session) ReplyPermissionRequest(ctx context.Context, sessionID, requestID string, allow bool) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session is closed")
	}
	if strings.TrimSpace(requestID) == "" {
		return errors.New("missing permission request id")
	}
	if strings.TrimSpace(sessionID) == "" {
		sessionID = s.ID
	}
	decision := "once"
	if !allow {
		decision = "reject"
	}
	return s.server.ReplyPermission(ctx, sessionID, requestID, decision)
}

// ReplyPermissionForm answers a permission form created by the workdir guard
// plugin.
func (s *Session) ReplyPermissionForm(ctx context.Context, sessionID, formID string, allow bool) error {
	value := "deny"
	if allow {
		value = "allow"
	}
	return s.ReplyInteractionFor(ctx, sessionID, formID, map[string]any{"decision": value})
}

// Snapshot returns a consistent view for the UI.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	imageCost, images := s.Runner.imageDelta(s.imageBase, s.imageCount)
	out := Snapshot{
		SessionID:      s.ID,
		Model:          registry.PublicName(s.model),
		Agent:          publicAgentMode(s.agent),
		Status:         s.status,
		Turns:          s.turns,
		Elapsed:        time.Since(s.Started),
		Budget:         s.budget,
		Cost:           s.spent,
		Usage:          s.usage,
		Images:         images,
		ImageCost:      imageCost,
		Workdir:        s.workdir,
		PermissionMode: normalizePermissionMode(s.permissionMode),
		Fallbacks:      append([]report.FallbackEvent(nil), s.fallbacks...),
		RateWaits:      s.rateWaits,
	}
	for _, m := range s.chain {
		out.Windows = append(out.Windows, ModelWindow{
			Model: registry.PublicName(m),
			Usage: s.Runner.Lim.Usage(registry.LimiterKey(m), s.Runner.Cfg.Run.OutputHeadroom),
		})
	}
	return out
}

// GatewayStats returns the proxy enforcement counters for the UI.
func (s *Session) GatewayStats(gw *gateway.Server) gateway.Stats {
	if gw == nil {
		return gateway.Stats{}
	}
	return gw.Stats()
}

// PrepareExit waits for an active turn to stop and requests native session
// compaction. It is a no-op for ephemeral sessions; callers close the session
// afterwards.
func (s *Session) PrepareExit(ctx context.Context) error {
	if s.ephemeral {
		return nil
	}
	s.mu.Lock()
	id := s.ID
	closed := s.closed
	status := s.status
	seq := s.terminalSeq
	s.mu.Unlock()
	if closed || id == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	busy := status == "streaming"
	if !busy {
		if state, err := s.server.SessionStatus(ctx, id); err == nil && state.Busy {
			busy = true
		}
	}
	if busy {
		_ = s.server.Interrupt(ctx, id)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if state, err := s.server.SessionStatus(ctx, id); err == nil && !state.Busy {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	s.mu.Lock()
	seq = s.terminalSeq
	s.mu.Unlock()
	if err := s.server.CompactSession(ctx, id); err != nil {
		return err
	}
	for {
		s.mu.Lock()
		done := s.terminalSeq > seq
		status := s.status
		s.mu.Unlock()
		if done {
			if status == "error" {
				return errors.New("engine compaction failed")
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// DeleteAndClose interrupts the turn, deletes the engine session and stops the
// engine server. It is used by /new, which replaces the active session without
// compacting it.
func (s *Session) DeleteAndClose() error {
	s.mu.Lock()
	id := s.ID
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if id != "" {
		_ = s.server.Interrupt(ctx, id)
		_ = s.server.DeleteSession(ctx, id)
	}
	cancel()
	return s.Close()
}

// Close interrupts the turn, removes the ephemeral session and stops the
// engine server.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	id := s.ID
	s.mu.Unlock()

	s.cancelActiveReview(context.Background(), "session closed")
	if s.evCancel != nil {
		s.evCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.server.Interrupt(ctx, id)
	if s.ephemeral && id != "" {
		_ = s.server.DeleteSession(ctx, id)
	}
	s.cancel()
	err := s.server.Close()
	s.wg.Wait()
	if s.cleanup != nil {
		s.cleanup()
	}
	return err
}

func (s *Session) setModel(ref string) {
	s.mu.Lock()
	s.model = ref
	s.mu.Unlock()
}

func (s *Session) setStatus(status string) {
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
}

func (s *Session) addFallback(from, to, reason, scope string) {
	s.mu.Lock()
	s.fallbacks = append(s.fallbacks, report.FallbackEvent{
		At: time.Now(), From: registry.PublicName(from), To: registry.PublicName(to),
		Reason: reason, Scope: scope,
	})
	s.mu.Unlock()
	s.emit(SessionEvent{Kind: EventNotice, Text: fmt.Sprintf("[fallback] %s → %s (%s)", registry.PublicName(from), registry.PublicName(to), reason)})
}

func (s *Session) emit(ev SessionEvent) {
	if ev.SessionID == "" {
		ev.SessionID = s.ID
	}
	select {
	case s.events <- ev:
	case <-s.ctx.Done():
	}
}

func (s *Session) consume(ctx context.Context, stream <-chan engineserver.Event, errc, ready <-chan error) {
	base := s.streamRetry
	if base <= 0 {
		base = streamReconnectMin
	}
	delay := base
	failures := 0
	for {
		readyErr := waitReady(ctx, ready)
		if ctx.Err() != nil {
			return
		}
		reason := readyErr
		if readyErr == nil {
			connectedAt := time.Now()
			received := false
			for ev := range stream {
				received = true
				s.handle(ev)
			}
			if ctx.Err() != nil {
				return
			}
			reason = streamEndError(errc)
			if received || time.Since(connectedAt) >= time.Second {
				failures = 0
				delay = base
			}
		}
		if reason == nil {
			reason = errors.New("connection closed")
		}
		failures++
		if failures > streamReconnectAttempts {
			s.failStream(reason)
			return
		}
		if failures == 1 {
			s.emit(SessionEvent{Kind: EventNotice, Text: "engine event stream lost (" + engine.Sanitize(reason.Error()) + "), reconnecting…"})
		}
		if waitCtx(ctx, delay) != nil {
			return
		}
		delay *= 2
		if delay > streamReconnectMax {
			delay = streamReconnectMax
		}
		statusCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		state, statusErr := s.server.SessionStatus(statusCtx, s.ID)
		cancel()
		if statusErr == nil {
			s.reconcileState(state)
		} else if s.server.Exited() {
			s.failStream(fmt.Errorf("%v: %v", reason, statusErr))
			return
		}
		stream, errc, ready = s.server.Events(ctx)
	}
}

func waitReady(ctx context.Context, ready <-chan error) error {
	if ready == nil {
		return nil
	}
	select {
	case err, ok := <-ready:
		if !ok {
			return errors.New("connection closed before ready")
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func streamEndError(errc <-chan error) error {
	if errc != nil {
		select {
		case err, ok := <-errc:
			if ok && err != nil {
				return err
			}
		default:
		}
	}
	return errors.New("connection closed")
}

func waitCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Session) completeTurn(status string, ev SessionEvent) bool {
	s.mu.Lock()
	if s.status != "streaming" {
		s.mu.Unlock()
		return false
	}
	s.status = status
	s.awaitingStart = false
	s.terminalSeq++
	s.mu.Unlock()
	if s.Runner != nil {
		s.RefreshUsage()
	}
	s.emit(ev)
	return true
}

func (s *Session) reconcileState(state engineserver.SessionState) {
	if state.Busy {
		return
	}
	s.mu.Lock()
	if s.status != "streaming" {
		s.mu.Unlock()
		return
	}
	started := s.turnStarted
	s.mu.Unlock()
	if state.Outcome == "" && state.IdleAt == 0 {
		return
	}
	if started > 0 && state.IdleAt > 0 && state.IdleAt < started {
		return
	}
	switch state.Outcome {
	case "interrupted":
		s.completeTurn("interrupted", SessionEvent{Kind: EventInterrupted})
	case "failed":
		s.completeTurn("error", SessionEvent{Kind: EventExecutionFailed, Err: "engine execution failed while the event stream was disconnected"})
	default:
		s.completeTurn("idle", SessionEvent{Kind: EventExecutionOK})
	}
}

func (s *Session) failStream(reason error) {
	msg := "engine event stream lost"
	if reason != nil {
		msg += ": " + engine.Sanitize(reason.Error())
	}
	s.mu.Lock()
	streaming := s.status == "streaming"
	if streaming {
		s.status = "error"
	}
	s.awaitingStart = false
	s.mu.Unlock()
	if streaming {
		s.emit(SessionEvent{Kind: EventExecutionFailed, Err: msg})
	} else {
		s.emit(SessionEvent{Kind: EventNotice, Text: msg})
	}
}

func (s *Session) handle(ev engineserver.Event) {
	s.mu.Lock()
	s.lastEvent = time.Now()
	s.mu.Unlock()
	var base struct {
		SessionID string `json:"sessionID"`
	}
	_ = json.Unmarshal(ev.Data, &base)
	subagent := base.SessionID != "" && base.SessionID != s.ID
	if ev.Type == "session.tool.input.ended" {
		s.rememberToolInput(base.SessionID, ev.Data)
		if subagent {
			return
		}
	}
	if subagent && ev.Type != "permission.asked" && ev.Type != "form.created" && ev.Type != "form.replied" && ev.Type != "form.cancelled" {
		// Subagent activity is reflected in the usage poll; keep the main
		// transcript focused. Permission and form requests must still reach
		// the UI for subagent sessions, otherwise they block.
		return
	}
	switch ev.Type {
	case "session.text.started":
		s.emit(SessionEvent{Kind: EventTextStart})
	case "session.text.delta":
		var d struct {
			Delta string `json:"delta"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventTextDelta, Text: d.Delta})
	case "session.text.ended":
		var d struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventTextEnd, Text: d.Text})
	case "session.reasoning.started":
		s.emit(SessionEvent{Kind: EventReasoningStart})
	case "session.reasoning.delta":
		var d struct {
			Delta string `json:"delta"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventReasoningDelta, Text: d.Delta})
	case "session.reasoning.ended":
		var d struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventReasoningEnd, Text: d.Text})
	case "session.tool.input.started":
		var d struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventToolStart, ToolID: d.ID, ToolName: d.Name})
	case "session.tool.input.ended":
		var d struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventToolInput, ToolID: d.ID, ToolInput: d.Text})
	case "session.tool.called":
		var d struct {
			ID    string          `json:"id"`
			Input json.RawMessage `json:"input"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventToolCall, ToolID: d.ID, ToolInput: compactJSON(d.Input)})
	case "session.tool.success":
		var d struct {
			ID      string `json:"id"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		var b strings.Builder
		for _, c := range d.Content {
			if c.Type == "text" {
				b.WriteString(c.Text)
			}
		}
		s.emit(SessionEvent{Kind: EventToolSuccess, ToolID: d.ID, Text: b.String(), ToolOK: true})
	case "session.tool.failed":
		var d struct {
			ID    string          `json:"id"`
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventToolFailed, ToolID: d.ID, Text: compactJSON(d.Error)})
	case "session.step.started":
		var d struct {
			Model struct {
				ProviderID string `json:"providerID"`
				ID         string `json:"id"`
			} `json:"model"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if d.Model.ProviderID != "" && d.Model.ID != "" {
			s.setModel(d.Model.ProviderID + "/" + d.Model.ID)
		}
		s.emit(SessionEvent{Kind: EventStepStarted, Model: registry.PublicName(s.currentModel())})
	case "session.step.ended":
		var d struct {
			Cost   float64 `json:"cost"`
			Tokens struct {
				Input     int `json:"input"`
				Output    int `json:"output"`
				Reasoning int `json:"reasoning"`
				Cache     struct {
					Read  int `json:"read"`
					Write int `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventStepEnded, Cost: d.Cost, Tokens: usage.Totals{
			Input: d.Tokens.Input, Output: d.Tokens.Output, Reasoning: d.Tokens.Reasoning,
			CacheRead: d.Tokens.Cache.Read, CacheWrite: d.Tokens.Cache.Write,
		}})
	case "session.usage.updated":
		var d struct {
			Cost   float64 `json:"cost"`
			Tokens struct {
				Input     int `json:"input"`
				Output    int `json:"output"`
				Reasoning int `json:"reasoning"`
				Cache     struct {
					Read  int `json:"read"`
					Write int `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.mu.Lock()
		if d.Cost > s.spent {
			s.spent = d.Cost
		}
		s.mu.Unlock()
		s.emit(SessionEvent{Kind: EventUsage, Cost: d.Cost, Tokens: usage.Totals{
			Input: d.Tokens.Input, Output: d.Tokens.Output, Reasoning: d.Tokens.Reasoning,
			CacheRead: d.Tokens.Cache.Read, CacheWrite: d.Tokens.Cache.Write,
		}})
	case "session.execution.started":
		s.mu.Lock()
		s.awaitingStart = false
		s.status = "streaming"
		s.mu.Unlock()
		s.emit(SessionEvent{Kind: EventExecutionStart})
	case "session.execution.succeeded":
		s.completeTurn("idle", SessionEvent{Kind: EventExecutionOK})
	case "session.execution.interrupted":
		s.completeTurn("interrupted", SessionEvent{Kind: EventInterrupted})
	case "session.execution.failed":
		var d struct {
			Error struct {
				Type         string `json:"type"`
				Message      string `json:"message"`
				Status       int    `json:"status"`
				RetryAfterMs int64  `json:"retryAfterMs"`
			} `json:"error"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		msg := strings.TrimSpace(d.Error.Message)
		if msg == "" {
			msg = "engine execution failed"
		}
		class := executionFailureClass(d.Error.Type, msg, d.Error.Status)
		s.mu.Lock()
		s.lastFailure = class
		s.mu.Unlock()
		if s.maybeFallback(class, d.Error.RetryAfterMs) {
			return
		}
		s.completeTurn("error", SessionEvent{Kind: EventExecutionFailed, Err: engine.Sanitize(msg), Text: d.Error.Type})
	case "session.idle":
		s.mu.Lock()
		awaitingStart := s.awaitingStart
		s.mu.Unlock()
		if awaitingStart {
			return
		}
		s.completeTurn("idle", SessionEvent{Kind: EventExecutionOK})
	case "permission.asked":
		var d struct {
			ID        string   `json:"id"`
			SessionID string   `json:"sessionID"`
			Action    string   `json:"action"`
			Resources []string `json:"resources"`
			Save      []string `json:"save"`
			Source    struct {
				Type      string `json:"type"`
				MessageID string `json:"messageID"`
				ID        string `json:"id"`
			} `json:"source"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		sid := d.SessionID
		if sid == "" {
			sid = s.ID
		}
		if d.ID == "" {
			break
		}
		if s.shouldAutoAllowPermission(sid, d.Source.MessageID, d.Source.ID, d.Action, d.Resources) {
			reqID := d.ID
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := s.server.ReplyPermission(ctx, sid, reqID, "once"); err != nil {
					s.emit(SessionEvent{Kind: EventNotice, Text: "auto-approve failed: " + engine.Sanitize(err.Error())})
				}
			}()
			break
		}
		s.emit(SessionEvent{Kind: EventInteraction, Interaction: &Interaction{
			ID:               d.ID,
			SessionID:        sid,
			Kind:             "permission",
			Title:            "Permission required",
			Action:           d.Action,
			Resources:        append([]string(nil), d.Resources...),
			Save:             append([]string(nil), d.Save...),
			EnginePermission: true,
		}})
	case "permission.replied":
		var d struct {
			RequestID string `json:"requestID"`
			ID        string `json:"id"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if d.RequestID == "" {
			d.RequestID = d.ID
		}
		if d.RequestID != "" {
			s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: d.RequestID})
		}
	case "form.created":
		s.handleFormCreated(ev.Data)
	case "form.replied":
		var d struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: d.ID})
	case "form.cancelled":
		var d struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		s.cancelReviewStateOnly(d.ID)
		s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: d.ID, Text: "cancelled"})
	case "session.compaction.started", "session.compaction.ended":
		s.emit(SessionEvent{Kind: EventNotice, Text: "context compaction " + strings.TrimPrefix(ev.Type, "session.compaction.")})
	case "session.compaction.failed":
		s.emit(SessionEvent{Kind: EventNotice, Text: "context compaction failed"})
	}
}

func toolInputKey(sessionID, messageID, toolID string) string {
	return sessionID + "|" + messageID + "|" + toolID
}

func (s *Session) rememberToolInput(sessionID string, raw json.RawMessage) {
	var d struct {
		SessionID          string `json:"sessionID"`
		AssistantMessageID string `json:"assistantMessageID"`
		ID                 string `json:"id"`
		Text               string `json:"text"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	if d.SessionID == "" {
		d.SessionID = sessionID
	}
	if d.SessionID == "" {
		d.SessionID = s.ID
	}
	if d.ID == "" {
		return
	}
	s.mu.Lock()
	if s.toolInputs == nil {
		s.toolInputs = map[string]string{}
	}
	if len(s.toolInputs) > 512 {
		s.toolInputs = map[string]string{}
	}
	s.toolInputs[toolInputKey(d.SessionID, d.AssistantMessageID, d.ID)] = d.Text
	s.mu.Unlock()
}

func (s *Session) shouldAutoAllowPermission(sid, messageID, toolID, action string, resources []string) bool {
	s.mu.Lock()
	mode := normalizePermissionMode(s.permissionMode)
	allow := s.allowlist
	workdir := s.workdir
	input, hasInput := s.toolInputs[toolInputKey(sid, messageID, toolID)]
	s.mu.Unlock()
	if mode == "open" {
		return true
	}
	switch action {
	case "shell":
		return false
	case "external_directory":
		if len(resources) == 0 {
			return false
		}
		allCovered := true
		for _, resource := range resources {
			if !allow.CoversResourcePattern(resource) {
				allCovered = false
				break
			}
		}
		if allCovered {
			return true
		}
		if hasInput {
			paths := extractInputPaths(input)
			if len(paths) > 0 {
				for _, raw := range paths {
					if !allow.AllowsInputPath(raw, workdir) {
						return false
					}
				}
				return true
			}
		}
		return false
	default:
		return false
	}
}

func metadataStrings(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v != "" {
			return []string{v}
		}
	}
	return nil
}

func (s *Session) handleFormCreated(raw json.RawMessage) {
	var d struct {
		Form struct {
			ID        string         `json:"id"`
			SessionID string         `json:"sessionID"`
			Title     string         `json:"title"`
			Metadata  map[string]any `json:"metadata"`
			Fields    []struct {
				Key         string `json:"key"`
				Title       string `json:"title"`
				Description string `json:"description"`
				Type        string `json:"type"`
				Custom      bool   `json:"custom"`
				Options     []struct {
					Value       string `json:"value"`
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"fields"`
		} `json:"form"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || d.Form.ID == "" {
		return
	}
	kind, _ := d.Form.Metadata["kind"].(string)
	if kind == "review_changes" {
		s.handleReviewFormCreated(d.Form.ID, d.Form.SessionID, d.Form.Metadata)
		return
	}
	if kind != "question" && kind != "confirm" && kind != "permission" {
		return
	}
	if len(d.Form.Fields) == 0 && kind != "permission" {
		return
	}
	var field struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Custom      bool   `json:"custom"`
		Options     []struct {
			Value       string `json:"value"`
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	}
	if len(d.Form.Fields) > 0 {
		field.Title = d.Form.Fields[0].Title
		field.Description = d.Form.Fields[0].Description
		field.Custom = d.Form.Fields[0].Custom
		for _, o := range d.Form.Fields[0].Options {
			field.Options = append(field.Options, struct {
				Value       string `json:"value"`
				Label       string `json:"label"`
				Description string `json:"description"`
			}{Value: o.Value, Label: o.Label, Description: o.Description})
		}
	}
	if kind == "permission" {
		action, _ := d.Form.Metadata["action"].(string)
		if action == "" {
			action = "external_directory"
		}
		interaction := &Interaction{
			ID:        d.Form.ID,
			SessionID: d.Form.SessionID,
			Kind:      "permission",
			Title:     "Permission required",
			Action:    action,
			Resources: metadataStrings(d.Form.Metadata["resources"]),
			Save:      metadataStrings(d.Form.Metadata["save"]),
		}
		s.emit(SessionEvent{Kind: EventInteraction, Interaction: interaction})
		return
	}
	interaction := &Interaction{
		ID:        d.Form.ID,
		SessionID: d.Form.SessionID,
		Kind:      kind,
		Title:     field.Title,
		Message:   field.Description,
	}
	if interaction.Title == "" {
		interaction.Title = d.Form.Title
	}
	if interaction.Message == "" {
		interaction.Message = d.Form.Title
	}
	if kind == "question" {
		for _, o := range field.Options {
			interaction.Options = append(interaction.Options, QuestionOption{
				Value:       o.Value,
				Label:       o.Label,
				Description: o.Description,
			})
		}
		interaction.AllowText = field.Custom
	}
	s.emit(SessionEvent{Kind: EventInteraction, Interaction: interaction})
}

func (s *Session) currentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func modelParts(ref string) (providerID, modelID string) {
	if i := strings.Index(ref, "/"); i > 0 {
		return ref[:i], ref[i+1:]
	}
	return ref, ref
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) == nil {
		return b.String()
	}
	return strings.TrimSpace(string(raw))
}

// watchBudget polls the session tree, keeps the usage snapshot fresh and
// interrupts at the budget ceiling.
func (s *Session) watchBudget(ctx context.Context) {
	interval := s.Cfg.Run.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcileIfSilent(ctx, interval)
			rep := s.collect()
			if rep == nil {
				continue
			}
			imageCost, _ := s.Runner.imageDelta(s.imageBase, s.imageCount)
			total := rep.Total.Cost + imageCost
			s.mu.Lock()
			s.usage = rep
			if total > s.spent {
				s.spent = total
			}
			over := s.budget > 0 && s.spent >= s.budget
			s.mu.Unlock()
			if over {
				ictx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = s.server.Interrupt(ictx, s.ID)
				cancel()
				s.setStatus("budget_exceeded")
				s.emit(SessionEvent{Kind: EventBudget,
					Text: fmt.Sprintf("budget of $%.2f reached", s.budget), Cost: s.spent})
				return
			}
		}
	}
}

func (s *Session) reconcileIfSilent(ctx context.Context, interval time.Duration) {
	s.mu.Lock()
	streaming := s.status == "streaming"
	silent := s.lastEvent.IsZero() || time.Since(s.lastEvent) >= interval
	s.mu.Unlock()
	if !streaming || !silent {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	state, err := s.server.SessionStatus(callCtx, s.ID)
	if err != nil {
		if s.server.Exited() {
			s.failStream(err)
		}
		return
	}
	s.reconcileState(state)
}

func (s *Session) collect() *usage.Report {
	rep := s.Runner.collectAll([]string{s.ID}, s.Started)
	if rep == nil {
		return nil
	}
	return rep
}

// RefreshUsage forces a usage poll (used by the UI snapshot tick).
func (s *Session) RefreshUsage() *usage.Report {
	rep := s.collect()
	if rep == nil {
		return nil
	}
	s.mu.Lock()
	s.usage = rep
	if rep.Total.Cost > s.spent {
		s.spent = rep.Total.Cost
	}
	s.mu.Unlock()
	return rep
}
