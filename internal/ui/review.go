package ui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/esdras-schonevald/open-warden/internal/review"
)

const reviewSingleColumnBelow = 100

var (
	styleReviewRemoved = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleReviewAdded   = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	styleReviewBox     = lipgloss.NewStyle().Foreground(lipgloss.Color("99"))
	styleReviewEdge    = lipgloss.NewStyle().Foreground(lipgloss.Color("153"))
	styleReviewWarn    = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

type reviewCommitMsg struct {
	formID string
	round  int
	result *review.CommitResult
}

func (m *Model) reviewActive() bool {
	return m.interaction != nil && m.interaction.Kind == "review_changes" && m.interaction.Review != nil
}

func (m *Model) resetReviewUI() {
	m.reviewCommitting = false
	m.reviewError = ""
	m.reviewScroll = 0
}

func (m *Model) reviewVisibleHeight() int {
	return max(1, m.height-3)
}

func (m *Model) reviewView() string {
	inter := m.interaction
	if inter == nil || inter.Review == nil {
		return ""
	}
	width := max(20, m.width)
	view := inter.Review.AtWidth(width)
	content := m.reviewContentLines(view, width)
	height := m.reviewVisibleHeight()
	maxScroll := max(0, len(content)-height)
	if m.reviewScroll < 0 {
		m.reviewScroll = 0
	}
	if m.reviewScroll > maxScroll {
		m.reviewScroll = maxScroll
	}

	title := fmt.Sprintf("Review changes · round %d/%d", view.Round, view.TotalRounds)
	if strings.TrimSpace(view.ReviewID) != "" {
		title += " · " + view.ReviewID
	}
	lines := make([]string, 0, height+3)
	lines = append(lines, styleHeader.Width(m.width).Render(" "+truncateOneLine(title, max(1, m.width-1))))
	for i := 0; i < height; i++ {
		idx := m.reviewScroll + i
		if idx >= 0 && idx < len(content) {
			lines = append(lines, content[idx])
		} else {
			lines = append(lines, "")
		}
	}

	label := strings.TrimSpace(view.Commit.Label)
	if label == "" {
		label = "Commit"
	}
	label = truncateOneLine(label, max(1, m.width-6))
	commitRow := 1 + height
	m.interactionClickRows = nil
	var commitLine string
	switch {
	case m.reviewCommitting:
		commitLine = " " + styleDim.Render("✓ "+label+" (committing…)")
	case !view.Commit.Enabled:
		commitLine = " " + styleDim.Render(label+" (disabled)")
	default:
		commitLine = " " + styleConfirm.Render("✓ "+label)
		m.interactionClickRows = map[int]string{commitRow: "review_commit"}
	}
	lines = append(lines, commitLine)

	scrollInfo := ""
	if maxScroll > 0 {
		scrollInfo = fmt.Sprintf(" · %d-%d/%d", m.reviewScroll+1, min(len(content), m.reviewScroll+height), len(content))
	}
	hint := "Enter/click commits · PgUp/PgDn/↑↓ scroll · Esc interrupts" + scrollInfo
	lines = append(lines, styleFaint.Render(" "+truncateOneLine(hint, max(1, m.width-1))))
	return strings.Join(lines, "\n")
}

func (m *Model) reviewContentLines(view review.RoundView, width int) []string {
	var lines []string
	lines = append(lines, renderReviewDiagram(view, width)...)
	if len(view.UnrepresentedFiles) > 0 {
		lines = append(lines, "")
		lines = append(lines, renderReviewUnrepresented(view.UnrepresentedFiles, width)...)
	}
	lines = append(lines, "")
	lines = append(lines, renderReviewDiff(view.Diff, width)...)
	if strings.TrimSpace(view.Comment) != "" {
		lines = append(lines, "")
		lines = append(lines, renderReviewComment(view.Comment, width)...)
	}
	if strings.TrimSpace(m.reviewError) != "" {
		lines = append(lines, "")
		lines = append(lines, renderReviewError(m.reviewError, width)...)
	}
	return lines
}

func renderReviewDiagram(view review.RoundView, width int) []string {
	width = max(20, width)
	d := view.Diagram
	langs := "none"
	if len(d.Languages) > 0 {
		langs = strings.Join(d.Languages, ", ")
	}
	var out []string
	switch d.Status {
	case "failed":
		for _, line := range wrapWithPrefix("Diagram · failed", "", width) {
			out = append(out, styleAccent.Render(line))
		}
		msg := strings.TrimSpace(d.Message)
		if msg == "" {
			msg = "Diagram could not be generated; commit remains available."
		}
		for _, line := range wrapWithPrefix(msg, "! ", width) {
			out = append(out, styleFail.Render(line))
		}
		return out
	case "empty":
		for _, line := range wrapWithPrefix("Diagram · no new OO classes · Languages: "+langs, "", width) {
			out = append(out, styleAccent.Render(line))
		}
		return out
	}

	for _, line := range wrapWithPrefix("Diagram · Languages: "+langs, "", width) {
		out = append(out, styleAccent.Render(line))
	}
	for _, node := range d.Nodes {
		if node.Kind == "new" {
			out = append(out, renderReviewClassBox(node, width, false)...)
		}
	}
	for _, node := range d.Nodes {
		if node.Kind != "new" {
			out = append(out, renderReviewClassBox(node, width, true)...)
		}
	}
	if len(d.Relationships) > 0 {
		out = append(out, styleDim.Render("  relationships:"))
		for _, rel := range d.Relationships {
			kind := strings.TrimSpace(rel.Kind)
			label := strings.TrimSpace(rel.Label)
			edge := "──"
			if kind != "" {
				edge += kind
			}
			if label != "" {
				if kind != "" {
					edge += ": "
				}
				edge += label
			}
			edge += "──▶"
			line := "  " + rel.From + " " + edge + " " + rel.To
			for _, wrapped := range wrapWithPrefix(line, "", width) {
				out = append(out, styleReviewEdge.Render(wrapped))
			}
		}
	}
	return out
}

func renderReviewClassBox(node review.DiagramNode, width int, muted bool) []string {
	width = max(20, width)
	title := node.Name + " (new)"
	if muted {
		title = node.Name + " (existing, muted)"
	}
	detailsWidth := 0
	if !muted {
		for _, detail := range node.Details {
			if w := runewidth.StringWidth(strings.ReplaceAll(detail, "\t", "    ")); w > detailsWidth {
				detailsWidth = w
			}
		}
	}
	desired := max(24, runewidth.StringWidth(title)+6, detailsWidth+4)
	boxW := min(width, desired)
	if boxW < 8 {
		boxW = max(4, width)
	}
	inner := max(0, boxW-4)
	style := styleReviewBox
	if muted {
		style = styleDim
	}
	title = truncateOneLine(title, max(1, boxW-5))
	prefix := "┌─ " + title + " "
	fill := boxW - runewidth.StringWidth(prefix) - 1
	if fill < 0 {
		fill = 0
	}
	out := []string{prefix + strings.Repeat("─", fill) + "┐"}
	if !muted {
		for _, detail := range node.Details {
			for _, wrapped := range wrapWithPrefix(detail, "", inner) {
				out = append(out, "│ "+padRightPlain(wrapped, inner)+" │")
			}
		}
	}
	out = append(out, "└"+strings.Repeat("─", max(0, boxW-2))+"┘")
	for i := range out {
		out[i] = style.Render(out[i])
	}
	return out
}

func renderReviewUnrepresented(items []review.UnrepresentedFile, width int) []string {
	var newFiles, others []string
	for _, item := range items {
		if item.Change == "created" {
			newFiles = append(newFiles, item.Path)
		} else {
			others = append(others, fmt.Sprintf("%s (%s, %s)", item.Path, item.Change, item.Reason))
		}
	}
	var out []string
	if len(newFiles) > 0 {
		for _, line := range wrapWithPrefix(strings.Join(newFiles, ", "), "new files not in diagram: ", max(20, width)) {
			out = append(out, styleReviewWarn.Render(line))
		}
	}
	if len(others) > 0 {
		for _, line := range wrapWithPrefix(strings.Join(others, ", "), "unrepresented files: ", max(20, width)) {
			out = append(out, styleReviewWarn.Render(line))
		}
	}
	return out
}

func renderReviewDiff(diff review.DiffView, width int) []string {
	width = max(20, width)
	single := width < reviewSingleColumnBelow || diff.Mode == "single_column"
	label := "two columns"
	if single {
		label = "single column"
	}
	out := []string{styleAccent.Render("Diff · " + label)}
	if len(diff.Files) == 0 {
		return append(out, styleDim.Render("no modified code files"))
	}
	for _, file := range diff.Files {
		title := "diff " + file.Path
		if file.OldPath != "" {
			title += " (from " + file.OldPath + ")"
		}
		for _, line := range wrapWithPrefix(title, "", width) {
			out = append(out, styleAccent.Render(line))
		}
		if file.Binary {
			out = append(out, styleDim.Render("  [binary file modified]"))
			continue
		}
		if len(file.Hunks) == 0 {
			out = append(out, styleDim.Render("  (no textual changes)"))
			continue
		}
		for _, hunk := range file.Hunks {
			count := max(len(hunk.Removed), len(hunk.Added))
			for i := 0; i < count; i++ {
				hasRemoved := i < len(hunk.Removed)
				hasAdded := i < len(hunk.Added)
				removed := ""
				if hasRemoved {
					removed = hunk.Removed[i]
				}
				added := ""
				if hasAdded {
					added = hunk.Added[i]
				}
				if single {
					if hasRemoved {
						for _, line := range wrapWithPrefix(removed, "- ", width) {
							out = append(out, styleReviewRemoved.Render(line))
						}
					}
					if hasAdded {
						for _, line := range wrapWithPrefix(added, "+ ", width) {
							out = append(out, styleReviewAdded.Render(line))
						}
					}
					continue
				}
				out = append(out, renderReviewDiffRow(removed, hasRemoved, added, hasAdded, width)...)
			}
		}
	}
	return out
}

func renderReviewDiffRow(removed string, hasRemoved bool, added string, hasAdded bool, width int) []string {
	const sep = " │ "
	leftWidth := (width - len(sep)) / 2
	rightWidth := width - len(sep) - leftWidth
	if leftWidth < 4 || rightWidth < 4 {
		return nil
	}
	var leftLines, rightLines []string
	if hasRemoved {
		leftLines = wrapWithPrefix(removed, "- ", leftWidth)
	}
	if hasAdded {
		rightLines = wrapWithPrefix(added, "+ ", rightWidth)
	}
	rows := max(len(leftLines), len(rightLines))
	if rows == 0 {
		rows = 1
	}
	out := make([]string, 0, rows)
	for i := 0; i < rows; i++ {
		var b strings.Builder
		if i < len(leftLines) {
			b.WriteString(styleReviewRemoved.Render(padRightPlain(leftLines[i], leftWidth)))
		} else {
			b.WriteString(strings.Repeat(" ", leftWidth))
		}
		b.WriteString(sep)
		if i < len(rightLines) {
			b.WriteString(styleReviewAdded.Render(rightLines[i]))
		}
		out = append(out, b.String())
	}
	return out
}

func renderReviewComment(comment string, width int) []string {
	out := []string{styleAccent.Render("Comment")}
	text := strings.TrimSpace(comment)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\n")
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		for _, wrapped := range wrapWithPrefix(line, "  ", max(20, width)) {
			out = append(out, wrapped)
		}
	}
	return out
}

