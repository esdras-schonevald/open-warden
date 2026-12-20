package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/review"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func testReviewRound() *review.RoundView {
	return &review.RoundView{
		ReviewID:    "rev_1",
		Round:       1,
		TotalRounds: 2,
		Diagram: review.DiagramView{
			Status:    "ok",
			Languages: []string{"PHP"},
			Nodes: []review.DiagramNode{
				{Name: "Order", Kind: "new", Details: []string{"total: Money", "addItem(item): void"}},
				{Name: "Customer", Kind: "existing", Muted: true},
			},
			Relationships: []review.DiagramRelationship{
				{From: "Order", To: "Customer", Kind: "association", Label: "customer"},
			},
		},
		UnrepresentedFiles: []review.UnrepresentedFile{
			{Path: "scripts/migrate.sh", Change: "created", Reason: "new_without_diagram_node"},
			{Path: "README.md", Change: "modified", Reason: "non_code"},
		},
		Diff: review.DiffView{
			Mode: "two_column",
			Files: []review.DiffFile{
				{Path: "src/Cart.php", Hunks: []review.Hunk{{Removed: []string{"$total = 10;"}, Added: []string{"$total = 12;"}}}},
			},
		},
		Comment: "Added Order aggregate and updated Cart totals.",
		Commit:  review.CommitAction{Enabled: true, Label: "Commit"},
	}
}

func showTestReview(m *Model, view *review.RoundView) {
	m.handleEvent(warden.SessionEvent{
		Kind: warden.EventInteraction,
		Interaction: &warden.Interaction{
			ID:     "frm_review",
			Kind:   "review_changes",
			Title:  "Review changes",
			Review: view,
		},
	})
}

func TestReviewScreenRendersCompactScreenAndClick(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 120, 40
	m.resize()
	m.session = &warden.Session{ID: "ses_test"}
	showTestReview(m, testReviewRound())
	if !m.reviewActive() {
		t.Fatal("review interaction not active")
	}
	raw := m.View()
	view := ansi.Strip(raw)
	for _, want := range []string{
		"Review changes", "round 1/2", "rev_1",
		"Diagram · Languages: PHP", "Order (new)", "total: Money", "addItem(item): void",
		"Customer (existing, muted)", "Order ──association: customer──▶ Customer",
		"new files not in diagram: scripts/migrate.sh",
		"unrepresented files: README.md (modified, non_code)",
		"Diff · two columns", "diff src/Cart.php", "- $total = 10;", "+ $total = 12;",
		"Comment", "Added Order aggregate and updated Cart totals.", "Commit",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("review view missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"classDiagram", "Confirm", "Deny", "Cancel"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("review view should not contain %q:\n%s", unwanted, view)
		}
	}
	if lines := len(strings.Split(view, "\n")); lines != m.height {
		t.Fatalf("review view has %d rows for %d rows:\n%s", lines, m.height, view)
	}
	diffRow := false
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "- $total = 10;") && strings.Contains(line, "+ $total = 12;") && strings.Contains(line, "│") {
			diffRow = true
		}
	}
	if !diffRow {
		t.Fatalf("two-column diff row missing:\n%s", view)
	}

	commitY := -1
	for y, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Commit") {
			commitY = y
		}
	}
	if commitY < 0 || m.interactionClickRows[commitY] != "review_commit" {
		t.Fatalf("commit click row not mapped: y=%d rows=%v", commitY, m.interactionClickRows)
	}
	_, cmd := m.Update(tea.MouseMsg{X: 4, Y: commitY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if cmd == nil || !m.reviewCommitting {
		t.Fatalf("commit click did not start commit: cmd=%v committing=%v", cmd, m.reviewCommitting)
	}
	if _, second := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter}); second != nil {
		t.Fatal("repeated activation during commit should be ignored")
	}
	if _, second := m.Update(tea.MouseMsg{X: 4, Y: commitY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}); second != nil {
		t.Fatal("repeated click during commit should be ignored")
	}
}

