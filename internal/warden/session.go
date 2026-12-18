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

// Interaction is a pending prompt from an interactive tool call: either a
// "question" with 2-3 options (plus an optional free-text answer) or a
// "confirm" request rendered as a confirm button.
type Interaction struct {
	ID        string
	Kind      string
	Title     string
	Message   string
	Options   []QuestionOption
	AllowText bool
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
	SessionID string
	Model     string
	Agent     string
	Status    string
	Turns     int
	Elapsed   time.Duration
	Budget    float64
	Cost      float64
	Usage     *usage.Report
	Images    int
	ImageCost float64
	Windows   []ModelWindow
	Fallbacks []report.FallbackEvent
	RateWaits int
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

	mu          sync.Mutex
	model       string
	agent       string
	status      string
	turns       int
	budget      float64
	spent       float64
	imageBase   float64
	imageCount  int
	usage       *usage.Report
	fallbacks   []report.FallbackEvent
	rateWaits   int
	lastPrompt  string
	lastInput   string
	lastMsgID   string
	attempt     int
	turnStarted int64
	lastEvent   time.Time
	streamRetry time.Duration
	closed      bool
	wg          sync.WaitGroup
}

// StartSession starts a private engine server and creates a session.
func (r *Runner) StartSession(parent context.Context, opts Options) (*Session, error) {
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
	workdir := firstNonEmpty(opts.Workdir, spec.Workdir, ".")
	env, cleanup, err := r.prepareEngineConfig(primary, workdir)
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
	id, err := srv.CreateSession(sctx, "open-warden")
	if err != nil {
		_ = srv.Close()
		cleanup()
		cancel()
		return nil, err
	}
	pid, mid := modelParts(registry.EngineRef(primary))
	if err := srv.SetModel(sctx, id, pid, mid); err != nil {
		_ = srv.DeleteSession(sctx, id)
		_ = srv.Close()
		cleanup()
		cancel()
		return nil, err
	}
	agent := normalizeAgentMode(opts.AgentMode)
	if agent == "plan" {
		if err := srv.SwitchAgent(sctx, id, agent); err != nil {
			_ = srv.DeleteSession(sctx, id)
			_ = srv.Close()
			cleanup()
			cancel()
			return nil, fmt.Errorf("select plan agent: %w", err)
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
		Runner:     r,
		Options:    opts,
		Cfg:        r.Cfg,
		ID:         id,
		Started:    time.Now(),
		server:     srv,
		cleanup:    cleanup,
		chain:      chain,
		ephemeral:  !opts.KeepSession,
		ctx:        sctx,
		cancel:     cancel,
		events:     make(chan SessionEvent, 256),
		model:      primary,
		agent:      agent,
		status:     "idle",
		budget:     budget,
		imageBase:  imageBase,
		imageCount: imageCount,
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
func (r *Runner) prepareEngineConfig(primary, workdir string) ([]string, func(), error) {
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
	})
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
	s.mu.Unlock()
	if err := s.server.Prompt(ctx, s.ID, prompt, msgID); err != nil {
		s.setStatus("error")
		return err
	}
	s.mu.Lock()
	s.lastPrompt = prompt
	s.lastInput = text
	s.lastMsgID = msgID
	s.attempt = 0
	s.turns++
	s.mu.Unlock()
	return nil
}

// Retry resends the last prompt on the next model in the chain. It reuses the
// original message id so the engine can deduplicate the admission.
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
	current := s.model
	s.attempt++
	attempt := s.attempt
	prompt, msgID := s.lastPrompt, s.lastMsgID
	s.mu.Unlock()

	next := s.nextModel(current)
	if next == "" || next == current {
		return errors.New("no other model available for retry")
	}
	if attempt > len(s.chain) {
		return errors.New("retry limit reached")
	}
	pid, mid := modelParts(registry.EngineRef(next))
	if err := s.server.SetModel(ctx, s.ID, pid, mid); err != nil {
		return err
	}
	s.setModel(next)
	s.addFallback(current, next, string(engine.ErrUnavailable), "main")
	s.mu.Lock()
	s.status = "streaming"
	s.turnStarted = time.Now().UnixMilli()
	s.mu.Unlock()
	if err := s.server.Prompt(ctx, s.ID, prompt, msgID); err != nil {
		s.setStatus("error")
		return err
	}
	return nil
}