func renderReviewError(text string, width int) []string {
	var out []string
	for _, raw := range strings.Split(strings.TrimSpace(text), "\n") {
		for _, line := range wrapWithPrefix(strings.TrimRight(raw, "\n"), "Error: ", max(20, width)) {
			out = append(out, styleFail.Render(line))
		}
	}
	return out
}

func wrapWithPrefix(text, prefix string, width int) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\t", "    ")
	if width < 1 {
		width = 1
	}
	if text == "" {
		return []string{prefix}
	}
	var out []string
	for len(text) > 0 {
		pref := prefix
		if len(out) > 0 {
			pref = strings.Repeat(" ", runewidth.StringWidth(prefix))
		}
		avail := width - runewidth.StringWidth(pref)
		if avail < 1 {
			pref = ""
			avail = width
		}
		if runewidth.StringWidth(text) <= avail {
			out = append(out, pref+text)
			break
		}
		head, tail := splitByDisplayWidth(text, avail)
		out = append(out, pref+head)
		text = tail
	}
	if len(out) == 0 {
		return []string{prefix}
	}
	return out
}

func splitByDisplayWidth(s string, maxWidth int) (string, string) {
	if maxWidth < 1 {
		maxWidth = 1
	}
	w := 0
	split := 0
	for i, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw < 0 {
			rw = 0
		}
		if i > 0 && w+rw > maxWidth {
			break
		}
		if i == 0 && rw > maxWidth {
			w += rw
			split = i + len(string(r))
			break
		}
		w += rw
		split = i + len(string(r))
		if w >= maxWidth {
			break
		}
	}
	if split <= 0 {
		split = len(s)
	}
	if split > len(s) {
		split = len(s)
	}
	return s[:split], s[split:]
}

