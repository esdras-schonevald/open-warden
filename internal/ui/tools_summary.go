package ui

import (
	"fmt"
	"strings"
	"time"
)

type toolCategory int

const (
	toolCommands toolCategory = iota
	toolReads
	toolEdits
	toolRequests
	toolOther
)

var toolCategoryOrder = []toolCategory{toolCommands, toolReads, toolEdits, toolRequests, toolOther}

type toolTally struct {
	Done  int
	Total int
}

type toolCallState struct {
	name    string
	counted bool
}

type turnTools struct {
	Started     time.Time
	TokensStart int
	Counts      map[toolCategory]toolTally
	Calls       map[string]*toolCallState
	Running     string
}

func newTurnTools(start time.Time, tokens int) *turnTools {
	return &turnTools{
		Started:     start,
		TokensStart: tokens,
		Counts:      map[toolCategory]toolTally{},
		Calls:       map[string]*toolCallState{},
	}
}

func (t *turnTools) start(id, name string) {
	if t == nil {
		return
	}
	if strings.TrimSpace(name) == "" {
		name = "tool"
	}
	if id != "" {
		call, ok := t.Calls[id]
		if ok {
			if call.counted {
				call.counted = false
			}
			call.name = name
		} else {
			t.Calls[id] = &toolCallState{name: name}
		}
	}
	t.Running = name
}

func (t *turnTools) finish(id, name string, ok bool) {
	if t == nil {
		return
	}
	if id != "" {
		if call, exists := t.Calls[id]; exists {
			if call.counted {
				return
			}
			call.counted = true
			if name == "" {
				name = call.name
			}
		} else {
			if name == "" {
				name = t.Running
			}
			t.Calls[id] = &toolCallState{name: name, counted: true}
		}
	} else if name == "" {
		name = t.Running
	}
	if strings.TrimSpace(name) == "" {
		name = "tool"
	}
	cat := classifyTool(name)
	tally := t.Counts[cat]
	tally.Total++
	if ok {
		tally.Done++
	}
	t.Counts[cat] = tally
	if t.Running == name {
		t.Running = ""
	}
}

func (t *turnTools) finishPending() {
	if t == nil {
		return
	}
	for _, call := range t.Calls {
		if call.counted {
			continue
		}
		call.counted = true
		cat := classifyTool(call.name)
		tally := t.Counts[cat]
		tally.Total++
		t.Counts[cat] = tally
	}
	t.Running = ""
}

func (t *turnTools) totalTools() int {
	if t == nil {
		return 0
	}
	total := 0
	for _, tally := range t.Counts {
		total += tally.Total
	}
	return total
}

func (t *turnTools) hasFailures() bool {
	if t == nil {
		return false
	}
	for _, tally := range t.Counts {
		if tally.Done < tally.Total {
			return true
		}
	}
	return false
}

func (t *turnTools) hasActivity() bool {
	if t == nil {
		return false
	}
	return t.Running != "" || len(t.Calls) > 0 || t.totalTools() > 0
}

func classifyTool(name string) toolCategory {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "execute", "shell", "bash", "terminal", "cmd", "command":
		return toolCommands
	case "read", "grep", "glob", "list", "ls", "find", "cat":
		return toolReads
	case "edit", "write", "patch", "apply_patch", "multiedit":
		return toolEdits
	case "webfetch", "websearch", "fetch", "http", "request":
		return toolRequests
	}
	switch {
	case strings.Contains(n, "browser"), strings.HasPrefix(n, "playwright"),
		strings.Contains(n, "web"), strings.Contains(n, "fetch"),
		strings.Contains(n, "http"), strings.Contains(n, "request"):
		return toolRequests
	case strings.Contains(n, "read"), strings.Contains(n, "grep"),
		strings.Contains(n, "glob"), strings.Contains(n, "list"),
		strings.Contains(n, "search"), strings.Contains(n, "find"):
		return toolReads
	case strings.Contains(n, "edit"), strings.Contains(n, "write"),
		strings.Contains(n, "patch"):
		return toolEdits
	case strings.Contains(n, "shell"), strings.Contains(n, "bash"),
		strings.Contains(n, "exec"), strings.Contains(n, "terminal"),
		strings.Contains(n, "command"):
		return toolCommands
	}
	return toolOther
}

func categoryLabel(cat toolCategory, total int) string {
	var singular, plural string
	switch cat {
	case toolCommands:
		singular, plural = "command", "commands"
	case toolReads:
		singular, plural = "read", "reads"
	case toolEdits:
		singular, plural = "edit", "edits"
	case toolRequests:
		singular, plural = "request", "requests"
	default:
		singular, plural = "other tool", "other tools"
	}
	if total == 1 {
		return singular
	}
	return plural
}

func formatTurnBody(t *turnTools, tokens int, duration time.Duration) string {
	parts := make([]string, 0, len(toolCategoryOrder)+2)
	for _, cat := range toolCategoryOrder {
		tally := t.Counts[cat]
		if tally.Total == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%d/%d %s", tally.Done, tally.Total, categoryLabel(cat, tally.Total)))
	}
	if tokens > 0 {
		noun := "tokens"
		if tokens == 1 {
			noun = "token"
		}
		parts = append(parts, formatTokens(tokens)+" "+noun)
	}
	parts = append(parts, formatTurnDuration(duration))
	return strings.Join(parts, " - ")
}

func formatTurnDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		s := strings.TrimSuffix(fmt.Sprintf("%.1f", d.Seconds()), ".0")
		return s + "s"
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	if secs == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func (m *Model) totalTokens() int {
	if m.snap.Usage == nil {
		return 0
	}
	t := m.snap.Usage.Total
	return t.Input + t.Output
}

func (m *Model) turnTokens() int {
	if m.turn == nil {
		return 0
	}
	n := m.totalTokens() - m.turn.TokensStart
	if n < 0 {
		return 0
	}
	return n
}

func (m *Model) beginTurn() {
	m.turn = newTurnTools(time.Now(), m.totalTokens())
	m.toolDetails = nil
	m.toolIdx = map[string]int{}
}

func (m *Model) resetTurn() {
	m.turn = nil
	m.toolDetails = nil
	m.toolIdx = map[string]int{}
}

func (m *Model) finishTurn(outcome string) {
	t := m.turn
	if t == nil {
		m.resetTurn()
		return
	}
	t.finishPending()
	if t.totalTools() > 0 {
		status := "ok"
		if outcome != "ok" {
			status = "error"
		} else if t.hasFailures() {
			status = "warn"
		}
		body := formatTurnBody(t, m.turnTokens(), time.Since(t.Started))
		m.messages = append(m.messages, message{role: roleToolSummary, toolStatus: status, text: body})
	}
	m.resetTurn()
}

func (m *Model) renderToolSummary(msg *message, width int) string {
	icon := styleOK.Render("✓")
	switch msg.toolStatus {
	case "warn":
		icon = styleTool.Render("⚠")
	case "error":
		icon = styleFail.Render("!")
	}
	return icon + " " + truncateOneLine(msg.text, max(1, width-2))
}

func (m *Model) renderLiveToolSummary(width int) string {
	if m.turn == nil || !m.turn.hasActivity() {
		return ""
	}
	head := "working"
	if m.turn.Running != "" {
		head += " · " + m.turn.Running
	}
	body := formatTurnBody(m.turn, m.turnTokens(), time.Since(m.turn.Started))
	line := head
	if body != "" {
		line += " - " + body
	}
	return styleTool.Render("⚙") + " " + truncateOneLine(line, max(1, width-2))
}