func (s *Session) nextModel(current string) string {
	for i, m := range s.chain {
		if m == current {
			return s.chain[(i+1)%len(s.chain)]
		}
	}
	return ""
}

// Interrupt stops the current execution.
func (s *Session) Interrupt(ctx context.Context) error {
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

// ReplyInteraction answers a pending question or confirm prompt.
func (s *Session) ReplyInteraction(ctx context.Context, formID string, answer map[string]any) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session is closed")
	}
	if strings.TrimSpace(formID) == "" {
		return errors.New("missing interaction id")
	}
	return s.server.ReplyForm(ctx, s.ID, formID, answer)
}

// CancelInteraction dismisses a pending question or confirm prompt.
func (s *Session) CancelInteraction(ctx context.Context, formID, reason string) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session is closed")
	}
	if strings.TrimSpace(formID) == "" {
		return errors.New("missing interaction id")
	}
	return s.server.CancelForm(ctx, s.ID, formID, reason)
}

// Snapshot returns a consistent view for the UI.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	imageCost, images := s.Runner.imageDelta(s.imageBase, s.imageCount)
	out := Snapshot{
		SessionID: s.ID,
		Model:     registry.PublicName(s.model),
		Agent:     publicAgentMode(s.agent),
		Status:    s.status,
		Turns:     s.turns,
		Elapsed:   time.Since(s.Started),
		Budget:    s.budget,
		Cost:      s.spent,
		Usage:     s.usage,
		Images:    images,
		ImageCost: imageCost,
		Fallbacks: append([]report.FallbackEvent(nil), s.fallbacks...),
		RateWaits: s.rateWaits,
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
	if base.SessionID != "" && base.SessionID != s.ID && ev.Type != "permission.asked" {
		// Subagent activity is reflected in the usage poll; keep the main
		// transcript focused. Permission requests must still be answered for
		// subagent sessions, otherwise they block.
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
		s.setStatus("streaming")
		s.emit(SessionEvent{Kind: EventExecutionStart})
	case "session.execution.succeeded":
		s.completeTurn("idle", SessionEvent{Kind: EventExecutionOK})
	case "session.execution.interrupted":
		s.completeTurn("interrupted", SessionEvent{Kind: EventInterrupted})
	case "session.execution.failed":
		var d struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		msg := strings.TrimSpace(d.Error.Message)
		if msg == "" {
			msg = "engine execution failed"
		}
		s.completeTurn("error", SessionEvent{Kind: EventExecutionFailed, Err: engine.Sanitize(msg), Text: d.Error.Type})
	case "session.idle":
		s.completeTurn("idle", SessionEvent{Kind: EventExecutionOK})
	case "permission.asked":
		var d struct {
			ID        string   `json:"id"`
			SessionID string   `json:"sessionID"`
			Action    string   `json:"action"`
			Resources []string `json:"resources"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		sid := d.SessionID
		if sid == "" {
			sid = s.ID
		}
		if s.Cfg.Run.Auto() {
			reqID := d.ID
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := s.server.ReplyPermission(ctx, sid, reqID, "always"); err != nil {
					s.emit(SessionEvent{Kind: EventNotice, Text: "auto-approve failed: " + engine.Sanitize(err.Error())})
				}
			}()
			s.emit(SessionEvent{Kind: EventNotice, Text: "auto-approved " + d.Action})
		} else {
			s.emit(SessionEvent{Kind: EventNotice, Text: "permission requested: " + d.Action})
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
		s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: d.ID, Text: "cancelled"})
	case "session.compaction.started", "session.compaction.ended":
		s.emit(SessionEvent{Kind: EventNotice, Text: "context compaction " + strings.TrimPrefix(ev.Type, "session.compaction.")})
	}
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
	if d.Form.SessionID != "" && d.Form.SessionID != s.ID {
		return
	}
	kind, _ := d.Form.Metadata["kind"].(string)
	if kind != "question" && kind != "confirm" {
		return
	}
	if len(d.Form.Fields) == 0 {
		return
	}
	field := d.Form.Fields[0]
	interaction := &Interaction{
		ID:      d.Form.ID,
		Kind:    kind,
		Title:   field.Title,
		Message: field.Description,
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
