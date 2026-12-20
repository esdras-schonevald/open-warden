package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestReviewScreenOptionalCommentAbsent(t *testing.T) {
	m := testModel(t)
	view := testReviewRound()
	view.Comment = ""
	showTestReview(m, view)
	rendered := ansi.Strip(m.View())
	if strings.Contains(rendered, "Comment") {
		t.Fatalf("empty comment should be omitted:\n%s", rendered)
	}
	for _, want := range []string{"Diagram · Languages: PHP", "Diff · two columns", "Commit"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("commentless review missing %q:\n%s", want, rendered)
		}
	}
}