func TestReviewScreenSingleColumnAndDiffVariants(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 60, 40
	m.resize()
	view := testReviewRound()
	longRemoved := "removed " + strings.Repeat("x", 110)
	longAdded := "added " + strings.Repeat("y", 110)
	view.Diff.Files = []review.DiffFile{
		{Path: "assets/logo.png", Binary: true},
		{Path: "src/Cart.php", Hunks: []review.Hunk{
			{Removed: []string{"$total = 10;"}, Added: []string{"$total = 12;"}},
			{Removed: []string{longRemoved}, Added: []string{longAdded}},
		}},
		{Path: "src/New.php", OldPath: "src/Old.php", Hunks: []review.Hunk{{Removed: []string{"old line"}}}},
		{Path: "src/Gone.php", Hunks: []review.Hunk{{Removed: []string{"gone line"}}}},
	}
	showTestReview(m, view)
	rendered := ansi.Strip(m.View())
	if !strings.Contains(rendered, "Diff · single column") {
		t.Fatalf("narrow diff not single column:\n%s", rendered)
	}
	if strings.Contains(rendered, "Diff · two columns") {
		t.Fatalf("narrow diff kept two columns:\n%s", rendered)
	}
	lines := strings.Split(rendered, "\n")
	removedIdx, addedIdx := -1, -1
	for i, line := range lines {
		if line == "- $total = 10;" {
			removedIdx = i
		}
		if line == "+ $total = 12;" {
			addedIdx = i
		}
	}
	if removedIdx < 0 || addedIdx != removedIdx+1 {
		t.Fatalf("single-column removed/added pair missing: removed=%d added=%d\n%s", removedIdx, addedIdx, rendered)
	}
	diffStart := strings.Index(rendered, "diff src/Cart.php")
	diffEnd := strings.Index(rendered, "diff src/New.php")
	if diffStart < 0 || diffEnd <= diffStart || strings.Contains(rendered[diffStart:diffEnd], "…") {
		t.Fatalf("diff lines were truncated:\n%s", rendered)
	}
	if !strings.Contains(rendered[diffStart:diffEnd], "- removed x") || !strings.Contains(rendered[diffStart:diffEnd], "+ added y") {
		t.Fatalf("long diff lines missing:\n%s", rendered)
	}
	for _, want := range []string{"[binary file modified]", "from src/Old.php", "old line", "gone line"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("diff variant missing %q:\n%s", want, rendered)
		}
	}
	if len(lines) > m.height {
		t.Fatalf("review view has %d rows for %d", len(lines), m.height)
	}

	// The two-column threshold is based on available content width.
	if got := ansi.Strip(strings.Join(renderReviewDiff(review.DiffView{Files: view.Diff.Files}, 99), "\n")); !strings.Contains(got, "Diff · single column") {
		t.Fatalf("width 99 should be single column: %s", got)
	}
	if got := ansi.Strip(strings.Join(renderReviewDiff(review.DiffView{Files: view.Diff.Files}, 100), "\n")); !strings.Contains(got, "Diff · two columns") {
		t.Fatalf("width 100 should be two columns: %s", got)
	}
}

func TestReviewScreenDiagramFailureAndEmptyStates(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 100, 30
	m.resize()
	view := testReviewRound()
	view.Diagram = review.DiagramView{Status: "failed", Languages: []string{}, Nodes: []review.DiagramNode{}, Relationships: []review.DiagramRelationship{}, Message: "No diagram could be generated."}
	showTestReview(m, view)
	rendered := ansi.Strip(m.View())
	for _, want := range []string{"Diagram · failed", "No diagram could be generated.", "Diff · two columns", "Commit"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("failed diagram view missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Order (new)") {
		t.Fatalf("failed diagram fabricated nodes:\n%s", rendered)
	}

	view2 := testReviewRound()
	view2.Diagram = review.DiagramView{Status: "empty", Languages: []string{"PHP"}, Nodes: []review.DiagramNode{}, Relationships: []review.DiagramRelationship{}}
	m.clearInteraction()
	showTestReview(m, view2)
	rendered = ansi.Strip(m.View())
	for _, want := range []string{"no new OO classes", "Languages: PHP", "Diff", "Commit"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("empty diagram view missing %q:\n%s", want, rendered)
		}
	}
}

func TestReviewCommitFailureKeepsScreenAndAdvancesRounds(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 120, 40
	m.resize()
	showTestReview(m, testReviewRound())
	m.reviewCommitting = true

	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		round:  1,
		result: &review.CommitResult{Error: review.NewError(review.CodeCommitFailed, "hook rejected the commit", map[string]any{"round": 1})},
	})
	if !m.reviewActive() || m.reviewCommitting {
		t.Fatalf("commit_failed should keep screen open: active=%v committing=%v", m.reviewActive(), m.reviewCommitting)
	}
	rendered := ansi.Strip(m.View())
	if !strings.Contains(rendered, "commit_failed: hook rejected the commit") || !strings.Contains(rendered, "Commit") {
		t.Fatalf("commit_failed error not shown on screen:\n%s", rendered)
	}

	next := testReviewRound()
	next.Round = 2
	m.reviewCommitting = true
	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		round:  1,
		result: &review.CommitResult{NextView: next},
	})
	if !m.reviewActive() || m.interaction.Review.Round != 2 || m.reviewCommitting || m.reviewError != "" {
		t.Fatalf("next round not presented: %+v committing=%v err=%q", m.interaction, m.reviewCommitting, m.reviewError)
	}
	rendered = ansi.Strip(m.View())
	if !strings.Contains(rendered, "round 2/2") || strings.Contains(rendered, "hook rejected") {
		t.Fatalf("round 2 view wrong:\n%s", rendered)
	}

	m.reviewCommitting = true
	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		round:  2,
		result: &review.CommitResult{Outcome: &review.Outcome{
			Status:   "committed",
			Continue: true,
			Commits: []review.CommitRecord{
				{Round: 1, TotalRounds: 2, Hash: "abc123"},
				{Round: 2, TotalRounds: 2, Hash: "def456"},
			},
		}},
	})
	if m.reviewActive() || m.interaction != nil {
		t.Fatal("successful final commit should clear review screen")
	}
	foundNotice := false
	for _, msg := range m.messages {
		if msg.role == roleNotice && strings.Contains(msg.text, "review committed: 2 round(s)") && strings.Contains(msg.text, "abc123") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("commit notice missing: %+v", m.messages)
	}
}

