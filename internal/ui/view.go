package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/registry"
	"github.com/esdras-schonevald/open-warden/internal/usage"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

var (
	styleHeader  = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("252"))
	styleDim     = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	styleFaint   = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	styleUser    = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	styleQueued  = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleCommand = lipgloss.NewStyle().Background(lipgloss.Color("237")).Foreground(lipgloss.Color("153")).Bold(true)
	styleWarden  = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	styleReason  = lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Italic(true)
	styleTool    = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	styleOK      = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	styleFail    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleErr     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleNotice  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	styleAccent  = lipgloss.NewStyle().Foreground(lipgloss.Color("99")).Bold(true)
	styleSide    = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))
	styleSideKey = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleBorder  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("238"))
	styleLogo    = lipgloss.NewStyle().Foreground(lipgloss.Color("99"))
	styleSidebar = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).BorderForeground(lipgloss.Color("238")).Padding(0, 1)
)

const (
	sidebarWidth = 30
	minSidebar   = 80
	inputMin     = 5
	inputMax     = 10
)

var logoLarge = []string{
	"█████ █████ █████ █   █   █   █  ███  ████  ████  █████ █   █",
	"█   █ █   █ █     ██  █   █   █ █   █ █   █ █   █ █     ██  █",
	"█   █ █████ ████  █ █ █   █ █ █ █████ ████  █   █ ████  █ █ █",
	"█   █ █     █     █  ██   ██ ██ █   █ █  █  █   █ █     █  ██",
	"█████ █     █████ █   █   █   █ █   █ █   █ ████  █████ █   █",
}

func (m *Model) economyMode() string {
	if m.opts.Cfg == nil || strings.TrimSpace(m.opts.Cfg.Economy.Mode) == "" {
		return "off"
	}
	return m.opts.Cfg.Economy.Mode
}

func (m *Model) compactionMode() string {
	if m.opts.Cfg == nil || strings.TrimSpace(m.opts.Cfg.Economy.InputCompaction) == "" {
		return "default"
	}
	return m.opts.Cfg.Economy.InputCompaction
}

func (m *Model) modeLabel() string {
	return strings.ToUpper(m.agentModeName())
}

func (m *Model) detailsLabel() string {
	if m.details {
		return "expanded"
	}
	return "collapsed"
}

func (m *Model) agentModeName() string {
	if m.agentMode == "plan" || (m.agentMode == "" && m.snap.Agent == "plan") {
		return "plan"
	}
	return "agent"
}

func (m *Model) resize() {
	if !m.ready {
		return
	}
	m.ta.SetWidth(max(20, m.width-4))
	if m.ta.Height() == 0 {
		m.ta.SetHeight(inputMin)
	}
	side := 0
	if m.showSidebar && m.width >= minSidebar && len(m.messages) > 0 {
		side = sidebarWidth
	}
	bodyWidth := max(20, m.width-side)
	inputH := m.inputContentHeight()
	bodyHeight := max(3, m.height-1-inputH-4)
	m.vp.Width = bodyWidth
	m.vp.Height = bodyHeight
	m.render()
}

func (m *Model) resizeInput() {
	lines := strings.Count(m.ta.Value(), "\n") + 1
	h := inputMin
	if lines+1 > h {
		h = lines + 1
	}
	if h > inputMax {
		h = inputMax
	}
	if h != m.ta.Height() {
		m.ta.SetHeight(h)
	}
	m.resize()
}

func (m *Model) render() {
	if !m.ready {
		return
	}
	if len(m.messages) == 0 {
		m.vp.SetContent("")
		return
	}
	m.vp.SetContent(m.transcriptContent(m.vp.Width - 2))
	if m.follow {
		m.vp.GotoBottom()
	} else {
		// Keep the visible top line stable when the window resizes and the
		// transcript is reflowed. SetYOffset also clamps stale offsets.
		m.vp.SetYOffset(m.vp.YOffset)
		if m.vp.AtBottom() {
			m.follow = true
		}
	}
}

func (m *Model) View() string {
	if !m.ready {
		return "starting open-warden…"
	}
	if m.width < 60 || m.height < 15 {
		return lipgloss.Place(max(1, m.width), max(1, m.height),
			lipgloss.Center, lipgloss.Center, "terminal too small (minimum 60x15)")
	}
	if m.reviewActive() {
		return m.reviewView()
	}
	header := m.headerView()
	body := m.bodyView()
	m.interactionBaseY = 0
	if m.interaction != nil {
		m.interactionBaseY = lineCount(header) + lineCount(body) + lineCount(m.inputStatus()) + 1
	}
	input := m.inputView()
	footer := m.footerView()
	return lipgloss.JoinVertical(lipgloss.Left, header, body, input, footer)
}

