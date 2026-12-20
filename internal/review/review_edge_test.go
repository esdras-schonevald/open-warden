package review

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOnlyNonCodeChangesSingleRoundAndJSONArrays(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "README.md", "old\n", "initial")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "README.md"), "new\n")
	writeFile(t, filepath.Join(dir, "config.yaml"), "a: 1\n")
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "docs: update"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	view := rev.CurrentView()
	if view.TotalRounds != 1 || len(view.Diff.Files) != 0 || len(view.UnrepresentedFiles) != 2 {
		t.Fatalf("unexpected non-code view: %#v", view)
	}
	if view.UnrepresentedFiles[0].Path != "README.md" || view.UnrepresentedFiles[0].Reason != "non_code" || view.UnrepresentedFiles[1].Path != "config.yaml" || view.UnrepresentedFiles[1].Reason != "non_code" {
		t.Fatalf("unrepresented order/reason wrong: %#v", view.UnrepresentedFiles)
	}
	if view.Diagram.Status != "failed" || view.Diagram.Nodes == nil || view.Diagram.Relationships == nil || view.Diagram.Languages == nil {
		t.Fatalf("failed diagram arrays should be non-nil: %#v", view.Diagram)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	diff, _ := decoded["diff"].(map[string]any)
	if files, ok := diff["files"].([]any); !ok || len(files) != 0 {
		t.Fatalf("diff.files should encode as []: %s", raw)
	}
	if unrep, ok := decoded["unrepresented_files"].([]any); !ok || len(unrep) != 2 {
		t.Fatalf("unrepresented_files should encode as array: %s", raw)
	}
	res := rev.CommitRound(context.Background(), 0)
	if res.Error != nil || res.Outcome == nil || !res.Outcome.Continue {
		t.Fatalf("non-code commit: %#v", res)
	}
	got := res.Outcome.Commits[0].Files
	if len(got) != 2 || got[0] != "README.md" || got[1] != "config.yaml" {
		t.Fatalf("non-code commit files = %v", got)
	}

	// A hunk with only removed lines still encodes both arrays.
	deletion := Hunk{Removed: []string{"gone"}, Added: []string{}}
	raw, _ = json.Marshal(deletion)
	decoded = nil
	_ = json.Unmarshal(raw, &decoded)
	if _, ok := decoded["removed"].([]any); !ok {
		t.Fatalf("removed should be array: %s", raw)
	}
	if _, ok := decoded["added"].([]any); !ok {
		t.Fatalf("added should be array: %s", raw)
	}
}

func TestDeltaHunksHaveNonNilArrays(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "src/A.php", "one\n", "initial")
	commitFile(t, dir, "src/B.php", "old\n", "initial b")
	repo, _ := OpenRepo(dir)
	base, _ := repo.CaptureBaseline(context.Background())
	writeFile(t, filepath.Join(dir, "src/A.php"), "two\n")
	if err := os.Remove(filepath.Join(dir, "src/B.php")); err != nil {
		t.Fatal(err)
	}
	rev, rerr := prepare(t, dir, base, &Input{CommitMessage: "fix: hunks"}, UnavailableProvider{})
	if rerr != nil {
		t.Fatalf("prepare: %#v", rerr)
	}
	for _, f := range rev.CurrentView().Diff.Files {
		if f.Hunks == nil {
			t.Fatalf("nil hunks for %s", f.Path)
		}
		for _, h := range f.Hunks {
			if h.Removed == nil || h.Added == nil {
				t.Fatalf("nil hunk arrays for %s: %#v", f.Path, h)
			}
		}
	}
}
