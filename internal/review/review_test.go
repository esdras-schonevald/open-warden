package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseInputValidation(t *testing.T) {
	if _, err := ParseInput([]byte(`{"commit_message":"  "}`)); err == nil || err.Code != CodeValidationError {
		t.Fatalf("blank commit_message: %#v", err)
	}
	if _, err := ParseInput([]byte(`{"commit_message":"feat: ok"}`)); err != nil {
		t.Fatalf("valid input: %#v", err)
	}
	in, err := ParseInput([]byte(`{"commit_message":"feat: ok","comment":" hi ","diagram":{"languages":["PHP"],"classes":[{"name":"Order","kind":"new","file":"src/Order.php","details":["total"]},{"name":"Customer","kind":"existing"}],"relationships":[{"from":"Order","to":"Customer","kind":"association"}]}}`))
	if err != nil || in.Comment != "hi" || in.Diagram == nil || len(in.Diagram.Classes) != 2 {
		t.Fatalf("parse valid diagram: %#v %v", in, err)
	}
	if _, err := ParseInput([]byte(`{"commit_message":"x","diagram":{"languages":["PHP"],"classes":"bad","relationships":[]}}`)); err == nil || err.Code != CodeValidationError {
		t.Fatalf("bad diagram shape: %#v", err)
	}
}

func TestClassifyFile(t *testing.T) {
	cases := map[string]string{
		"src/Cart.php": "code", "main.go": "code", "db/1.sql": "code",
		"README.md": "non_code", "config.yaml": "non_code", "x.png": "non_code",
		"noext": "code", "weird.xyz": "code",
	}
	for p, want := range cases {
		if got := ClassifyFile(p, nil); got != want {
			t.Fatalf("%s: got %s want %s", p, got, want)
		}
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	run(t, dir, "config", "user.email", "test@example.com")
	run(t, dir, "config", "user.name", "Test User")
	run(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

func commitFile(t *testing.T, dir, rel, content, msg string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, rel), content)
	run(t, dir, "add", rel)
	run(t, dir, "commit", "-q", "-m", msg)
}

func prepare(t *testing.T, dir string, baseline Baseline, input *Input, provider DiagramProvider) (*Review, *Error) {
	t.Helper()
	return PrepareReview(context.Background(), PrepareOptions{
		Workdir: dir, Baseline: baseline, Input: input, Provider: provider, ReviewID: "rev_test", Mode: ModeTUI,
	})
}

func TestHappyPathCommitAndBaselineAdvance(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/Cart.php", "<?php\nclass Cart {\n  public function total() {\n    $total = 10;\n  }\n}\n", "initial")
	repo, err := OpenRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, err := repo.CaptureBaseline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "src/Cart.php"), "<?php\nclass Cart {\n  public function total() {\n    $total = 12;\n  }\n}\n")
	writeFile(t, filepath.Join(dir, "src/Order.php"), "<?php\nclass Order {\n}\n")
	in := &Input{CommitMessage: "feat: order totals", Diagram: &DiagramInput{
		Languages: []string{"PHP"},
		Classes: []ClassInput{
			{Name: "Order", Kind: "new", File: "src/Order.php", Details: []string{"total: Money"}, DetailsSet: true},
			{Name: "Cart", Kind: "existing"},
		},
		Relationships: []RelationshipInput{{From: "Order", To: "Cart", Kind: "association"}},
	}}
	rev, rerr := prepare(t, dir, base, in, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	view := rev.CurrentView()
	if view == nil || view.Diagram.Status != "ok" || len(view.Diagram.Nodes) != 2 || view.Diagram.Nodes[0].Name != "Order" || !view.Diagram.Nodes[1].Muted {
		t.Fatalf("unexpected view: %#v", view)
	}
	if len(view.Diff.Files) != 1 || view.Diff.Files[0].Path != "src/Cart.php" || len(view.Diff.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected diff: %#v", view.Diff)
	}
	if len(view.UnrepresentedFiles) != 0 {
		t.Fatalf("unrepresented: %#v", view.UnrepresentedFiles)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil || res.Outcome == nil || !res.Outcome.Continue {
		t.Fatalf("commit: %#v", res)
	}
	msg := run(t, dir, "log", "-1", "--pretty=%s")
	if msg != "feat: order totals" {
		t.Fatalf("message %q", msg)
	}
	if got := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); got != "src/Cart.php\nsrc/Order.php" && got != "src/Order.php\nsrc/Cart.php" {
		t.Fatalf("files: %q", got)
	}
	if strings.TrimSpace(run(t, dir, "status", "--porcelain")) != "" {
		t.Fatalf("status not clean: %q", run(t, dir, "status", "--porcelain"))
	}
	// A second review in the same turn sees no changes after all were committed.
	if _, rerr := prepare(t, dir, rev.Baseline, &Input{CommitMessage: "again"}, UnavailableProvider{}); rerr == nil || rerr.Code != CodeNoChanges {
		t.Fatalf("expected no_changes after committed baseline, got %#v", rerr)
	}
}