func (m *Model) bodyView() string {
	side := 0
	if m.showSidebar && m.width >= minSidebar && len(m.messages) > 0 {
		side = sidebarWidth
	}
	mainWidth := m.width
	if side > 0 {
		mainWidth -= side
	}
	height := m.vp.Height
	var main string
	if len(m.messages) == 0 {
		main = m.splashView(mainWidth, height)
	} else {
		main = m.vp.View()
	}
	if side == 0 {
		return padToHeight(main, height)
	}
	// The consumption panel can be taller than the viewport on short
	// terminals. Clip it so the body never grows past its allocated rows and
	// pushes the newest transcript lines off screen.
	sbar := padToHeight(m.sidebarView(height), height)
	return lipgloss.JoinHorizontal(lipgloss.Top, padToHeight(main, height), sbar)
}

func (m *Model) headerView() string {
	model := m.currentModel()
	economy := m.economyMode()
	workdir := m.currentWorkdir()
	left := fmt.Sprintf(" open warden v%s ", m.opts.Version)
	if m.updateInfo.Available {
		left = fmt.Sprintf(" open warden v%s ↑%s ", m.opts.Version, m.updateInfo.Latest)
	}
	parts := []string{model, m.modeLabel(), "PERMS " + strings.ToUpper(m.currentPermissionMode()), "economy " + economy}
	if cm := m.opts.Cfg.Economy.CodeMode; cm != "" && cm != "off" {
		parts = append(parts, "codemode "+cm)
	}
	parts = append(parts, workdir)
	status := m.status
	if status == "" {
		status = "idle"
	}
	dot := "○"
	switch status {
	case "streaming", "starting", "thinking", "interrupting":
		dot = "●"
	case "error", "budget_exceeded":
		dot = "●"
	}
	right := fmt.Sprintf("%s %s  $%.4f/$%.2f ", dot, status, m.cost(), m.budget())
	// Render the header at exactly the terminal width and truncate the left
	// side so the status/cost block stays visible.
	content := max(1, m.width)
	line := left + strings.Join(parts, " · ")
	if avail := content - runewidth.StringWidth(right) - 1; avail > 0 && runewidth.StringWidth(line) > avail {
		line = truncateOneLine(line, avail)
	}
	pad := content - runewidth.StringWidth(line) - runewidth.StringWidth(right)
	if pad < 1 {
		pad = 1
	}
	return styleHeader.Width(m.width).Render(line + strings.Repeat(" ", pad) + right)
}

func (m *Model) cost() float64 {
	if m.snap.Cost > 0 {
		return m.snap.Cost
	}
	if m.snap.Usage != nil {
		return m.snap.Usage.Total.Cost
	}
	return 0
}

func (m *Model) splashView(width, height int) string {
	var b strings.Builder
	if m.opts.Logo && width >= 66 {
		for _, line := range logoLarge {
			b.WriteString(styleLogo.Render(line))
			b.WriteByte('\n')
		}
	} else {
		b.WriteString(styleLogo.Render("O P E N   W A R D E N"))
		b.WriteByte('\n')
	}
	b.WriteString("\n")
	b.WriteString(styleAccent.Render(fmt.Sprintf("open-warden v%s", m.opts.Version)))
	b.WriteString("\n\n")
	workdir := m.currentWorkdir()
	entry := fmt.Sprintf("%s · %s · economy %s · %s", m.currentModel(), m.agentModeName(), m.economyMode(), workdir)
	if cm := m.opts.Cfg.Economy.CodeMode; cm != "" && cm != "off" {
		entry = fmt.Sprintf("%s · %s · economy %s · codemode %s · %s", m.currentModel(), m.agentModeName(), m.economyMode(), cm, workdir)
	}
	b.WriteString(styleDim.Render(entry))
	b.WriteString("\n\n")
	b.WriteString(styleNotice.Render("Type a task. Enter sends · Ctrl+J/Alt+Enter newline · Shift+Tab plan/agent · Esc interrupts."))
	if m.starting {
		b.WriteString("\n")
		b.WriteString(styleTool.Render("starting engine…"))
	}
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, b.String())
}

