package review

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareErrorPathsAndAtWidth(t *testing.T) {
	if _, err := PrepareReview(context.Background(), PrepareOptions{Workdir: t.TempDir(), Mode: ModeTUI}); err == nil || err.Code != CodeValidationError {
		t.Fatalf("nil input: %#v", err)
	}
	if _, err := PrepareReview(context.Background(), PrepareOptions{Workdir: t.TempDir(), Mode: "run", Input: &Input{CommitMessage: "x"}}); err == nil || err.Code != CodeUnsupportedMode || err.Continue {
		t.Fatalf("unsupported mode: %#v", err)
	}
	if _, err := PrepareReview(context.Background(), PrepareOptions{Workdir: t.TempDir(), Mode: ModeTUI, Input: &Input{CommitMessage: "x"}}); err == nil || err.Code != CodeNotAGitRepository || err.Continue {
		t.Fatalf("non-git: %#v", err)
	}
	dir := initRepo(t)
	if _, err := PrepareReview(context.Background(), PrepareOptions{Workdir: dir, Mode: ModeTUI, Input: &Input{CommitMessage: "x"}}); err == nil || err.Code != CodeNoChanges {
		t.Fatalf("no changes: %#v", err)
	}
	v := RoundView{}
	if v.AtWidth(99).Diff.Mode != "single_column" || v.AtWidth(100).Diff.Mode != "two_column" {
		t.Fatalf("AtWidth threshold wrong: 99=%s 100=%s", v.AtWidth(99).Diff.Mode, v.AtWidth(100).Diff.Mode)
	}
}

func TestPathSafetyAndDiagramShapeValidation(t *testing.T) {
	for _, p := range []string{"", "/abs", "../escape", "a/../b", "a//b", "C:drive", "./x"} {
		if SafeRelativePath(p) {
			t.Fatalf("unsafe path accepted: %q", p)
		}
	}
	for _, p := range []string{"src/A.php", "README.md", "scripts/migrate.sh", "a/b/c.txt"} {
		if !SafeRelativePath(p) {
			t.Fatalf("safe path rejected: %q", p)
		}
	}
	if got, ok := NormalizeRelativePath("./src/A.php"); !ok || got != "src/A.php" {
		t.Fatalf("normalize: %q %v", got, ok)
	}
	if _, ok := NormalizeRelativePath("./../x"); ok {
		t.Fatal("normalize accepted escaping path")
	}
	if got := ClassifyFile("src/A.phtml", nil); got != "code" {
		t.Fatalf("unknown ext should default to code, got %s", got)
	}
	if got := ClassifyFile("docs/README.md", nil); got != "non_code" {
		t.Fatalf("md should be non_code, got %s", got)
	}
	if got := ClassifyFile("script", []byte("#!/bin/sh\necho hi\n")); got != "code" {
		t.Fatalf("shebang should be code, got %s", got)
	}
	if got := ClassifyFile("query.sql", nil); got != "code" {
		t.Fatalf("sql should be code, got %s", got)
	}
}

