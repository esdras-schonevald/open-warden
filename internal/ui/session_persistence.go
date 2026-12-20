package ui

import (
	"errors"
	"strings"

	"github.com/esdras-schonevald/open-warden/internal/state"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func roleString(r role) string {
	switch r {
	case roleUser:
		return "user"
	case roleAssistant:
		return "assistant"
	case roleReasoning:
		return "reasoning"
	case roleTool:
		return "tool"
	case roleToolSummary:
		return "tool_summary"
	case roleCommand:
		return "command"
	case roleNotice:
		return "notice"
	case roleError:
		return "error"
	}
	return "notice"
}

func roleFromString(name string) role {
	switch name {
	case "user":
		return roleUser
	case "assistant":
		return roleAssistant
	case "reasoning":
		return roleReasoning
	case "tool":
		return roleTool
	case "tool_summary":
		return roleToolSummary
	case "command":
		return roleCommand
	case "notice":
		return roleNotice
	case "error":
		return roleError
	}
	return roleNotice
}

func transcriptFromMessages(messages []message) []state.TranscriptMessage {
	out := make([]state.TranscriptMessage, 0, len(messages))
	for _, msg := range messages {
		if msg.delivery == "queued" {
			continue
		}
		out = append(out, state.TranscriptMessage{
			Role:       roleString(msg.role),
			Text:       msg.text,
			Delivery:   msg.delivery,
			ToolID:     msg.toolID,
			ToolName:   msg.toolName,
			ToolInput:  msg.toolInput,
			ToolStatus: msg.toolStatus,
		})
	}
	return out
}

func messagesFromTranscript(entries []state.TranscriptMessage) []message {
	if len(entries) == 0 {
		return nil
	}
	out := make([]message, 0, len(entries))
	for _, entry := range entries {
		r := roleFromString(entry.Role)
		msg := message{
			role:       r,
			text:       entry.Text,
			delivery:   entry.Delivery,
			toolID:     entry.ToolID,
			toolName:   entry.ToolName,
			toolInput:  entry.ToolInput,
			toolStatus: entry.ToolStatus,
		}
		if r == roleAssistant {
			msg.complete = true
		}
		out = append(out, msg)
	}
	return out
}

func (m *Model) sessionConfig() state.SessionConfig {
	return state.SessionConfig{
		Model:          m.currentModel(),
		AgentMode:      m.agentModeName(),
		Budget:         m.baseBudget,
		PermissionMode: m.currentPermissionMode(),
	}
}

// reconcileStoredConfig applies persisted settings and explicit CLI overrides.
// It reports whether the stored config changed and must be written back.
func (m *Model) reconcileStoredConfig(st *state.SessionConfig) bool {
	changed := false
	if m.opts.ExplicitModel {
		model := strings.TrimSpace(m.opts.Warden.Model)
		if model == "" && m.opts.Cfg != nil {
			model = m.opts.Cfg.Model
		}
		if model != "" && st.Model != model {
			st.Model = model
			changed = true
		}
	}
	if st.Model != "" {
		m.opts.Warden.Model = st.Model
		if m.opts.Cfg != nil {
			m.opts.Cfg.Model = st.Model
		}
	}
	if m.opts.ExplicitBudget {
		if st.Budget != m.opts.Warden.Budget {
			st.Budget = m.opts.Warden.Budget
			changed = true
		}
		m.baseBudget = st.Budget
		if m.opts.Cfg != nil {
			m.opts.Cfg.Budget = st.Budget
		}
	} else {
		m.baseBudget = st.Budget
		m.opts.Warden.Budget = st.Budget
		if m.opts.Cfg != nil {
			m.opts.Cfg.Budget = st.Budget
		}
	}
	if m.opts.ExplicitPermissions {
		mode := warden.NormalizePermissionMode(m.opts.Warden.PermissionMode)
		if m.opts.Cfg != nil && strings.TrimSpace(m.opts.Cfg.Permissions.Mode) != "" {
			mode = warden.NormalizePermissionMode(m.opts.Cfg.Permissions.Mode)
		}
		if st.PermissionMode != mode {
			st.PermissionMode = mode
			changed = true
		}
	}
	if st.PermissionMode != "" {
		mode := warden.NormalizePermissionMode(st.PermissionMode)
		m.permissionMode = mode
		m.opts.Warden.PermissionMode = mode
		if m.opts.Cfg != nil {
			m.opts.Cfg.Permissions.Mode = mode
		}
	}
	if st.AgentMode != "" {
		if strings.EqualFold(st.AgentMode, "plan") {
			m.agentMode = "plan"
		} else {
			m.agentMode = "agent"
		}
		m.opts.Warden.AgentMode = m.agentMode
	}
	return changed
}

func (m *Model) persistSession() {
	if m.store == nil || !m.persistent || m.session == nil {
		return
	}
	rec := &state.SessionRecord{
		EngineSessionID: m.session.ID,
		Config:          m.sessionConfig(),
		Transcript:      transcriptFromMessages(m.messages),
	}
	if err := m.store.Save(rec); err != nil {
		m.dbg("session save: %v", err)
	}
}

func (m *Model) bootstrapPersistence() error {
	if m.opts.Ephemeral || m.opts.Cfg == nil || m.opts.Runner == nil {
		if m.opts.Ephemeral {
			m.opts.Warden.Ephemeral = true
		}
		return nil
	}
	workdir, err := m.opts.Runner.SessionWorkdir(m.opts.Warden)
	if err != nil {
		return err
	}
	m.opts.Warden.Workdir = workdir
	m.snap.Workdir = workdir
	store := state.NewSessionStore(m.opts.Cfg.StateFile, workdir)
	locked, err := store.Lock()
	if err != nil {
		return err
	}
	if !locked {
		m.opts.Warden.Ephemeral = true
		m.addNotice("session is already open in another TUI; running an ephemeral isolated session")
		return nil
	}
	m.store = store
	m.persistent = true
	rec, found, err := store.Load()
	if err != nil {
		m.addNotice("saved session record is unreadable; starting a new session")
		_ = store.Remove()
		return nil
	}
	if !found {
		return nil
	}
	m.messages = messagesFromTranscript(rec.Transcript)
	m.assistantIdx, m.reasoningIdx = -1, -1
	changed := m.reconcileStoredConfig(&rec.Config)
	if changed {
		rec.Config = m.sessionConfig()
		if err := store.Save(rec); err != nil {
			m.dbg("session config save: %v", err)
		}
	}
	if rec.EngineSessionID == "" {
		_ = store.Remove()
		return nil
	}
	sess, err := m.opts.Runner.ResumeSession(m.opts.Context, m.opts.Warden, rec.EngineSessionID)
	if errors.Is(err, warden.ErrSessionNotFound) {
		m.messages = nil
		m.assistantIdx, m.reasoningIdx = -1, -1
		_ = store.Remove()
		m.addNotice("saved session is no longer available in the engine; starting a new session")
		return nil
	}
	if err != nil {
		_ = store.Unlock()
		m.store = nil
		m.persistent = false
		return err
	}
	m.session = sess
	m.refresh()
	m.streaming = false
	m.status = "idle"
	m.addNotice("resumed session " + shortID(sess.ID))
	return nil
}

func (m *Model) releasePersistence() {
	if m.store != nil {
		_ = m.store.Unlock()
		m.store = nil
	}
	m.persistent = false
}