func (m *Model) inputView() string {
	status := m.inputStatus()
	if m.interaction != nil {
		return lipgloss.JoinVertical(lipgloss.Left, status, m.renderInteractionPanel())
	}
	m.interactionClickRows = nil
	style := styleBorder
	if m.streaming || m.starting {
		style = style.BorderForeground(lipgloss.Color("214"))
	}
	view := strings.TrimRight(m.ta.View(), "\n")
	box := style.Width(max(20, m.width-2)).Render(view)
	return lipgloss.JoinVertical(lipgloss.Left, status, box)
}

func (m *Model) inputStatus() string {
	if m.interaction != nil {
		label := "question · click an option, press 1-3, or type your answer · enter sends · esc interrupts"
		switch {
		case m.interaction.Kind == "permission":
			label = "permission · Enter confirms · Esc denies · or click Confirm/Deny"
			if n := len(m.interactionQueue); n > 0 {
				label += fmt.Sprintf(" · %d queued", n)
			}
		case m.interaction.Kind == "confirm":
			label = "confirm · Enter confirms · or click Confirm · esc interrupts"
		case m.interaction.Kind == "review_changes":
			label = "review · Enter or click Commit commits · esc interrupts"
		case !m.interaction.AllowText:
			label = "question · click an option or press 1-3 · esc interrupts"
		}
		return " " + styleAccent.Render(truncateOneLine(label, max(1, m.width-1)))
	}
	var text string
	switch {
	case m.starting:
		text = "starting engine…"
	case m.streaming:
		text = "streaming · esc to interrupt"
	case m.status == "error":
		text = "error · ctrl+r retries on the next model"
	case m.status == "budget_exceeded":
		text = "budget reached · /budget to raise it"
	case m.status == "interrupted":
		text = "interrupted · enter sends a new turn"
	default:
		text = "ready · enter sends · ctrl+j/alt+enter newline · shift+tab plan/agent"
	}
	if m.agentModeName() == "plan" {
		text = "plan mode · edits denied · shift+tab agent · " + text
	}
	if m.lastStep != "" && m.streaming {
		text += " · " + m.lastStep
	}
	if n := len(m.queue); n > 0 {
		text += " · " + queueStatusText(n)
	}
	if !m.follow {
		below := m.vp.TotalLineCount() - (m.vp.YOffset + m.vp.Height)
		if below < 0 {
			below = 0
		}
		label := "↓ jump to latest · End/click"
		if below > 0 {
			label = fmt.Sprintf("↓ jump to latest · %d line(s) below · End/click", below)
		}
		return " " + styleAccent.Render(truncateOneLine(label, max(1, m.width-1)))
	}
	return " " + styleDim.Render(truncateOneLine(text, max(1, m.width-1)))
}

func (m *Model) footerView() string {
	hints := "pgup/pgdn · ctrl+u/d scroll · shift+up/down · home/end · ctrl+o details · ctrl+g perms · f2 copy · shift+tab mode · /help · ctrl+c quit"
	if m.copyMode {
		hints = "copy mode · drag to select · f2 restore mouse · /help · ctrl+c quit"
	}
	if m.canRetry {
		hints = "ctrl+r retry · " + hints
	}
	if !m.follow {
		hints = "↓ latest: end/click · " + hints
	}
	if m.width > 0 && runewidth.StringWidth(hints) > m.width {
		hints = "pgup/pgdn · ctrl+o details · ctrl+g perms · f2 copy · /help · ctrl+c quit"
		if m.copyMode {
			hints = "copy mode · drag to select · f2 mouse · ctrl+c quit"
		}
		if !m.follow {
			hints = "↓ latest: end/click · " + hints
		}
	}
	return styleFaint.Render(" " + truncateOneLine(hints, max(1, m.width-1)))
}

func (m *Model) transcriptContent(width int) string {
	var b strings.Builder
	first := true
	add := func(rendered string) {
		if rendered == "" {
			return
		}
		if !first {
			b.WriteString("\n")
		}
		b.WriteString(rendered)
		first = false
	}
	for i := range m.messages {
		add(m.renderMessage(&m.messages[i], width))
	}
	if m.details {
		for i := range m.toolDetails {
			add(m.renderMessage(&m.toolDetails[i], width))
		}
	}
	add(m.renderLiveToolSummary(width))
	return b.String()
}