func padRightPlain(s string, width int) string {
	w := runewidth.StringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func (m *Model) reviewMaxScroll() int {
	if !m.reviewActive() {
		return 0
	}
	width := max(20, m.width)
	view := m.interaction.Review.AtWidth(width)
	content := m.reviewContentLines(view, width)
	return max(0, len(content)-m.reviewVisibleHeight())
}

func (m *Model) scrollReview(delta int) {
	if !m.reviewActive() {
		return
	}
	maxScroll := m.reviewMaxScroll()
	next := m.reviewScroll + delta
	if next < 0 {
		next = 0
	}
	if next > maxScroll {
		next = maxScroll
	}
	m.reviewScroll = next
}

func (m *Model) scrollReviewToEnd() {
	m.reviewScroll = m.reviewMaxScroll()
}

func (m *Model) startReviewCommit() tea.Cmd {
	inter := m.interaction
	if inter == nil || inter.Kind != "review_changes" || inter.Review == nil {
		return nil
	}
	if m.reviewCommitting || !inter.Review.Commit.Enabled {
		return nil
	}
	sess := m.session
	if sess == nil {
		m.reviewError = "cannot commit: no active session"
		m.scrollReviewToEnd()
		return nil
	}
	m.reviewCommitting = true
	m.reviewError = ""
	m.interactionClickRows = nil
	m.reviewPendingForm = inter.ID
	ctx := m.opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	formID := inter.ID
	round := inter.Review.Round
	return func() tea.Msg {
		return reviewCommitMsg{formID: formID, round: round, result: sess.CommitReview(ctx, formID, round)}
	}
}

func (m *Model) handleReviewCommitResult(msg reviewCommitMsg) {
	if msg.formID == "" {
		return
	}
	if m.reviewPendingForm != "" && m.reviewPendingForm != msg.formID {
		return
	}
	m.reviewPendingForm = ""
	inter := m.interaction
	active := inter != nil && inter.Kind == "review_changes" && inter.ID == msg.formID
	if active {
		m.reviewCommitting = false
	}
	res := msg.result
	if res == nil {
		if active {
			m.reviewError = "review commit returned no result"
			m.scrollReviewToEnd()
		}
		return
	}
	if res.Ignored {
		return
	}
	if res.Error != nil {
		text := formatReviewErrorText(res.Error)
		switch res.Error.Code {
		case review.CodeCommitFailed:
			if active {
				m.reviewError = text
				m.scrollReviewToEnd()
			} else {
				m.addError(text)
			}
			return
		default:
			if active {
				m.clearInteraction()
				m.showNextInteraction()
			}
			m.addError(text)
			return
		}
	}
	if res.Outcome != nil {
		commits := make([]string, 0, len(res.Outcome.Commits))
		for _, c := range res.Outcome.Commits {
			if c.Hash != "" {
				commits = append(commits, c.Hash)
			}
		}
		notice := fmt.Sprintf("review committed: %d round(s)", len(res.Outcome.Commits))
		if len(commits) > 0 {
			notice += " · " + strings.Join(commits, ", ")
		}
		if active {
			m.clearInteraction()
			m.showNextInteraction()
		}
		m.addNotice(notice)
		return
	}
	if res.NextView != nil {
		if active {
			m.reviewError = ""
			m.reviewScroll = 0
			inter.Review = res.NextView
		}
		return
	}
}

func formatReviewErrorText(err *review.Error) string {
	if err == nil {
		return "review failed"
	}
	msg := strings.TrimSpace(err.Message)
	if err.Code == "" {
		return msg
	}
	if msg == "" {
		msg = err.Code
	} else {
		msg = err.Code + ": " + msg
	}
	if err.Code == review.CodeContinuationDeliveryFailed && err.Details != nil {
		if id, ok := err.Details["review_id"].(string); ok && id != "" {
			msg += " (review_id=" + id + ", recovery_required=true)"
		}
	}
	return msg
}
