package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/esdras-schonevald/open-warden/internal/warden"
)

var (
	styleOption  = lipgloss.NewStyle().Background(lipgloss.Color("238")).Foreground(lipgloss.Color("255")).Bold(true)
	styleConfirm = lipgloss.NewStyle().Background(lipgloss.Color("34")).Foreground(lipgloss.Color("255")).Bold(true).Padding(0, 2)
	styleDeny    = lipgloss.NewStyle().Background(lipgloss.Color("160")).Foreground(lipgloss.Color("255")).Bold(true).Padding(0, 2)
)

func (m *Model) clearInteraction() {
	if m.interaction == nil {
		return
	}
	m.interaction = nil
	m.interactionClickRows = nil
	m.resetReviewUI()
	m.ta.Reset()
	m.ta.SetHeight(inputMin)
	m.ta.Focus()
	m.resize()
}

func (m *Model) showNextInteraction() {
	if m.interaction != nil || len(m.interactionQueue) == 0 {
		return
	}
	next := m.interactionQueue[0]
	m.interactionQueue = m.interactionQueue[1:]
	m.showInteraction(next)
}

func (m *Model) removeQueuedInteraction(id string) {
	if id == "" {
		return
	}
	out := m.interactionQueue[:0]
	for _, inter := range m.interactionQueue {
		if inter != nil && inter.ID != id {
			out = append(out, inter)
		}
	}
	m.interactionQueue = out
}

func (m *Model) showInteraction(inter *warden.Interaction) {
	if inter == nil {
		m.clearInteraction()
		return
	}
	m.interaction = inter
	m.interactionClickRows = nil
	m.resetReviewUI()
	if inter.Kind == "review_changes" {
		m.reviewPendingForm = ""
	}
	m.ta.Reset()
	if inter.Kind == "question" && inter.AllowText {
		m.ta.SetHeight(1)
		m.ta.Focus()
	} else {
		m.ta.SetHeight(1)
		m.ta.Blur()
	}
	m.resize()
	m.render()
}

func (m *Model) inputContentHeight() int {
	if m.interaction != nil {
		lines, _ := m.interactionPanelLines()
		return len(lines)
	}
	return m.ta.Height()
}

func (m *Model) interactionPanelWidth() int {
	return max(20, m.width-4)
}

func (m *Model) interactionPanelLines() ([]string, []string) {
	inter := m.interaction
	if inter == nil {
		return nil, nil
	}
	width := m.interactionPanelWidth()
	var lines []string
	var actions []string
	add := func(line, action string) {
		lines = append(lines, line)
		actions = append(actions, action)
	}
	if inter.Kind == "review_changes" {
		return nil, nil
	}
	if inter.Kind == "permission" {
		title := strings.TrimSpace(inter.Title)
		if title == "" {
			title = "Permission required"
		}
		add(styleAccent.Render("⚠ "+title), "")
		if strings.TrimSpace(inter.Action) != "" {
			add("  action: "+truncateOneLine(inter.Action, max(1, width-14)), "")
		}
		resources := inter.Resources
		if len(resources) == 0 {
			resources = inter.Save
		}
		for _, resource := range resources {
			add("  "+styleDim.Render("path: ")+truncateOneLine(resource, max(1, width-12)), "")
		}
		add("", "")
		add("  "+styleConfirm.Render("✓ Confirm (Enter)"), "permission_allow")
		add("  "+styleDeny.Render("✗ Deny (Esc)"), "permission_deny")
		return lines, actions
	}
	if inter.Kind == "confirm" {
		title := strings.TrimSpace(inter.Title)
		if title == "" {
			title = "Confirmation"
		}
		add(styleAccent.Render("✓ "+title), "")
		for _, line := range strings.Split(wrapText(inter.Message, width-4), "\n") {
			add("  "+line, "")
		}
		add("", "")
		add("  "+styleConfirm.Render("✓ Confirm (Enter)"), "confirm")
		return lines, actions
	}
	title := strings.TrimSpace(inter.Title)
	if title == "" {
		title = "Question"
	}
	add(styleAccent.Render("? "+title), "")
	if strings.TrimSpace(inter.Message) != "" {
		for _, line := range strings.Split(wrapText(inter.Message, width-4), "\n") {
			add("  "+line, "")
		}
	}
	add("", "")
	for i, opt := range inter.Options {
		label := strings.TrimSpace(opt.Label)
		if label == "" {
			label = opt.Value
		}
		text := fmt.Sprintf(" %d) %s", i+1, label)
		if strings.TrimSpace(opt.Description) != "" {
			text += " — " + strings.TrimSpace(opt.Description)
		}
		add("  "+styleOption.Render(truncateOneLine(text, width-4)), fmt.Sprintf("option:%d", i))
	}
	if inter.AllowText {
		add("", "")
		add(styleDim.Render("  or type your own answer:"), "")
		view := strings.TrimRight(m.ta.View(), "\n")
		for _, line := range strings.Split(view, "\n") {
			add("  "+line, "")
		}
	}
	return lines, actions
}