func (m *Model) renderMessage(msg *message, width int) string {
	switch msg.role {
	case roleUser:
		if msg.delivery == "queued" {
			return styleQueued.Render("│ you · queued") + "\n" +
				styleQueued.Render(indent(wrapText(msg.text, max(1, width-4)), "│ "))
		}
		return styleUser.Render("▌ you") + "\n" + indent(wrapText(msg.text, width-2), "  ")
	case roleAssistant:
		if strings.TrimSpace(msg.text) == "" {
			return ""
		}
		if msg.complete {
			if msg.rendered != "" && msg.renderedWidth == width {
				return styleWarden.Render("warden") + "\n" + msg.rendered
			}
			msg.rendered = m.renderMarkdown(msg.text, width)
			msg.renderedWidth = width
			return styleWarden.Render("warden") + "\n" + msg.rendered
		}
		return styleWarden.Render("warden") + "\n" + wrapText(msg.text, width)
	case roleReasoning:
		if !m.details || strings.TrimSpace(msg.text) == "" {
			return ""
		}
		return styleReason.Render("✻ thinking") + "\n" + styleReason.Render(indent(wrapText(msg.text, width-2), "  "))
	case roleTool:
		if !m.details {
			return ""
		}
		status := styleTool.Render(msg.toolStatus)
		switch msg.toolStatus {
		case "ok":
			status = styleOK.Render("ok")
		case "failed":
			status = styleFail.Render("failed")
		}
		head := fmt.Sprintf("⚙ %s  %s", msg.toolName, status)
		input := truncateOneLine(msg.toolInput, width-4)
		if input != "" {
			head += "  " + styleDim.Render(input)
		}
		out := head
		if strings.TrimSpace(msg.text) != "" {
			lines := strings.Split(strings.TrimRight(msg.text, "\n"), "\n")
			max := 6
			for _, line := range lines {
				if max == 0 {
					break
				}
				out += "\n" + styleDim.Render("  │ "+truncateOneLine(line, width-4))
				max--
			}
			if len(lines) > 6 {
				out += "\n" + styleDim.Render(fmt.Sprintf("  │ … +%d lines", len(lines)-6))
			}
		}
		return out
	case roleToolSummary:
		return m.renderToolSummary(msg, width)
	case roleCommand:
		line := truncateOneLine("⌘ "+msg.text, max(1, width-2))
		return styleCommand.Width(max(1, width)).Render(" " + line)
	case roleError:
		return styleErr.Render("! " + wrapText(msg.text, width-2))
	case roleNotice:
		return styleNotice.Render("· " + wrapText(msg.text, width-2))
	}
	return ""
}