func TestRenameDeletionBinaryDiffAndCommit(t *testing.T) {
	dir := initRepo(t)
	oldContent := "<?php\nclass Old {\n  function a() { return 1; }\n  function b() { return 2; }\n  function c() { return 3; }\n  function d() { return 4; }\n  function e() { return 5; }\n  function f() { return 6; }\n}\n"
	commitFile(t, dir, "src/Old.php", oldContent, "initial")
	commitFile(t, dir, "src/Delete.php", "<?php\n// gone line\n", "delete target")
	writeFile(t, filepath.Join(dir, "assets/logo.bin"), string([]byte{0, 1, 2, 3, 4}))
	run(t, dir, "add", "assets/logo.bin")
	run(t, dir, "commit", "-q", "-m", "binary")

	repo, err := OpenRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, err := repo.CaptureBaseline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "src/Old.php"), filepath.Join(dir, "src/New.php")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "src/New.php"), strings.Replace(oldContent, "return 1;", "return 10;", 1))
	if err := os.Remove(filepath.Join(dir, "src/Delete.php")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "assets/logo.bin"), string([]byte{0, 1, 2, 9, 4}))
	writeFile(t, filepath.Join(dir, "src/Created.php"), "<?php\nclass Created {}\n")
	writeFile(t, filepath.Join(dir, "docs/notes.md"), "notes\n")

	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: variants"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	view := rev.CurrentView()
	if view.Diagram.Status != "failed" {
		t.Fatalf("diagram should fail without blocking: %#v", view.Diagram)
	}
	byPath := map[string]DiffFile{}
	for _, f := range view.Diff.Files {
		byPath[f.Path] = f
	}
	if _, ok := byPath["src/Created.php"]; ok {
		t.Fatalf("created file leaked into diff: %#v", view.Diff.Files)
	}
	bin, ok := byPath["assets/logo.bin"]
	if !ok || !bin.Binary || len(bin.Hunks) != 0 {
		t.Fatalf("binary diff wrong: %#v", bin)
	}
	ren, ok := byPath["src/New.php"]
	if !ok || ren.OldPath != "src/Old.php" || len(ren.Hunks) == 0 {
		t.Fatalf("rename diff wrong: %#v", ren)
	}
	del, ok := byPath["src/Delete.php"]
	if !ok || len(del.Hunks) == 0 || len(del.Hunks[0].Removed) == 0 {
		t.Fatalf("deletion diff wrong: %#v", del)
	}
	unrep := map[string]string{}
	for _, u := range view.UnrepresentedFiles {
		unrep[u.Path] = u.Reason
	}
	if unrep["src/Created.php"] != "new_without_diagram_node" || unrep["docs/notes.md"] != "non_code" {
		t.Fatalf("unrepresented wrong: %#v", view.UnrepresentedFiles)
	}

	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil || res.Outcome == nil || !res.Outcome.Continue {
		t.Fatalf("commit variants: %#v", res)
	}
	if status := strings.TrimSpace(run(t, dir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree not clean after commit: %q", status)
	}
	tree := run(t, dir, "ls-tree", "-r", "--name-only", "HEAD")
	for _, gone := range []string{"src/Old.php", "src/Delete.php"} {
		if strings.Contains(tree, gone) {
			t.Fatalf("deleted/renamed old path still in commit: %v", tree)
		}
	}
	for _, want := range []string{"src/New.php", "src/Created.php", "docs/notes.md", "assets/logo.bin"} {
		if !strings.Contains(tree, want) {
			t.Fatalf("path %s missing from commit tree:\n%s", want, tree)
		}
	}
	blob := runBytes(t, dir, "cat-file", "blob", "HEAD:assets/logo.bin")
	if !bytes.Equal(blob, []byte{0, 1, 2, 9, 4}) {
		t.Fatalf("binary commit content wrong: %v", blob)
	}
}

func runBytes(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func TestMultiRoundOutcomeMessagesAndIdempotency(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/A.php", "<?php\n$a = 1;\n", "initial")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 2;\n")
	for _, name := range []string{"B", "C", "D", "E", "F"} {
		writeFile(t, filepath.Join(dir, "src/"+name+".php"), "<?php\nclass "+name+" {}\n")
	}
	writeFile(t, filepath.Join(dir, "README.md"), "docs\n")
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: six files"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	if len(rev.Rounds) != 2 {
		t.Fatalf("rounds = %d, want 2", len(rev.Rounds))
	}
	r1 := rev.CommitRound(context.Background(), 0)
	if r1.Error != nil || r1.NextView == nil || r1.NextView.Round != 2 {
		t.Fatalf("round1: %#v", r1)
	}
	if msg := run(t, dir, "log", "-1", "--pretty=%s"); msg != "feat: six files (round 1/2)" {
		t.Fatalf("round1 message = %q", msg)
	}
	r1files := run(t, dir, "show", "--name-only", "--pretty=", "HEAD")
	for _, want := range []string{"src/A.php", "src/B.php", "src/C.php", "src/D.php", "src/E.php", "README.md"} {
		if !strings.Contains(r1files, want) {
			t.Fatalf("round1 missing %s: %q", want, r1files)
		}
	}
	if strings.Contains(r1files, "src/F.php") {
		t.Fatalf("round1 swept round2 file: %q", r1files)
	}
	r2 := rev.CommitRound(context.Background(), 1)
	if r2.Error != nil || r2.Outcome == nil || !r2.Outcome.Continue || len(r2.Outcome.Commits) != 2 {
		t.Fatalf("round2 outcome: %#v", r2)
	}
	wantRound1Files := []string{"README.md", "src/A.php", "src/B.php", "src/C.php", "src/D.php", "src/E.php"}
	if got := r2.Outcome.Commits[0].Files; strings.Join(got, ",") != strings.Join(wantRound1Files, ",") {
		t.Fatalf("round1 outcome files = %v, want %v", got, wantRound1Files)
	}
	if got := r2.Outcome.Commits[1].Files; len(got) != 1 || got[0] != "src/F.php" {
		t.Fatalf("round2 outcome files = %v", got)
	}
	if msg := run(t, dir, "log", "-1", "--pretty=%s"); msg != "feat: six files (round 2/2)" {
		t.Fatalf("round2 message = %q", msg)
	}
	if files := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); files != "src/F.php" {
		t.Fatalf("round2 files = %q", files)
	}
	if rr := rev.CommitRound(context.Background(), 1); !rr.Ignored || rr.Reason != "already_committed" {
		t.Fatalf("repeat final commit: %#v", rr)
	}
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "3" {
		t.Fatalf("commit count = %s, want 3", got)
	}
	if _, rerr := prepare(t, dir, rev.Baseline, &Input{CommitMessage: "again"}, UnavailableProvider{}); rerr == nil || rerr.Code != CodeNoChanges {
		t.Fatalf("expected no_changes after both rounds, got %#v", rerr)
	}
}