func TestReviewTerminalErrorsClearAndSurface(t *testing.T) {
	m := testModel(t)
	showTestReview(m, testReviewRound())
	m.reviewCommitting = true
	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		result: &review.CommitResult{Error: review.NewError(review.CodeReviewStale, "working tree changed", map[string]any{"changed_paths": []string{"src/Other.php"}})},
	})
	if m.reviewActive() || m.interaction != nil {
		t.Fatal("review_stale should clear review screen")
	}
	found := false
	for _, msg := range m.messages {
		if msg.role == roleError && strings.Contains(msg.text, "review_stale: working tree changed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("review_stale error not surfaced: %+v", m.messages)
	}

	m.clearInteraction()
	m.messages = nil
	showTestReview(m, testReviewRound())
	m.reviewCommitting = true
	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		result: &review.CommitResult{Error: review.NewError(review.CodeContinuationDeliveryFailed, "delivery failed", map[string]any{"recovery_required": true})},
	})
	if m.interaction != nil {
		t.Fatal("continuation_delivery_failed should clear review screen")
	}
	found = false
	for _, msg := range m.messages {
		if msg.role == roleError && strings.Contains(msg.text, "continuation_delivery_failed: delivery failed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("continuation delivery failure not surfaced: %+v", m.messages)
	}
}

func TestReviewResultSurvivesResolvedEventAndScrolls(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 120, 18
	m.resize()
	view := testReviewRound()
	var commentLines []string
	for i := 0; i < 30; i++ {
		commentLines = append(commentLines, "comment line")
	}
	view.Comment = strings.Join(commentLines, "\n")
	showTestReview(m, view)
	rendered := ansi.Strip(m.View())
	if len(strings.Split(rendered, "\n")) != m.height {
		t.Fatalf("scrolling review view should fill exactly %d rows: %d", m.height, len(strings.Split(rendered, "\n")))
	}
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyPgDown}); cmd != nil {
		t.Fatal("pgdown on review should not submit")
	}
	if m.reviewScroll <= 0 {
		t.Fatal("pgdown did not scroll review")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyHome})
	if m.reviewScroll != 0 {
		t.Fatalf("home did not reset scroll: %d", m.reviewScroll)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnd})
	if m.reviewScroll <= 0 {
		t.Fatal("end did not scroll to bottom")
	}
	_ = m.View()
	if action := m.interactionClickRows[m.height-2]; action != "review_commit" {
		t.Fatalf("commit button should stay pinned at bottom: row=%d rows=%v", m.height-2, m.interactionClickRows)
	}

	// A resolved event arriving before the async commit result must not hide
	// the terminal outcome/error from the developer.
	m.reviewPendingForm = "frm_review"
	m.handleEvent(warden.SessionEvent{Kind: warden.EventInteractionResolved, FormID: "frm_review"})
	if m.interaction != nil {
		t.Fatal("interaction should be cleared by resolved event")
	}
	m.handleReviewCommitResult(reviewCommitMsg{
		formID: "frm_review",
		result: &review.CommitResult{Error: review.NewError(review.CodeHunkIsolationFailed, "overlap", map[string]any{"files": []string{"src/Cart.php"}})},
	})
	if !strings.Contains(strings.Join(messageTexts(m.messages), "\n"), "hunk_isolation_failed: overlap") {
		t.Fatalf("terminal error lost after resolved event: %+v", m.messages)
	}
}

func messageTexts(messages []message) []string {
	out := make([]string, 0, len(messages))
	for _, msg := range messages {
		out = append(out, msg.text)
	}
	return out
}

func TestReviewEscInterruptsSession(t *testing.T) {
	m := testModel(t)
	showTestReview(m, testReviewRound())
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("esc on review did not request session interrupt")
	}
	if m.status != "interrupting" {
		t.Fatalf("status = %q, want interrupting", m.status)
	}
}