func (m *Model) sidebarView(height int) string {
	var b strings.Builder
	contentWidth := sidebarWidth - 3 // minus border and horizontal padding
	line := func(k, v string) {
		// Labels carry their own tab stops (trailing spaces). Do not use
		// truncateOneLine here: its TrimSpace would drop the padding and the
		// leading indent, gluing values to labels.
		k = truncateLabel(k, contentWidth)
		avail := contentWidth - runewidth.StringWidth(k)
		if avail < 1 {
			avail = 1
		}
		b.WriteString(styleSideKey.Render(k))
		b.WriteString(styleSide.Render(truncateOneLine(v, avail)))
		b.WriteByte('\n')
	}
	head := func(s string) {
		b.WriteString(styleAccent.Render(s))
		b.WriteByte('\n')
	}
	head("CONSUMPTION")
	budget := m.budget()
	cost := m.cost()
	line("budget  ", fmt.Sprintf("$%.4f / $%.2f", cost, budget))
	frac := 0.0
	if budget > 0 {
		frac = cost / budget
	}
	b.WriteString(renderBar(frac, 20))
	b.WriteByte('\n')
	if budget > 0 {
		left := budget - cost
		if left < 0 {
			left = 0
		}
		line("left    ", fmt.Sprintf("$%.4f", left))
	} else {
		line("left    ", "unlimited")
	}
	if m.balance.Available {
		line("balance ", fmt.Sprintf("$%.4f · %s", m.balance.Amount, m.balance.Provider))
	} else {
		line("balance ", "n/a")
	}
	line("limit   ", m.limitSource())
	line("workdir ", m.currentWorkdir())
	line("perms   ", m.currentPermissionMode())
	line("elapsed ", formatDuration(m.snap.Elapsed))
	line("turns   ", fmt.Sprintf("%d", m.snap.Turns))
	if u := m.snap.Usage; u != nil {
		line("requests", fmt.Sprintf("%d (main %d / sub %d)", u.Total.Requests, u.Root.Requests, u.Subagents.Requests))
		line("sessions", fmt.Sprintf("%d", u.Sessions))
		if m.snap.Images > 0 {
			line("images  ", fmt.Sprintf("%d · $%.4f", m.snap.Images, m.snap.ImageCost))
		}
	}

	b.WriteByte('\n')
	head("ECONOMY")
	line("  mode    ", m.economyMode())
	line("  compact ", m.compactionMode())
	codeMode := "off"
	if m.opts.Cfg != nil && m.opts.Cfg.Economy.CodeMode != "" {
		codeMode = m.opts.Cfg.Economy.CodeMode
	}
	line("  code    ", codeMode)
	line("  saved   ", "~"+formatTokens(m.gw.InputTokensSaved)+" tok")
	if m.gw.InputTokensSaved > 0 {
		if model, ok := registry.Resolve(m.currentModel()); ok && model.Price.Input > 0 {
			savedUSD := float64(m.gw.InputTokensSaved) * model.Price.Input / 1_000_000
			line("  cost    ", fmt.Sprintf("~$%.6f saved", savedUSD))
		}
	}
	if m.gw.InputBytesBefore > 0 {
		pct := (m.gw.InputBytesBefore - m.gw.InputBytesAfter) * 100 / m.gw.InputBytesBefore
		line("  bytes   ", fmt.Sprintf("%s → %s (%d%%)", formatBytes(m.gw.InputBytesBefore), formatBytes(m.gw.InputBytesAfter), pct))
	}
	line("  results ", fmt.Sprintf("%d", m.gw.CompactedResults))
	if m.gw.StoredOutputs > 0 {
		line("  stored  ", fmt.Sprintf("%d", m.gw.StoredOutputs))
	}
	if len(m.gw.ByTool) > 0 {
		b.WriteByte('\n')
		head("BY TOOL")
		type pair struct {
			name string
			t    economy.ToolStats
		}
		var pairs []pair
		for name, t := range m.gw.ByTool {
			pairs = append(pairs, pair{name, t})
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].t.TokensSaved > pairs[j].t.TokensSaved })
		for i, p := range pairs {
			if i >= 4 {
				break
			}
			line("  "+truncateOneLine(p.name, 10),
				fmt.Sprintf("%d %s→%s", p.t.Results, formatBytes(p.t.BytesBefore), formatBytes(p.t.BytesAfter)))
		}
	}
	if u := m.snap.Usage; u != nil {
		b.WriteByte('\n')
		head("TOKENS")
		line("  input   ", formatTokens(u.Total.Input))
		line("  output  ", formatTokens(u.Total.Output))
		line("  reason  ", formatTokens(u.Total.Reasoning))
		line("  total   ", formatTokens(u.Total.Input+u.Total.Output))
		line("  cache r ", formatTokens(u.Total.CacheRead))
		line("  cache w ", formatTokens(u.Total.CacheWrite))
		if len(u.ByModel) > 0 {
			b.WriteByte('\n')
			head("BY MODEL")
			type pair struct {
				name string
				t    usage.Totals
			}
			var pairs []pair
			for name, t := range u.ByModel {
				pairs = append(pairs, pair{name, t})
			}
			sort.Slice(pairs, func(i, j int) bool { return pairs[i].t.Cost > pairs[j].t.Cost })
			for i, p := range pairs {
				if i >= 4 {
					break
				}
				line("  "+truncateOneLine(p.name, 16), fmt.Sprintf("$%.4f", p.t.Cost))
			}
		}
	}
	if w, ok := m.currentWindow(); ok {
		b.WriteByte('\n')
		head("LIMITS " + truncateOneLine(w.Model, 18))
		line("  rpm ", limitText(w.Usage.RPMUsed, w.Usage.RPMLimit))
		line("  tpm ", limitText(w.Usage.TPMUsed, w.Usage.TPMLimit))
		line("  rpd ", limitText(w.Usage.RPDUsed, w.Usage.RPDLimit))
		line("  tpd ", limitText(w.Usage.TPDUsed, w.Usage.TPDLimit))
		if w.Usage.WaitFor > 0 {
			line("  wait", w.Usage.WaitFor.Round(time.Second).String())
		}
	}
	b.WriteByte('\n')
	head("GATEWAY")
	line("  requests", fmt.Sprintf("%d", m.gw.Requests))
	line("  capped  ", fmt.Sprintf("%d", m.gw.Capped))
	line("  trunc   ", fmt.Sprintf("%d", m.gw.Truncated))
	line("  trimmed ", fmt.Sprintf("%d msgs / %s tok", m.gw.Trimmed, formatTokens(m.gw.TrimmedTokens)))
	ctxText := "-"
	if n := int(m.opts.Cfg.ContextWindow); n > 0 {
		ctxText = formatTokens(n)
	}
	outText := "off"
	if n := m.opts.Cfg.Economy.OutputCap(); n > 0 {
		outText = formatTokens(n)
	}
	line("  context ", ctxText)
	line("  out cap ", outText)
	line("  images  ", fmt.Sprintf("%d · $%.4f", m.gw.Images, m.gw.ImageCost))
	if m.snap.Usage != nil {
		b.WriteByte('\n')
		head("SESSION")
		line("  id      ", shortID(m.snap.SessionID))
		line("  model   ", truncateOneLine(m.snap.Model, 20))
		line("  agent   ", m.agentModeName())
		line("  fallback", fmt.Sprintf("%d", len(m.snap.Fallbacks)))
		line("  waits   ", fmt.Sprintf("%d", m.snap.RateWaits))
	}
	return styleSidebar.Width(sidebarWidth - 1).Height(height).Render(b.String())
}
func (m *Model) currentWindow() (warden.ModelWindow, bool) {
	if len(m.snap.Windows) == 0 {
		return warden.ModelWindow{}, false
	}
	for _, w := range m.snap.Windows {
		if w.Model == m.snap.Model {
			return w, true
		}
	}
	return m.snap.Windows[0], true
}