func TestPreexistingStagedDeletionPreservedWhenImplementationDeletesFile(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/impl.php", "<?php\n// impl\n", "impl")
	commitFile(t, dir, "src/user.php", "<?php\n// user\n", "user")
	if err := os.Remove(filepath.Join(dir, "src/user.php")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "-A", "src/user.php")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	if err := os.Remove(filepath.Join(dir, "src/impl.php")); err != nil {
		t.Fatal(err)
	}
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "refactor: remove impl"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil || res.Outcome == nil {
		t.Fatalf("commit delete: %#v", res)
	}
	if files := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); files != "src/impl.php" {
		t.Fatalf("committed files = %q, want only src/impl.php", files)
	}
	tree := run(t, dir, "ls-tree", "-r", "--name-only", "HEAD")
	if strings.Contains(tree, "src/impl.php") || !strings.Contains(tree, "src/user.php") {
		t.Fatalf("commit tree wrong:\n%s", tree)
	}
	if staged := run(t, dir, "diff", "--cached", "--name-only"); staged != "src/user.php" {
		t.Fatalf("staged deletion not preserved: %q", staged)
	}
}

func TestDiagramProviderPrecedenceAndRelevance(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/Old.php", "<?php\nclass Old {}\n", "old")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	for i := 1; i <= 5; i++ {
		name := string(rune('a' + i - 1))
		writeFile(t, filepath.Join(dir, "src/"+name+".php"), "<?php\nclass "+strings.ToUpper(name)+" {}\n")
	}
	writeFile(t, filepath.Join(dir, "src/z.php"), "<?php\nclass Z {}\n")

	agentDiagram := &DiagramInput{
		Languages: []string{"PHP"},
		Classes: []ClassInput{
			{Name: "AgentClass", Kind: "new", File: "src/a.php", Details: []string{"id: int"}, DetailsSet: true},
			{Name: "Old", Kind: "existing"},
		},
		Relationships: []RelationshipInput{{From: "AgentClass", To: "Old", Kind: "dependency"}},
	}
	// Provider valid wins over agent diagram, and only round-relevant new
	// classes/related existing classes are shown.
	provider := ProviderFunc(func(context.Context, ProviderInput) (*DiagramInput, error) {
		return &DiagramInput{
			Languages: []string{"PHP"},
			Classes: []ClassInput{
				{Name: "Z", Kind: "new", File: "src/z.php", Details: []string{"run(): void"}, DetailsSet: true},
				{Name: "Old", Kind: "existing"},
				{Name: "Unrelated", Kind: "existing"},
			},
			Relationships: []RelationshipInput{{From: "Z", To: "Old", Kind: "inheritance"}},
		}, nil
	})
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: provider", Diagram: agentDiagram}, provider)
	if rerr != nil {
		t.Fatalf("prepare provider: %#v", rerr)
	}
	if len(rev.Rounds) != 2 {
		t.Fatalf("rounds = %d", len(rev.Rounds))
	}
	if rev.Rounds[0].View.Diagram.Status != "empty" {
		t.Fatalf("round1 should be empty: %#v", rev.Rounds[0].View.Diagram)
	}
	d2 := rev.Rounds[1].View.Diagram
	if d2.Status != "ok" || len(d2.Nodes) != 2 || d2.Nodes[0].Name != "Z" || d2.Nodes[1].Name != "Old" || !d2.Nodes[1].Muted {
		t.Fatalf("round2 provider diagram wrong: %#v", d2)
	}
	if len(d2.Relationships) != 1 || d2.Relationships[0].From != "Z" {
		t.Fatalf("round2 provider relationships wrong: %#v", d2.Relationships)
	}

	// Invalid deterministic provider falls back to the agent diagram.
	invalidProvider := ProviderFunc(func(context.Context, ProviderInput) (*DiagramInput, error) {
		return &DiagramInput{
			Languages:     []string{"PHP"},
			Classes:       []ClassInput{{Name: "Bad", Kind: "new", File: "src/does-not-exist.php", Details: []string{}}},
			Relationships: []RelationshipInput{},
		}, nil
	})
	revAgent, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: agent fallback", Diagram: agentDiagram}, invalidProvider)
	if rerr != nil {
		t.Fatalf("prepare agent fallback: %#v", rerr)
	}
	if revAgent.Rounds[0].View.Diagram.Status != "ok" || revAgent.Rounds[0].View.Diagram.Nodes[0].Name != "AgentClass" {
		t.Fatalf("agent fallback not used: %#v", revAgent.Rounds[0].View.Diagram)
	}
	if len(revAgent.Rounds[0].View.Diagram.Nodes) != 2 || revAgent.Rounds[0].View.Diagram.Nodes[1].Name != "Old" || !revAgent.Rounds[0].View.Diagram.Nodes[1].Muted {
		t.Fatalf("agent fallback nodes wrong: %#v", revAgent.Rounds[0].View.Diagram.Nodes)
	}

	// Provider errors also fall back to the agent diagram.
	errProvider := ProviderFunc(func(context.Context, ProviderInput) (*DiagramInput, error) {
		return nil, errors.New("provider exploded")
	})
	revErrProvider, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: fallback error", Diagram: agentDiagram}, errProvider)
	if rerr != nil {
		t.Fatalf("prepare provider error: %#v", rerr)
	}
	if revErrProvider.Rounds[0].View.Diagram.Status != "ok" || revErrProvider.Rounds[0].View.Diagram.Nodes[0].Name != "AgentClass" {
		t.Fatalf("provider error fallback wrong: %#v", revErrProvider.Rounds[0].View.Diagram)
	}

	// No valid diagram falls back to an explicit failure notice, non-blocking.
	badDiagrams := []*DiagramInput{
		{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "X", Kind: "new", File: "docs/README.md", Details: []string{}}}, Relationships: []RelationshipInput{}},
		{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "Old", Kind: "existing", Details: []string{"nope"}, DetailsSet: true}}, Relationships: []RelationshipInput{}},
		{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "X", Kind: "new", File: "src/a.php"}, {Name: "X", Kind: "existing"}}, Relationships: []RelationshipInput{}},
		{Languages: []string{"PHP"}, Classes: []ClassInput{{Name: "X", Kind: "new", File: "src/a.php"}}, Relationships: []RelationshipInput{{From: "X", To: "Missing"}}},
	}
	for i, bd := range badDiagrams {
		rv, rerr := prepare(t, dir, base, &Input{CommitMessage: "feat: bad", Diagram: bd}, UnavailableProvider{})
		if rerr != nil {
			t.Fatalf("bad diagram %d should be non-blocking: %#v", i, rerr)
		}
		if rv.Rounds[0].View.Diagram.Status != "failed" || rv.Rounds[0].View.Diagram.Message == "" {
			t.Fatalf("bad diagram %d not failed: %#v", i, rv.Rounds[0].View.Diagram)
		}
	}
}