func TestPreExistingUnstagedEditExcludedFromCommit(t *testing.T) {
	dir := initRepo(t)
	original := "<?php\nclass Cart {\n  public function tax() {\n    return 1;\n  }\n\n\n\n\n\n  public function discount() {\n    return 10;\n  }\n}\n"
	commitFile(t, dir, "src/Cart.php", original, "initial")
	// Pre-existing edit before implementation turn.
	pre := strings.Replace(original, "return 1;", "return 2;", 1)
	writeFile(t, filepath.Join(dir, "src/Cart.php"), pre)
	repo, _ := OpenRepo(dir)
	base, err := repo.CaptureBaseline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Implementation edit in a different part of the file.
	impl := strings.Replace(pre, "return 10;", "return 20;", 1)
	writeFile(t, filepath.Join(dir, "src/Cart.php"), impl)
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "fix: discount"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	if len(rev.CurrentView().Diff.Files) != 1 {
		t.Fatalf("diff: %#v", rev.CurrentView().Diff)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil {
		t.Fatalf("commit: %#v", res.Error)
	}
	committed := run(t, dir, "show", "HEAD:src/Cart.php")
	if !strings.Contains(committed, "return 20;") || strings.Contains(committed, "return 2;") {
		t.Fatalf("commit content wrong:\n%s", committed)
	}
	worktree, _ := os.ReadFile(filepath.Join(dir, "src/Cart.php"))
	if !strings.Contains(string(worktree), "return 2;") || !strings.Contains(string(worktree), "return 20;") {
		t.Fatalf("worktree lost edits: %s", worktree)
	}
	diff := run(t, dir, "diff", "--", "src/Cart.php")
	if !strings.Contains(diff, "return 2;") || !strings.Contains(diff, "return 1;") || strings.Contains(diff, "return 20;") {
		t.Fatalf("post-commit unstaged diff wrong:\n%s", diff)
	}
	if staged := run(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("unexpected staged: %q", staged)
	}
}

func TestOverlappingEditsBlocked(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/Cart.php", "<?php\n$a = 1;\n", "initial")
	writeFile(t, filepath.Join(dir, "src/Cart.php"), "<?php\n$a = 2;\n")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "src/Cart.php"), "<?php\n$a = 3;\n")
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "fix: overlap"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error == nil || res.Error.Code != CodeHunkIsolationFailed || res.Error.Continue {
		t.Fatalf("expected isolation failure, got %#v", res)
	}
	if head := run(t, dir, "rev-list", "--count", "HEAD"); head != "1" {
		t.Fatalf("commit happened: %s", head)
	}
}