func renderBar(frac float64, width int) string {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	filled := int(frac * float64(width))
	if filled == 0 && frac > 0 {
		filled = 1
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	color := "42"
	if frac >= 0.8 {
		color = "214"
	}
	if frac >= 1 {
		color = "203"
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(bar) +
		fmt.Sprintf(" %.1f%%", frac*100)
}

func limitText(used, limit int) string {
	if limit <= 0 {
		return fmt.Sprintf("%s / -", formatTokens(used))
	}
	return fmt.Sprintf("%s / %s", formatTokens(used), formatTokens(limit))
}

func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "00:00"
	}
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func shortID(id string) string {
	if len(id) > 14 {
		return id[:14]
	}
	return id
}

// truncateLabel truncates without trimming whitespace. Sidebar labels use
// trailing spaces as a tab stop and leading spaces as indentation.
func truncateLabel(s string, width int) string {
	if width <= 0 || runewidth.StringWidth(s) <= width {
		return s
	}
	return runewidth.Truncate(s, width-1, "…")
}

func truncateOneLine(s string, width int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if width <= 0 || runewidth.StringWidth(s) <= width {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > width-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String() + "…"
}

func wrapText(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line == "" {
			out = append(out, "")
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
		words := strings.Fields(line)
		cur := indent
		curW := runewidth.StringWidth(indent)
		for _, word := range words {
			wordW := runewidth.StringWidth(word)
			sep := ""
			if curW > runewidth.StringWidth(indent) {
				sep = " "
			}
			if curW+len(sep)+wordW <= width {
				cur += sep + word
				curW += len(sep) + wordW
				continue
			}
			if curW > runewidth.StringWidth(indent) {
				out = append(out, cur)
				cur, curW = indent, runewidth.StringWidth(indent)
			}
			for wordW > width-runewidth.StringWidth(indent) {
				head, tail := splitWidth(word, width-runewidth.StringWidth(indent))
				out = append(out, indent+head)
				word, wordW = tail, runewidth.StringWidth(tail)
			}
			cur = indent + word
			curW = runewidth.StringWidth(cur)
		}
		out = append(out, cur)
	}
	return strings.Join(out, "\n")
}

func splitWidth(s string, width int) (string, string) {
	if width <= 0 {
		return s, ""
	}
	w := 0
	for i, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > width {
			return s[:i], s[i:]
		}
		w += rw
	}
	return s, ""
}

func indent(s, prefix string) string {
	if s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func padToHeight(s string, height int) string {
	if height <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