func TestWorkdirSubdirectoryFiltersChangesAndCommit(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "sub/src/A.php", "<?php\n$a = 1;\n", "init sub")
	commitFile(t, dir, "other/O.php", "<?php\n$o = 1;\n", "init other")
	sub := filepath.Join(dir, "sub")
	repo, err := OpenRepo(sub)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Prefix != "sub" {
		t.Fatalf("prefix = %q", repo.Prefix)
	}
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(sub, "src/A.php"), "<?php\n$a = 2;\n")
	writeFile(t, filepath.Join(dir, "other/O.php"), "<?php\n$o = 2;\n")
	rev, rerr := PrepareReview(context.Background(), PrepareOptions{
		Workdir: sub, Baseline: base, Input: &Input{CommitMessage: "fix: sub only"}, Provider: UnavailableProvider{}, ReviewID: "rev_sub", Mode: ModeTUI,
	})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	view := rev.CurrentView()
	if len(view.Diff.Files) != 1 || view.Diff.Files[0].Path != "src/A.php" {
		t.Fatalf("workdir filter wrong: %#v", view.Diff.Files)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil || res.Outcome == nil {
		t.Fatalf("commit: %#v", res)
	}
	if files := run(t, dir, "show", "--name-only", "--pretty=", "HEAD"); files != "sub/src/A.php" {
		t.Fatalf("committed = %q", files)
	}
	status := run(t, dir, "status", "--porcelain")
	if !strings.Contains(status, "other/O.php") {
		t.Fatalf("change outside workdir was swept: %q", status)
	}
}

func TestContinuationFailureEnvelope(t *testing.T) {
	rev := &Review{ID: "rev_x", Commits: []CommitRecord{{Round: 1, TotalRounds: 1, Hash: "abc", Files: []string{"src/A.php"}}}}
	f := rev.ContinuationFailure()
	if f.Status != "error" || f.Continue || f.Code != CodeContinuationDeliveryFailed {
		t.Fatalf("envelope headline wrong: %#v", f)
	}
	if f.Details.ReviewID != "rev_x" || !f.Details.AllRoundsCommitted || !f.Details.RecoveryRequired || len(f.Details.Commits) != 1 {
		t.Fatalf("envelope details wrong: %#v", f.Details)
	}
}
