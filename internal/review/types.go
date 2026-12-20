package review

import "fmt"

// Error codes from the approved visual-change-review contract v1.
const (
	CodeValidationError            = "validation_error"
	CodeUnsupportedMode            = "unsupported_mode"
	CodeNotAGitRepository          = "not_a_git_repository"
	CodeNoChanges                  = "no_changes"
	CodeReviewInProgress           = "review_in_progress"
	CodeReviewStale                = "review_stale"
	CodeHunkIsolationFailed        = "hunk_isolation_failed"
	CodeCommitFailed               = "commit_failed"
	CodeReviewCancelled            = "review_cancelled"
	CodeContinuationDeliveryFailed = "continuation_delivery_failed"
	CodeDiagramFailed              = "diagram_failed"
)

// Error is the structured error envelope returned by review_changes.
type Error struct {
	Status   string         `json:"status"`
	Continue bool           `json:"continue"`
	Code     string         `json:"code"`
	Message  string         `json:"message"`
	Details  map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// NewError builds a contract error envelope. All review errors keep
// continue=false so permission is never granted by an error.
func NewError(code, message string, details map[string]any) *Error {
	return &Error{
		Status:   "error",
		Continue: false,
		Code:     code,
		Message:  message,
		Details:  details,
	}
}

// Input is the validated review_changes tool input.
type Input struct {
	CommitMessage string        `json:"commit_message"`
	Comment       string        `json:"comment,omitempty"`
	Diagram       *DiagramInput `json:"diagram,omitempty"`
}

type DiagramInput struct {
	Languages     []string            `json:"languages"`
	Classes       []ClassInput        `json:"classes"`
	Relationships []RelationshipInput `json:"relationships"`
}

type ClassInput struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	File       string   `json:"file,omitempty"`
	Details    []string `json:"details,omitempty"`
	DetailsSet bool     `json:"-"`
}

type RelationshipInput struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Kind  string `json:"kind,omitempty"`
	Label string `json:"label,omitempty"`
}

// UnrepresentedFile is a changed file that appears neither in the diagram's
// new-class file set nor in the diff file list.
type UnrepresentedFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Reason string `json:"reason"`
}

// Hunk contains removed and added lines without diff prefixes, in file order.
type Hunk struct {
	Removed []string `json:"removed"`
	Added   []string `json:"added"`
}

type DiffFile struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Binary  bool   `json:"binary,omitempty"`
	Hunks   []Hunk `json:"hunks"`
}

type DiffView struct {
	Mode  string     `json:"mode"`
	Files []DiffFile `json:"files"`
}

type DiagramNode struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Details []string `json:"details,omitempty"`
	Muted   bool     `json:"muted"`
}

type DiagramRelationship struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Kind  string `json:"kind,omitempty"`
	Label string `json:"label,omitempty"`
}

type DiagramView struct {
	Status        string                `json:"status"`
	Languages     []string              `json:"languages"`
	Nodes         []DiagramNode         `json:"nodes"`
	Relationships []DiagramRelationship `json:"relationships"`
	Message       string                `json:"message,omitempty"`
}

type CommitAction struct {
	Enabled bool   `json:"enabled"`
	Label   string `json:"label"`
}

type RoundView struct {
	ReviewID           string              `json:"review_id"`
	Round              int                 `json:"round"`
	TotalRounds        int                 `json:"total_rounds"`
	Diagram            DiagramView         `json:"diagram"`
	UnrepresentedFiles []UnrepresentedFile `json:"unrepresented_files"`
	Diff               DiffView            `json:"diff"`
	Comment            string              `json:"comment,omitempty"`
	Commit             CommitAction        `json:"commit"`
}

// CommitRecord describes one committed round.
type CommitRecord struct {
	Round       int      `json:"round"`
	TotalRounds int      `json:"total_rounds"`
	Hash        string   `json:"hash"`
	Files       []string `json:"files"`
}

// Outcome is the successful final review_changes tool result.
type Outcome struct {
	Status   string         `json:"status"`
	Continue bool           `json:"continue"`
	Commits  []CommitRecord `json:"commits"`
}

type ContinuationFailureDetails struct {
	ReviewID           string         `json:"review_id"`
	AllRoundsCommitted bool           `json:"all_rounds_committed"`
	Commits            []CommitRecord `json:"commits"`
	RecoveryRequired   bool           `json:"recovery_required"`
}

type ContinuationDeliveryFailure struct {
	Status   string                     `json:"status"`
	Continue bool                       `json:"continue"`
	Code     string                     `json:"code"`
	Message  string                     `json:"message"`
	Details  ContinuationFailureDetails `json:"details"`
}

// Result is the union returned to the agent by the review_changes tool.
type Result map[string]any

// Baseline captures the worktree, index and HEAD at the start of a turn.
type Baseline struct {
	WorktreeTree string `json:"worktree_tree"`
	IndexTree    string `json:"index_tree"`
	HeadTree     string `json:"head_tree"`
	HeadCommit   string `json:"head_commit,omitempty"`
}

// Snapshot captures a live repository state for stale detection and delta
// computation.
type Snapshot struct {
	WorktreeTree string `json:"worktree_tree"`
	IndexTree    string `json:"index_tree"`
	HeadTree     string `json:"head_tree"`
	HeadCommit   string `json:"head_commit,omitempty"`
	Fingerprint  string `json:"fingerprint"`
}

// Change is one file-level delta between baseline and current worktree.
type Change struct {
	Path        string `json:"path"` // relative to workdir
	OldPath     string `json:"old_path,omitempty"`
	RepoPath    string `json:"repo_path"`
	RepoOldPath string `json:"repo_old_path,omitempty"`
	Status      string `json:"status"` // created, modified, deleted, renamed
	Binary      bool   `json:"binary,omitempty"`
	Hunks       []Hunk `json:"hunks,omitempty"`
}
