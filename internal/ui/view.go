package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/esdras-schonevald/open-warden/internal/economy"
	"github.com/esdras-schonevald/open-warden/internal/usage"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

var (
	styleHeader  = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("252")).Padding(0, 1)
	styleDim     = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	styleFaint   = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	styleUser    = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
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
	inputH := m.ta.Height()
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
	atBottom := m.vp.AtBottom()
	m.vp.SetContent(m.transcriptContent(m.vp.Width - 2))
	if atBottom {
		m.vp.GotoBottom()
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
	header := m.headerView()
	body := m.bodyView()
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
	sbar := m.sidebarView(height)
	return lipgloss.JoinHorizontal(lipgloss.Top, padToHeight(main, height), sbar)
}

func (m *Model) headerView() string {
	model := m.currentModel()
	economy := m.opts.Cfg.Economy.Mode
	workdir := m.opts.Warden.Workdir
	if workdir == "" {
		workdir = "."
	}
	left := fmt.Sprintf(" open warden v%s ", m.opts.Version)
	parts := []string{model, economy}
	if cm := m.opts.Cfg.Economy.CodeMode; cm != "" && cm != "off" {
		parts = append(parts, "codemode "+cm)
	}
	if m.width >= 110 {
		parts = append(parts, workdir)
	}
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
	line := left + strings.Join(parts, " · ")
	pad := m.width - runewidth.StringWidth(line) - runewidth.StringWidth(right)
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
	workdir := m.opts.Warden.Workdir
	if workdir == "" {
		workdir = "."
	}
	entry := fmt.Sprintf("%s · %s · %s", m.currentModel(), m.opts.Cfg.Economy.Mode, workdir)
	if cm := m.opts.Cfg.Economy.CodeMode; cm != "" && cm != "off" {
		entry = fmt.Sprintf("%s · %s · codemode %s · %s", m.currentModel(), m.opts.Cfg.Economy.Mode, cm, workdir)
	}
	b.WriteString(styleDim.Render(entry))
	b.WriteString("\n\n")
	b.WriteString(styleNotice.Render("Type a task. Enter sends, Ctrl+J adds a line, Esc interrupts."))
	if m.starting {
		b.WriteString("\n")
		b.WriteString(styleTool.Render("starting engine…"))
	}
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, b.String())
}

func (m *Model) inputView() string {
	style := styleBorder
	if m.streaming || m.starting {
		style = style.BorderForeground(lipgloss.Color("214"))
	}
	view := strings.TrimRight(m.ta.View(), "\n")
	box := style.Width(max(20, m.width-2)).Render(view)
	status := m.inputStatus()
	return lipgloss.JoinVertical(lipgloss.Left, status, box)
}

func (m *Model) inputStatus() string {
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
		text = "ready · enter sends · ctrl+j newline"
	}
	if m.lastStep != "" && m.streaming {
		text += " · " + m.lastStep
	}
	return " " + styleDim.Render(text)
}

func (m *Model) footerView() string {
	hints := "ctrl+b panel · ctrl+l clear · /help commands · ctrl+c quit"
	if m.canRetry {
		hints = "ctrl+r retry · " + hints
	}
	if m.width > 0 && runewidth.StringWidth(hints) > m.width {
		hints = ""
	}
	return styleFaint.Render(" " + hints)
}

func (m *Model) transcriptContent(width int) string {
	var b strings.Builder
	for i, msg := range m.messages {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.renderMessage(msg, width))
	}
	return b.String()
}

func (m *Model) renderMessage(msg message, width int) string {
	switch msg.role {
	case roleUser:
		return styleUser.Render("› you") + "\n" + indent(wrapText(msg.text, width-2), "  ")
	case roleAssistant:
		if strings.TrimSpace(msg.text) == "" {
			return ""
		}
		return styleWarden.Render("warden") + "\n" + wrapText(msg.text, width)
	case roleReasoning:
		if strings.TrimSpace(msg.text) == "" {
			return ""
		}
		return styleReason.Render("✻ thinking") + "\n" + styleReason.Render(indent(wrapText(msg.text, width-2), "  "))
	case roleTool:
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
	case roleError:
		return styleErr.Render("! " + wrapText(msg.text, width-2))
	case roleNotice:
		return styleNotice.Render("· " + wrapText(msg.text, width-2))
	}
	return ""
}

func (m *Model) sidebarView(height int) string {
	var b strings.Builder
	line := func(k, v string) {
		b.WriteString(styleSideKey.Render(k))
		b.WriteString(styleSide.Render(v))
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
	b.WriteString(renderBar(frac, 26))
	b.WriteByte('\n')
	line("elapsed ", formatDuration(m.snap.Elapsed))
	line("turns   ", fmt.Sprintf("%d", m.snap.Turns))
	if u := m.snap.Usage; u != nil {
		line("requests", fmt.Sprintf("%d (main %d / sub %d)", u.Total.Requests, u.Root.Requests, u.Subagents.Requests))
		line("sessions", fmt.Sprintf("%d", u.Sessions))
		if m.snap.Images > 0 {
			line("images  ", fmt.Sprintf("%d · $%.4f", m.snap.Images, m.snap.ImageCost))
		}
		b.WriteByte('\n')
		head("TOKENS")
		line("  input   ", formatTokens(u.Total.Input))
		line("  output  ", formatTokens(u.Total.Output))
		line("  reason  ", formatTokens(u.Total.Reasoning))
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
	if m.gw.CompactedResults > 0 {
		b.WriteByte('\n')
		head("COMPRESSION")
		line("  results ", fmt.Sprintf("%d", m.gw.CompactedResults))
		line("  bytes   ", fmt.Sprintf("%s → %s", formatBytes(m.gw.InputBytesBefore), formatBytes(m.gw.InputBytesAfter)))
		line("  saved   ", "~"+formatTokens(m.gw.InputTokensSaved)+" tok")
		line("  stored  ", fmt.Sprintf("%d", m.gw.StoredOutputs))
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
	}
	if m.snap.Usage != nil {
		b.WriteByte('\n')
		head("SESSION")
		line("  id      ", shortID(m.snap.SessionID))
		line("  model   ", truncateOneLine(m.snap.Model, 20))
		line("  fallback", fmt.Sprintf("%d", len(m.snap.Fallbacks)))
		line("  waits   ", fmt.Sprintf("%d", m.snap.RateWaits))
	}
	return styleSidebar.Width(sidebarWidth - 2).Height(height).Render(b.String())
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
