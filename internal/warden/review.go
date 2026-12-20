package warden

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/review"
)

func encodeReviewPayload(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"status":"error","continue":false,"code":"validation_error","message":"could not encode review result"}`
	}
	return string(b)
}

func (s *Session) captureTurnBaseline(ctx context.Context, reset bool) {
	workdir := s.Workdir()
	repo, err := review.OpenRepo(workdir)
	if err != nil {
		return
	}
	base, err := repo.CaptureBaseline(ctx)
	if err != nil {
		return
	}
	s.reviewMu.Lock()
	if reset || !s.reviewBaselineSet {
		s.reviewBase = base
		s.reviewBaselineSet = true
	}
	s.reviewMu.Unlock()
}

func (s *Session) reviewDiagramProvider() review.DiagramProvider {
	if s.Runner != nil && s.Runner.ReviewProvider != nil {
		return s.Runner.ReviewProvider
	}
	s.reviewMu.Lock()
	p := s.reviewProvider
	s.reviewMu.Unlock()
	if p != nil {
		return p
	}
	return review.UnavailableProvider{}
}

func (s *Session) replyReviewPayload(ctx context.Context, sessionID, formID string, payload any) error {
	if strings.TrimSpace(formID) == "" {
		return errors.New("missing review form id")
	}
	if sessionID == "" {
		sessionID = s.ID
	}
	rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.server.ReplyForm(rctx, sessionID, formID, map[string]any{"review": encodeReviewPayload(payload)})
}

func (s *Session) replyReviewError(ctx context.Context, sessionID, formID string, rerr *review.Error) {
	if rerr == nil {
		return
	}
	if err := s.replyReviewPayload(ctx, sessionID, formID, rerr); err != nil {
		s.emit(SessionEvent{Kind: EventNotice, Text: "review result delivery failed: " + err.Error()})
	}
}

func (s *Session) handleReviewFormCreated(formID, formSessionID string, metadata map[string]any) {
	raw := []byte("{}")
	if metadata != nil {
		if v, ok := metadata["input"]; ok && v != nil {
			if b, err := json.Marshal(v); err == nil {
				raw = b
			}
		}
	}
	input, verr := review.ParseInput(raw)
	if verr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.replyReviewError(ctx, formSessionID, formID, verr)
		return
	}

	s.reviewMu.Lock()
	if s.reviewActive != nil {
		existing := s.reviewActive.ID
		s.reviewMu.Unlock()
		err := review.NewError(review.CodeReviewInProgress, "Another review is already active in this session.", map[string]any{"review_id": existing})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.replyReviewError(ctx, formSessionID, formID, err)
		return
	}
	baseline := s.reviewBase
	baselineSet := s.reviewBaselineSet
	s.reviewSeq++
	reviewID := fmt.Sprintf("rev_%d", s.reviewSeq)
	s.reviewMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	opts := review.PrepareOptions{
		Workdir:  s.Workdir(),
		Baseline: baseline,
		Input:    input,
		Provider: s.reviewDiagramProvider(),
		ReviewID: reviewID,
		Mode:     review.ModeTUI,
	}
	if !baselineSet {
		// PrepareReview will capture current state as baseline, yielding
		// no_changes when no turn baseline exists. This keeps the tool safe
		// when invoked outside a normal Send cycle.
		opts.Baseline = review.Baseline{}
	}
	rv, perr := review.PrepareReview(ctx, opts)
	if perr != nil {
		s.replyReviewError(ctx, formSessionID, formID, perr)
		return
	}
	s.reviewMu.Lock()
	if s.reviewActive != nil {
		existing := s.reviewActive.ID
		s.reviewMu.Unlock()
		err := review.NewError(review.CodeReviewInProgress, "Another review is already active in this session.", map[string]any{"review_id": existing})
		s.replyReviewError(ctx, formSessionID, formID, err)
		return
	}
	s.reviewActive = rv
	s.reviewFormID = formID
	s.reviewFormSessionID = formSessionID
	s.reviewMu.Unlock()

	if formSessionID == "" {
		formSessionID = s.ID
	}
	s.emit(SessionEvent{Kind: EventInteraction, Interaction: &Interaction{
		ID:        formID,
		SessionID: formSessionID,
		Kind:      "review_changes",
		Title:     "Review changes",
		Review:    rv.CurrentView(),
	}})
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Session) updateSessionBaseline(rv *review.Review) {
	if rv == nil {
		return
	}
	s.reviewMu.Lock()
	s.reviewBase.WorktreeTree = rv.Baseline.WorktreeTree
	s.reviewBaselineSet = true
	s.reviewMu.Unlock()
}

func (s *Session) clearReviewIfActive(rv *review.Review) {
	s.reviewMu.Lock()
	if s.reviewActive == rv {
		s.reviewActive = nil
		s.reviewFormID = ""
		s.reviewFormSessionID = ""
	}
	s.reviewMu.Unlock()
}

// CommitReview handles the developer's Commit activation (click or Enter) for
// the current review screen. It is called by the TUI interaction bridge.
func (s *Session) CommitReview(ctx context.Context, formID string, round int) *review.CommitResult {
	s.reviewCommitMu.Lock()
	defer s.reviewCommitMu.Unlock()

	s.reviewMu.Lock()
	rv := s.reviewActive
	activeForm := s.reviewFormID
	formSess := s.reviewFormSessionID
	s.reviewMu.Unlock()
	if rv == nil || (activeForm != "" && formID != "" && activeForm != formID) {
		return &review.CommitResult{Ignored: true, Reason: "review_not_open"}
	}
	idx := round - 1
	if round <= 0 {
		idx = rv.Current
	}
	res := rv.CommitRound(ctx, idx)
	if res.Error != nil {
		switch res.Error.Code {
		case review.CodeCommitFailed:
			// The review screen stays open and the developer can retry.
			return res
		case review.CodeReviewStale, review.CodeHunkIsolationFailed:
			replyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			s.replyReviewError(replyCtx, formSess, activeForm, res.Error)
			cancel()
			s.clearReviewIfActive(rv)
			s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: activeForm})
			return res
		default:
			return res
		}
	}
	if res.Ignored {
		return res
	}
	s.updateSessionBaseline(rv)
	if res.Outcome != nil {
		var replyErr error
		if s.isClosed() {
			replyErr = errors.New("agent session is closed")
		} else {
			replyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			replyErr = s.replyReviewPayload(replyCtx, formSess, activeForm, res.Outcome)
			cancel()
		}
		if replyErr != nil {
			failure := rv.ContinuationFailure()
			if perr := s.persistReviewFailure(failure); perr != nil {
				s.emit(SessionEvent{Kind: EventNotice, Text: "could not persist continuation delivery failure: " + perr.Error()})
			}
			s.clearReviewIfActive(rv)
			if !s.isClosed() && activeForm != "" {
				cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = s.server.CancelForm(cctx, formSess, activeForm, encodeReviewPayload(failure))
				cancel()
			}
			s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: activeForm})
			s.emit(SessionEvent{Kind: EventNotice, Text: "Continuation permission delivery failed after successful commit (" + rv.ID + "); all_rounds_committed=true; recovery_required=true: " + failure.Message})
			return &review.CommitResult{Error: &review.Error{
				Status:   "error",
				Continue: false,
				Code:     review.CodeContinuationDeliveryFailed,
				Message:  failure.Message,
				Details: map[string]any{
					"review_id":            failure.Details.ReviewID,
					"all_rounds_committed": true,
					"commits":              failure.Details.Commits,
					"recovery_required":    true,
				},
			}}
		}
		s.clearReviewIfActive(rv)
		s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: activeForm})
		return res
	}
	return res
}

// cancelReviewStateOnly marks an active review cancelled when the engine
// reports that its form was cancelled, preserving committed rounds.
func (s *Session) cancelReviewStateOnly(formID string) *review.Error {
	s.reviewMu.Lock()
	rv := s.reviewActive
	if rv == nil || (formID != "" && s.reviewFormID != "" && s.reviewFormID != formID) {
		s.reviewMu.Unlock()
		return nil
	}
	s.reviewActive = nil
	s.reviewFormID = ""
	s.reviewFormSessionID = ""
	s.reviewMu.Unlock()
	return rv.Cancel()
}

// cancelActiveReview cancels the pending review and asks the engine form to
// cancel with the structured review_cancelled envelope.
func (s *Session) cancelActiveReview(ctx context.Context, _ string) *review.Error {
	s.reviewCommitMu.Lock()
	defer s.reviewCommitMu.Unlock()
	s.reviewMu.Lock()
	rv := s.reviewActive
	formID := s.reviewFormID
	formSess := s.reviewFormSessionID
	if rv == nil {
		s.reviewMu.Unlock()
		return nil
	}
	s.reviewActive = nil
	s.reviewFormID = ""
	s.reviewFormSessionID = ""
	s.reviewMu.Unlock()
	rerr := rv.Cancel()
	if !s.isClosed() {
		s.emit(SessionEvent{Kind: EventInteractionResolved, FormID: formID})
	}
	if formID != "" && !s.isClosed() {
		if ctx == nil {
			ctx = context.Background()
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.server.CancelForm(cctx, formSess, formID, encodeReviewPayload(rerr))
		cancel()
	}
	return rerr
}

func (s *Session) reviewFailurePath() string {
	if s.Cfg == nil || strings.TrimSpace(s.Cfg.StateFile) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.Cfg.StateFile), "review-delivery-failures.json")
}

func (s *Session) persistReviewFailure(failure *review.ContinuationDeliveryFailure) error {
	if failure == nil {
		return nil
	}
	path := s.reviewFailurePath()
	if path == "" {
		return errors.New("no state file configured for review delivery failure")
	}
	state := map[string]review.ContinuationDeliveryFailure{}
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &state)
	}
	if state == nil {
		state = map[string]review.ContinuationDeliveryFailure{}
	}
	state[failure.Details.ReviewID] = *failure
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RecoverReviewFailure returns a persisted EX-08 continuation delivery failure
// for a review id, if present. It supports explicit recovery/inspection.
func RecoverReviewFailure(stateFile, reviewID string) (*review.ContinuationDeliveryFailure, error) {
	if strings.TrimSpace(stateFile) == "" {
		return nil, errors.New("no state file configured")
	}
	path := filepath.Join(filepath.Dir(stateFile), "review-delivery-failures.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	state := map[string]review.ContinuationDeliveryFailure{}
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if f, ok := state[reviewID]; ok {
		return &f, nil
	}
	return nil, nil
}
