package review

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	StatusOpen               = "open"
	StatusCommitted          = "committed"
	StatusCancelled          = "cancelled"
	StatusClosed             = "closed"
	StatusContinuationFailed = "continuation_failed"
	ModeTUI                  = "tui"
)

type Round struct {
	View           RoundView
	CodeChanges    []Change
	NonCodeChanges []Change
	AllChanges     []Change
}

type Review struct {
	ID          string
	Workdir     string
	Repo        *Repo
	Input       *Input
	Baseline    Baseline
	Snapshot    Snapshot
	Fingerprint string
	Rounds      []Round
	Current     int
	Status      string
	Commits     []CommitRecord
	Provider    DiagramProvider
	committed   map[int]bool
}

type PrepareOptions struct {
	Workdir  string
	Baseline Baseline
	Input    *Input
	Provider DiagramProvider
	ReviewID string
	Mode     string
}

type CommitResult struct {
	Outcome  *Outcome
	NextView *RoundView
	Error    *Error
	Ignored  bool
	Reason   string
}

// PrepareReview validates the workdir and input, computes the implementation
// delta, builds all rounds and normalizes each round's diagram.
func PrepareReview(ctx context.Context, opts PrepareOptions) (*Review, *Error) {
	if opts.Input == nil {
		return nil, NewError(CodeValidationError, "input must be an object", map[string]any{"field": "input"})
	}
	if opts.Mode != ModeTUI {
		mode := opts.Mode
		if mode == "" {
			mode = "run"
		}
		return nil, NewError(CodeUnsupportedMode, "review_changes is only available in interactive TUI sessions.", map[string]any{"mode": mode})
	}
	repo, err := OpenRepo(opts.Workdir)
	if err != nil {
		return nil, NewError(CodeNotAGitRepository, "The active workdir is not a git repository.", map[string]any{"workdir": opts.Workdir})
	}
	if opts.Baseline.WorktreeTree == "" {
		// No turn baseline was captured (for example a direct API call).
		// Capture the current state so no pre-existing work is swept into a
		// review without an implementation delta.
		base, berr := repo.CaptureBaseline(ctx)
		if berr != nil {
			return nil, NewError(CodeNotAGitRepository, "Could not read git baseline: "+berr.Error(), map[string]any{"workdir": opts.Workdir})
		}
		opts.Baseline = base
	}
	snap, err := repo.Snapshot(ctx)
	if err != nil {
		return nil, NewError(CodeNotAGitRepository, "Could not read git state: "+err.Error(), map[string]any{"workdir": opts.Workdir})
	}
	changes, err := repo.Delta(ctx, opts.Baseline.WorktreeTree, snap.WorktreeTree)
	if err != nil {
		return nil, NewError(CodeNotAGitRepository, "Could not compute changes: "+err.Error(), map[string]any{"workdir": opts.Workdir})
	}
	for _, ch := range changes {
		if !SafeRelativePath(ch.Path) || (ch.OldPath != "" && !SafeRelativePath(ch.OldPath)) {
			return nil, NewError(CodeValidationError, "Changed path resolves outside the workdir.", map[string]any{"field": "path", "path": ch.Path})
		}
	}
	if len(changes) == 0 {
		return nil, NewError(CodeNoChanges, "No files were created or modified by the current implementation.", map[string]any{"rounds": 0})
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	var codeChanges, nonCodeChanges []Change
	for _, ch := range changes {
		if ClassifyFile(ch.Path, nil) == "code" {
			codeChanges = append(codeChanges, ch)
		} else {
			nonCodeChanges = append(nonCodeChanges, ch)
		}
	}
	var chunks [][]Change
	for i := 0; i < len(codeChanges); i += 5 {
		end := i + 5
		if end > len(codeChanges) {
			end = len(codeChanges)
		}
		chunks = append(chunks, append([]Change(nil), codeChanges[i:end]...))
	}
	if len(chunks) == 0 {
		chunks = [][]Change{{}}
	}
	implementationCodePaths := map[string]bool{}
	for _, ch := range codeChanges {
		if ch.Status != "deleted" {
			implementationCodePaths[ch.Path] = true
		}
	}
	totalRounds := len(chunks)
	rounds := make([]Round, 0, totalRounds)
	for i, roundCode := range chunks {
		roundNonCode := []Change(nil)
		if i == 0 {
			roundNonCode = append([]Change(nil), nonCodeChanges...)
		}
		roundAll := make([]Change, 0, len(roundCode)+len(roundNonCode))
		roundAll = append(roundAll, roundCode...)
		roundAll = append(roundAll, roundNonCode...)
		roundCodePaths := map[string]bool{}
		roundProviderFiles := make([]string, 0, len(roundCode))
		for _, ch := range roundCode {
			roundCodePaths[ch.Path] = true
			if ch.Status != "deleted" {
				roundProviderFiles = append(roundProviderFiles, ch.Path)
			}
		}
		resolved := resolveDiagram(ctx, opts.Provider, opts.Workdir, opts.Baseline.WorktreeTree, snap.WorktreeTree, roundProviderFiles, opts.Input, implementationCodePaths)
		norm := normalizeRoundDiagram(resolved, roundCodePaths)
		diffFiles := make([]DiffFile, 0)
		diffFileSet := map[string]bool{}
		for _, ch := range roundCode {
			if ch.Status == "created" {
				continue
			}
			df := DiffFile{Path: ch.Path, OldPath: ch.OldPath, Binary: ch.Binary}
			if !ch.Binary {
				df.Hunks = append([]Hunk{}, ch.Hunks...)
			} else {
				df.Hunks = []Hunk{}
			}
			diffFiles = append(diffFiles, df)
			diffFileSet[ch.Path] = true
		}
		unrepresented := make([]UnrepresentedFile, 0)
		for _, ch := range roundAll {
			if norm.newClassFiles[ch.Path] || diffFileSet[ch.Path] {
				continue
			}
			reason := "new_without_diagram_node"
			if ClassifyFile(ch.Path, nil) != "code" {
				reason = "non_code"
			}
			unrepresented = append(unrepresented, UnrepresentedFile{
				Path:   ch.Path,
				Change: ch.Status,
				Reason: reason,
			})
		}
		view := RoundView{
			ReviewID:           opts.ReviewID,
			Round:              i + 1,
			TotalRounds:        totalRounds,
			Diagram:            norm.view,
			UnrepresentedFiles: unrepresented,
			Diff: DiffView{
				Mode:  "two_column",
				Files: diffFiles,
			},
			Comment: opts.Input.Comment,
			Commit:  CommitAction{Enabled: true, Label: "Commit"},
		}
		rounds = append(rounds, Round{
			View:           view,
			CodeChanges:    append([]Change(nil), roundCode...),
			NonCodeChanges: append([]Change(nil), roundNonCode...),
			AllChanges:     roundAll,
		})
	}
	return &Review{
		ID:          opts.ReviewID,
		Workdir:     repo.Workdir,
		Repo:        repo,
		Input:       opts.Input,
		Baseline:    opts.Baseline,
		Snapshot:    snap,
		Fingerprint: snap.Fingerprint,
		Rounds:      rounds,
		Current:     0,
		Status:      StatusOpen,
		Provider:    opts.Provider,
		committed:   map[int]bool{},
	}, nil
}

// CurrentView returns a copy of the currently presented round view.
func (r *Review) CurrentView() *RoundView {
	if r == nil || r.Current < 0 || r.Current >= len(r.Rounds) {
		return nil
	}
	v := r.Rounds[r.Current].View
	return &v
}

// ViewFor returns a copy of a specific round view.
func (r *Review) ViewFor(index int) *RoundView {
	if r == nil || index < 0 || index >= len(r.Rounds) {
		return nil
	}
	v := r.Rounds[index].View
	return &v
}

// CommitRound commits the round selected by the developer.
func (r *Review) CommitRound(ctx context.Context, roundIndex int) *CommitResult {
	if r.Status == StatusCommitted || r.committed[roundIndex] {
		return &CommitResult{Ignored: true, Reason: "already_committed"}
	}
	if r.Status != StatusOpen {
		return &CommitResult{Ignored: true, Reason: "review_not_open"}
	}
	if roundIndex != r.Current || roundIndex < 0 || roundIndex >= len(r.Rounds) {
		return &CommitResult{Ignored: true, Reason: "not_current_round"}
	}
	live, err := r.Repo.Snapshot(ctx)
	if err != nil {
		return &CommitResult{Error: NewError(CodeCommitFailed, "Could not inspect working tree: "+err.Error(), map[string]any{"round": roundIndex + 1})}
	}
	if live.Fingerprint != r.Fingerprint {
		seen := map[string]bool{}
		changed := []string{}
		addDelta := func(oldTree, newTree string) {
			if oldTree == "" || newTree == "" || oldTree == newTree || strings.HasPrefix(oldTree, "index:") || strings.HasPrefix(newTree, "index:") {
				return
			}
			changes, derr := r.Repo.Delta(ctx, oldTree, newTree)
			if derr != nil {
				return
			}
			for _, ch := range changes {
				if !seen[ch.Path] {
					seen[ch.Path] = true
					changed = append(changed, ch.Path)
				}
			}
		}
		addDelta(r.Snapshot.WorktreeTree, live.WorktreeTree)
		addDelta(r.Snapshot.IndexTree, live.IndexTree)
		addDelta(r.Snapshot.HeadTree, live.HeadTree)
		sort.Strings(changed)
		r.Status = StatusClosed
		return &CommitResult{Error: NewError(CodeReviewStale, "The working tree changed after this review view was prepared; commit rejected. Call review_changes again to review the updated state.", map[string]any{"round": roundIndex + 1, "changed_paths": changed})}
	}
	round := r.Rounds[roundIndex]
	message := r.Input.CommitMessage
	if len(r.Rounds) > 1 {
		message = fmt.Sprintf("%s (round %d/%d)", message, roundIndex+1, len(r.Rounds))
	}
	hash, err := r.Repo.CommitRound(ctx, CommitOptions{
		Baseline:    r.Baseline,
		CurrentTree: r.Snapshot.WorktreeTree,
		HeadCommit:  r.Snapshot.HeadCommit,
		HeadTree:    r.Snapshot.HeadTree,
		Changes:     round.AllChanges,
		Message:     message,
	})
	if err != nil {
		var iso *IsolationError
		if errors.As(err, &iso) {
			files := iso.Files
			if len(files) == 0 {
				for _, ch := range round.AllChanges {
					files = append(files, ch.Path)
				}
			}
			return &CommitResult{Error: NewError(CodeHunkIsolationFailed, "Implementation hunks overlap pre-existing edits in "+strings.Join(files, ", ")+"; commit blocked.", map[string]any{"files": files})}
		}
		var ce *CommitError
		if errors.As(err, &ce) {
			details := map[string]any{"round": roundIndex + 1}
			if ce.Exit > 0 {
				details["exit_code"] = ce.Exit
			}
			return &CommitResult{Error: NewError(CodeCommitFailed, ce.Message, details)}
		}
		return &CommitResult{Error: NewError(CodeCommitFailed, err.Error(), map[string]any{"round": roundIndex + 1})}
	}
	files := make([]string, 0, len(round.AllChanges))
	for _, ch := range round.AllChanges {
		files = append(files, ch.Path)
	}
	sort.Strings(files)
	record := CommitRecord{Round: roundIndex + 1, TotalRounds: len(r.Rounds), Hash: hash, Files: files}
	r.Commits = append(r.Commits, record)
	r.committed[roundIndex] = true

	// Advance the turn baseline only for committed paths so subsequent
	// reviews in the same turn or after cancellation do not re-commit them.
	if newBase, uerr := r.Repo.UpdateTreePaths(ctx, r.Baseline.WorktreeTree, r.Snapshot.WorktreeTree, RepoPathsForChanges(round.AllChanges)); uerr == nil {
		r.Baseline.WorktreeTree = newBase
	}
	if nextSnap, serr := r.Repo.Snapshot(ctx); serr == nil {
		r.Snapshot = nextSnap
		r.Fingerprint = nextSnap.Fingerprint
	}
	if roundIndex+1 >= len(r.Rounds) {
		r.Status = StatusCommitted
		commits := append([]CommitRecord(nil), r.Commits...)
		return &CommitResult{Outcome: &Outcome{Status: "committed", Continue: true, Commits: commits}}
	}
	r.Current = roundIndex + 1
	return &CommitResult{NextView: r.CurrentView()}
}

// Cancel marks the review cancelled without touching already-committed rounds.
func (r *Review) Cancel() *Error {
	if r == nil || r.Status == StatusCommitted {
		return nil
	}
	if r.Status != StatusCancelled {
		r.Status = StatusCancelled
	}
	rounds := make([]int, 0, len(r.Commits))
	for _, c := range r.Commits {
		rounds = append(rounds, c.Round)
	}
	return NewError(CodeReviewCancelled, "Review cancelled by user or session interrupt.", map[string]any{"committed_rounds": rounds})
}

// Outcome returns the successful outcome once all rounds are committed.
func (r *Review) Outcome() *Outcome {
	if r == nil || r.Status != StatusCommitted {
		return nil
	}
	return &Outcome{Status: "committed", Continue: true, Commits: append([]CommitRecord(nil), r.Commits...)}
}

// ContinuationFailure builds the explicit EX-08 failure envelope.
func (r *Review) ContinuationFailure() *ContinuationDeliveryFailure {
	return &ContinuationDeliveryFailure{
		Status:   "error",
		Continue: false,
		Code:     CodeContinuationDeliveryFailed,
		Message:  "All rounds committed successfully, but continuation permission could not be delivered to the agent session.",
		Details: ContinuationFailureDetails{
			ReviewID:           r.ID,
			AllRoundsCommitted: true,
			Commits:            append([]CommitRecord(nil), r.Commits...),
			RecoveryRequired:   true,
		},
	}
}

// AtWidth copies a round view and selects the diff mode for available content
// width: two columns at >=100, single-column removed/added pairs below 100.
func (v RoundView) AtWidth(availableWidth int) RoundView {
	out := v
	if availableWidth < 100 {
		out.Diff.Mode = "single_column"
	} else {
		out.Diff.Mode = "two_column"
	}
	return out
}
