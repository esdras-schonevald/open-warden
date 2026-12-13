package ui

import (
	"strings"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	glamourstyles "github.com/charmbracelet/glamour/styles"
)

// renderMarkdown renders one completed assistant block for a terminal width.
// The renderer is rebuilt only when the width changes; individual messages
// cache their own output.
func (m *Model) renderMarkdown(text string, width int) string {
	width = max(20, width)
	if m.md == nil || m.mdWidth != width {
		style := glamourstyles.DarkStyleConfig
		zero := uint(0)
		// Keep the document uncolored: a document-level color makes glamour
		// emit an escape sequence around every word and padded space, which
		// bloats the transcript and breaks plain-text assertions. Headings,
		// lists, links and code keep their own colors.
		style.Document = ansi.StyleBlock{Margin: &zero}
		style.Paragraph = ansi.StyleBlock{}
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(style),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
		)
		if err != nil {
			return wrapText(text, width)
		}
		m.md = r
		m.mdWidth = width
	}
	out, err := m.md.Render(text)
	if err != nil {
		return wrapText(text, width)
	}
	// Glamour pads every line to the word-wrap width. Trailing blanks would
	// inflate the transcript and make the viewport scroll awkwardly.
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}