func TestStagedUnrelatedAndSameFilePreserved(t *testing.T) {
	dir := initRepo(t)
	original := "<?php\nfunction tax() { return 1; }\n\n\n\n\n\nfunction discount() { return 10; }\n"
	commitFile(t, dir, "src/Cart.php", original, "initial")
	commitFile(t, dir, "docs/other.md", "old\n", "docs")
	// Unrelated staged change plus same-file pre-existing staged change.
	writeFile(t, filepath.Join(dir, "docs/other.md"), "new\n")
	run(t, dir, "add", "docs/other.md")
	pre := strings.Replace(original, "return 1;", "return 2;", 1)
	writeFile(t, filepath.Join(dir, "src/Cart.php"), pre)
	run(t, dir, "add", "src/Cart.php")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	impl := strings.Replace(pre, "return 10;", "return 20;", 1)
	writeFile(t, filepath.Join(dir, "src/Cart.php"), impl)
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "fix: cart"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil {
		t.Fatalf("commit: %#v", res.Error)
	}
	if got := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); got != "src/Cart.php" {
		t.Fatalf("committed unrelated: %q", got)
	}
	committed := run(t, dir, "show", "HEAD:src/Cart.php")
	if !strings.Contains(committed, "return 20;") || strings.Contains(committed, "return 2;") {
		t.Fatalf("committed file wrong: %s", committed)
	}
	staged := run(t, dir, "diff", "--cached", "--name-only")
	if staged != "docs/other.md\nsrc/Cart.php" {
		t.Fatalf("staged names: %q", staged)
	}
	stagedDiff := run(t, dir, "diff", "--cached", "--", "src/Cart.php")
	if !strings.Contains(stagedDiff, "return 2;") || strings.Contains(stagedDiff, "return 20;") {
		t.Fatalf("same-file staged preservation wrong:\n%s", stagedDiff)
	}
	if unstaged := run(t, dir, "diff", "--", "src/Cart.php"); unstaged != "" {
		t.Fatalf("unexpected unstaged: %q", unstaged)
	}
}

func TestMultiRoundStaleCancelAndDeliveryFailure(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/A.php", "<?php\n$a=1;\n", "init")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	// 7 code files plus a non-code file; implementation creates/modifies them.
	for _, p := range []string{"src/A.php", "src/B.php", "src/C.php", "src/D.php", "src/E.php", "src/F.php", "src/G.php"} {
		content := "<?php\n" + p + " = 2;\n"
		writeFile(t, filepath.Join(dir, p), content)
	}
	writeFile(t, filepath.Join(dir, "README.md"), "notes\n")
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: seven"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	if len(rev.Rounds) != 2 || rev.Rounds[0].View.Round != 1 || rev.Rounds[0].View.TotalRounds != 2 || len(rev.Rounds[0].View.Diff.Files) != 1 || len(rev.Rounds[1].View.Diff.Files) != 0 {
		t.Fatalf("rounds: %#v", rev.Rounds)
	}
	foundNonCode := false
	for _, u := range rev.Rounds[0].View.UnrepresentedFiles {
		if u.Path == "README.md" && u.Reason == "non_code" {
			foundNonCode = true
		}
	}
	if !foundNonCode {
		t.Fatalf("non-code unrepresented missing: %#v", rev.Rounds[0].View.UnrepresentedFiles)
	}
	res1 := rev.CommitRound(context.Background(), 0)
	if res1.Error != nil || res1.NextView == nil {
		t.Fatalf("round 1: %#v", res1)
	}
	if msg := run(t, dir, "log", "-1", "--pretty=%s"); msg != "feat: seven (round 1/2)" {
		t.Fatalf("round1 message %q", msg)
	}
	if got := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); !strings.Contains(got, "README.md") || !strings.Contains(got, "src/A.php") {
		t.Fatalf("round1 files %q", got)
	}
	// Repeated activation of committed round is ignored.
	if rr := rev.CommitRound(context.Background(), 0); !rr.Ignored || rr.Reason != "already_committed" {
		t.Fatalf("repeat: %#v", rr)
	}
	// Stale detection on round 2.
	writeFile(t, filepath.Join(dir, "src/G.php"), "<?php\n$g = 99;\n")
	stale := rev.CommitRound(context.Background(), 1)
	if stale.Error == nil || stale.Error.Code != CodeReviewStale {
		t.Fatalf("expected stale: %#v", stale)
	}
	// Verify cancellation path keeps earlier commit on a fresh review is
	// covered below by separate repo; here just assert round1 commit remains.
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("unexpected commit count %s", got)
	}
}