func (m *Model) renderInteractionPanel() string {
	lines, actions := m.interactionPanelLines()
	m.interactionClickRows = map[int]string{}
	baseY := m.interactionBaseY
	if baseY == 0 {
		baseY = m.vp.Height + 3 // header + body + input status + top border
	}
	for i, action := range actions {
		if action != "" {
			m.interactionClickRows[baseY+i] = action
		}
	}
	box := styleBorder.BorderForeground(lipgloss.Color("99")).Width(max(20, m.width-2))
	return box.Render(strings.Join(lines, "\n"))
}

func (m *Model) handleInteractionClick(x, y int) (tea.Cmd, bool) {
	if m.interaction == nil || x < 0 || x >= m.width {
		return nil, false
	}
	action := m.interactionClickRows[y]
	if action == "" {
		return nil, false
	}
	switch {
	case action == "permission_allow":
		return m.answerPermission(true), true
	case action == "permission_deny":
		return m.answerPermission(false), true
	case action == "confirm":
		return m.confirmInteraction(), true
	case action == "review_commit":
		return m.startReviewCommit(), true
	case strings.HasPrefix(action, "option:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(action, "option:"))
		if err != nil || idx < 0 || idx >= len(m.interaction.Options) {
			return nil, false
		}
		return m.answerInteractionOption(idx), true
	}
	return nil, false
}

func (m *Model) answerInteractionOption(idx int) tea.Cmd {
	if m.interaction == nil || m.interaction.Kind != "question" {
		return nil
	}
	if idx < 0 || idx >= len(m.interaction.Options) {
		return nil
	}
	value := m.interaction.Options[idx].Value
	if value == "" {
		value = m.interaction.Options[idx].Label
	}
	return m.sendInteractionAnswer("q0", value)
}

func (m *Model) confirmInteraction() tea.Cmd {
	if m.interaction == nil || m.interaction.Kind != "confirm" {
		return nil
	}
	return m.sendInteractionAnswer("confirm", "confirm")
}

func (m *Model) submitInteraction() tea.Cmd {
	if m.interaction == nil {
		return nil
	}
	if m.interaction.Kind == "permission" {
		return nil
	}
	if m.interaction.Kind == "confirm" {
		return m.confirmInteraction()
	}
	if !m.interaction.AllowText {
		return nil
	}
	text := strings.TrimSpace(m.ta.Value())
	if text == "" {
		return nil
	}
	if text == "/cancel" {
		return m.cancelInteraction()
	}
	return m.sendInteractionAnswer("q0", text)
}

func (m *Model) sendInteractionAnswer(key, value string) tea.Cmd {
	inter := m.interaction
	if inter == nil {
		return nil
	}
	sess := m.session
	ctx := m.opts.Context
	m.clearInteraction()
	m.showNextInteraction()
	if sess == nil {
		m.addError("interaction answered without an active session")
		return nil
	}
	return func() tea.Msg {
		err := sess.ReplyInteractionFor(ctx, inter.SessionID, inter.ID, map[string]any{key: value})
		if err != nil {
			return commandDoneMsg{err: fmt.Errorf("send answer: %w", err)}
		}
		return commandDoneMsg{}
	}
}

func (m *Model) answerPermission(allow bool) tea.Cmd {
	if m.interaction == nil || m.interaction.Kind != "permission" {
		return nil
	}
	inter := m.interaction
	sess := m.session
	ctx := m.opts.Context
	m.clearInteraction()
	m.showNextInteraction()
	if sess == nil {
		m.addError("permission answered without an active session")
		return nil
	}
	return func() tea.Msg {
		var err error
		if inter.EnginePermission {
			err = sess.ReplyPermissionRequest(ctx, inter.SessionID, inter.ID, allow)
		} else {
			err = sess.ReplyPermissionForm(ctx, inter.SessionID, inter.ID, allow)
		}
		if err != nil {
			return commandDoneMsg{err: fmt.Errorf("send permission: %w", err)}
		}
		return commandDoneMsg{}
	}
}

func (m *Model) cancelInteraction() tea.Cmd {
	if m.interaction == nil {
		m.addNotice("no pending question")
		return nil
	}
	if m.interaction.Kind == "permission" {
		return m.answerPermission(false)
	}
	inter := m.interaction
	sess := m.session
	ctx := m.opts.Context
	m.clearInteraction()
	m.showNextInteraction()
	if sess == nil {
		return nil
	}
	return func() tea.Msg {
		err := sess.CancelInteractionFor(ctx, inter.SessionID, inter.ID, "cancelled by user")
		if err != nil {
			return commandDoneMsg{err: fmt.Errorf("cancel interaction: %w", err)}
		}
		return commandDoneMsg{text: "question cancelled"}
	}
}