func TestCommitFailureRetryAndCancelPreserveEarlier(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/A.php", "<?php\n$a=1;\n", "init")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a=2;\n")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "fix: a"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	failed := rev.CommitRound(context.Background(), 0)
	if failed.Error == nil || failed.Error.Code != CodeCommitFailed {
		t.Fatalf("expected commit_failed: %#v", failed)
	}
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "1" {
		t.Fatalf("commit happened on hook fail: %s", got)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	retry := rev.CommitRound(context.Background(), 0)
	if retry.Error != nil || retry.Outcome == nil {
		t.Fatalf("retry: %#v", retry)
	}

	// Cancel preserves committed round.
	dir2 := initRepo(t)
	commitFile(t, dir2, "src/A.php", "<?php\n$a=1;\n", "init")
	for _, p := range []string{"src/A.php", "src/B.php", "src/C.php", "src/D.php", "src/E.php", "src/F.php"} {
		writeFile(t, filepath.Join(dir2, p), "<?php\n// "+p+"\n")
	}
	repo2, _ := OpenRepo(dir2)
	// Re-capture baseline before creating files properly: use committed initial only.
	base2, _ := repo2.CaptureBaseline(context.Background())
	// Oops files already created before baseline; reset to clean and redo.
	run(t, dir2, "reset", "--hard", "HEAD")
	run(t, dir2, "clean", "-fd")
	base2, _ = repo2.CaptureBaseline(context.Background())
	for _, p := range []string{"src/A.php", "src/B.php", "src/C.php", "src/D.php", "src/E.php", "src/F.php"} {
		writeFile(t, filepath.Join(dir2, p), "<?php\n// "+p+"\n")
	}
	rev2, rerr := prepare(t, dir2, base2, &Input{CommitMessage: "feat: six"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare2: %#v", rerr)
	}
	r1 := rev2.CommitRound(context.Background(), 0)
	if r1.Error != nil || r1.NextView == nil {
		t.Fatalf("round1: %#v", r1)
	}
	cancel := rev2.Cancel()
	if cancel == nil || cancel.Code != CodeReviewCancelled || cancel.Continue {
		t.Fatalf("cancel: %#v", cancel)
	}
	if got := run(t, dir2, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commit count after cancel: %s", got)
	}
}

func TestDiagramFallbackAndFailure(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/Main.php", "<?php\nclass Old {}\n", "init")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "src/Main.php"), "<?php\nclass Old { public $x; }\n")

	// Provider succeeds -> used even with agent diagram present.
	prov := ProviderFunc(func(context.Context, ProviderInput) (*DiagramInput, error) {
		return &DiagramInput{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "Old", Kind: "existing"}}, Relationships: []RelationshipInput{}}, nil
	})
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "x", Diagram: &DiagramInput{Languages: []string{"PHP"}, Classes: []ClassInput{}, Relationships: []RelationshipInput{}}}, prov)
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	if rev.CurrentView().Diagram.Status != "empty" || len(rev.CurrentView().Diagram.Languages) != 1 || rev.CurrentView().Diagram.Languages[0] != "PHP" {
		t.Fatalf("provider failed/empty: %#v", rev.CurrentView().Diagram)
	}

	// Provider unavailable + agent diagram semantic failure -> failed notice.
	bad := &Input{CommitMessage: "x", Diagram: &DiagramInput{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "X", Kind: "new", File: "docs/readme.md"}}, Relationships: []RelationshipInput{}}}
	rev2, rerr := prepare(t, dir, base, bad, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare2: %#v", rerr)
	}
	if rev2.CurrentView().Diagram.Status != "failed" || rev2.CurrentView().Diagram.Message == "" {
		t.Fatalf("expected failed diagram: %#v", rev2.CurrentView().Diagram)
	}
	// Diagram failure never blocks commit.
	if res := rev2.CommitRound(context.Background(), 0); res.Error != nil || res.Outcome == nil {
		t.Fatalf("commit blocked by diagram: %#v", res)
	}
}

type ProviderFunc func(context.Context, ProviderInput) (*DiagramInput, error)

func (f ProviderFunc) Name() string { return "test" }
func (f ProviderFunc) Generate(ctx context.Context, in ProviderInput) (*DiagramInput, error) {
	return f(ctx, in)
}
