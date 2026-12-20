package warden

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/engineserver"
	"github.com/esdras-schonevald/open-warden/internal/review"
)

type reviewFormRecorder struct {
	mu        sync.Mutex
	replies   []map[string]any
	cancelled []string
}

func (r *reviewFormRecorder) snapshotReplies() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.replies...)
}

func (r *reviewFormRecorder) snapshotCancelled() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.cancelled...)
}

func newReviewFormServer(t *testing.T) (*httptest.Server, *reviewFormRecorder) {
	t.Helper()
	rec := &reviewFormRecorder{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/form/") && strings.HasSuffix(r.URL.Path, "/reply") {
			var body struct {
				Answer map[string]any `json:"answer"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			raw, _ := body.Answer["review"].(string)
			var env map[string]any
			if err := json.Unmarshal([]byte(raw), &env); err != nil {
				http.Error(w, "bad review envelope: "+err.Error(), http.StatusBadRequest)
				return
			}
			rec.mu.Lock()
			rec.replies = append(rec.replies, env)
			rec.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/form/") {
			rec.mu.Lock()
			rec.cancelled = append(rec.cancelled, r.URL.Query().Get("message"))
			rec.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, rec
}

func newReviewTestSession(t *testing.T, dir, stateFile string, srv *httptest.Server) *Session {
	t.Helper()
	return &Session{
		ID:      "ses_review_test",
		Cfg:     &config.Config{StateFile: stateFile},
		server:  &engineserver.Server{URL: srv.URL, Password: "test"},
		workdir: dir,
		ctx:     context.Background(),
		events:  make(chan SessionEvent, 32),
	}
}

func nextReviewEvent(t *testing.T, s *Session) SessionEvent {
	t.Helper()
	select {
	case ev := <-s.events:
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for review session event")
		return SessionEvent{}
	}
}

func drainReviewEvents(s *Session) []SessionEvent {
	var out []SessionEvent
	for {
		select {
		case ev := <-s.events:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func initReviewGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runReviewGit(t, dir, "init", "-q")
	runReviewGit(t, dir, "config", "user.email", "test@example.com")
	runReviewGit(t, dir, "config", "user.name", "Test User")
	runReviewGit(t, dir, "config", "commit.gpgsign", "false")
	writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 1;\n")
	runReviewGit(t, dir, "add", "src/A.php")
	runReviewGit(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func runReviewGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeReviewFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func reviewInput(message string) map[string]any {
	return map[string]any{"input": map[string]any{"commit_message": message}}
}

func TestWardenReviewCommitSuccessAndContinuationDeliveryFailure(t *testing.T) {
	dir := initReviewGitRepo(t)
	ts, rec := newReviewFormServer(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	s := newReviewTestSession(t, dir, stateFile, ts)
	s.captureTurnBaseline(context.Background(), true)
	writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 2;\n")

	s.handleReviewFormCreated("frm_1", s.ID, reviewInput("feat: review flow"))
	ev := nextReviewEvent(t, s)
	if ev.Kind != EventInteraction || ev.Interaction == nil || ev.Interaction.Kind != "review_changes" {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.Interaction.Review == nil || ev.Interaction.Review.Round != 1 || ev.Interaction.Review.TotalRounds != 1 || !ev.Interaction.Review.Commit.Enabled {
		t.Fatalf("unexpected review view: %+v", ev.Interaction.Review)
	}
	if ev.Interaction.Review.Diagram.Status != "failed" || ev.Interaction.Review.Diagram.Message == "" {
		t.Fatalf("expected non-blocking diagram failure notice: %+v", ev.Interaction.Review.Diagram)
	}

	res := s.CommitReview(context.Background(), "frm_1", 1)
	if res.Error != nil || res.Outcome == nil || !res.Outcome.Continue || len(res.Outcome.Commits) != 1 {
		t.Fatalf("commit result: %+v", res)
	}
	replies := rec.snapshotReplies()
	if len(replies) != 1 || replies[0]["status"] != "committed" || replies[0]["continue"] != true {
		t.Fatalf("form reply wrong: %#v", replies)
	}
	if msg := runReviewGit(t, dir, "log", "-1", "--pretty=%s"); msg != "feat: review flow" {
		t.Fatalf("commit message %q", msg)
	}
	if s.reviewActive != nil {
		t.Fatal("active review not cleared after commit")
	}
	_ = drainReviewEvents(s)

	// Second review in the same turn; simulate the agent session closing
	// before the final outcome can be delivered.
	writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 3;\n")
	s.handleReviewFormCreated("frm_2", s.ID, reviewInput("fix: second review"))
	ev2 := nextReviewEvent(t, s)
	if ev2.Kind != EventInteraction || ev2.Interaction == nil || ev2.Interaction.Review == nil {
		t.Fatalf("second event: %+v", ev2)
	}
	reviewID := ev2.Interaction.Review.ReviewID
	if reviewID == "" {
		t.Fatal("review id missing")
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	res2 := s.CommitReview(context.Background(), "frm_2", 1)
	if res2.Error == nil || res2.Error.Code != review.CodeContinuationDeliveryFailed || res2.Error.Continue || res2.Outcome != nil {
		t.Fatalf("expected continuation delivery failure: %+v", res2)
	}
	details := res2.Error.Details
	if details["review_id"] != reviewID || details["all_rounds_committed"] != true || details["recovery_required"] != true {
		t.Fatalf("failure details wrong: %#v", details)
	}
	commits, ok := details["commits"].([]review.CommitRecord)
	if !ok || len(commits) != 1 {
		t.Fatalf("failure commits wrong: %#v", details["commits"])
	}
	if msg := runReviewGit(t, dir, "log", "-1", "--pretty=%s"); msg != "fix: second review" {
		t.Fatalf("second commit message %q", msg)
	}
	if got := runReviewGit(t, dir, "rev-list", "--count", "HEAD"); got != "3" {
		t.Fatalf("commits after delivery failure = %s, want 3", got)
	}
	if len(rec.snapshotReplies()) != 1 {
		t.Fatalf("failed delivery should not reply with continue=true: %#v", rec.snapshotReplies())
	}
	persisted, err := RecoverReviewFailure(stateFile, reviewID)
	if err != nil || persisted == nil {
		t.Fatalf("persisted failure missing: %v %#v", err, persisted)
	}
	if persisted.Code != review.CodeContinuationDeliveryFailed || persisted.Continue || !persisted.Details.AllRoundsCommitted || !persisted.Details.RecoveryRequired || len(persisted.Details.Commits) != 1 {
		t.Fatalf("persisted failure wrong: %#v", persisted)
	}
	noticed := false
	for _, e := range drainReviewEvents(s) {
		if e.Kind == EventNotice && strings.Contains(e.Text, "Continuation permission delivery failed") && strings.Contains(e.Text, reviewID) {
			noticed = true
		}
	}
	if !noticed {
		t.Fatal("continuation delivery failure notice missing")
	}
}

func TestWardenReviewCommitFailedRetry(t *testing.T) {
	dir := initReviewGitRepo(t)
	ts, rec := newReviewFormServer(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	s := newReviewTestSession(t, dir, stateFile, ts)
	s.captureTurnBaseline(context.Background(), true)
	writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 2;\n")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.handleReviewFormCreated("frm_retry", s.ID, reviewInput("fix: retry"))
	_ = nextReviewEvent(t, s)

	failed := s.CommitReview(context.Background(), "frm_retry", 1)
	if failed.Error == nil || failed.Error.Code != review.CodeCommitFailed || failed.Error.Continue {
		t.Fatalf("expected commit_failed: %+v", failed)
	}
	if s.reviewActive == nil {
		t.Fatal("commit_failed must keep the review active for retry")
	}
	if len(rec.snapshotReplies()) != 0 {
		t.Fatal("commit_failed must not reply to the form")
	}
	if got := runReviewGit(t, dir, "rev-list", "--count", "HEAD"); got != "1" {
		t.Fatalf("commit happened despite hook failure: %s", got)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	retried := s.CommitReview(context.Background(), "frm_retry", 1)
	if retried.Error != nil || retried.Outcome == nil || !retried.Outcome.Continue || len(retried.Outcome.Commits) != 1 {
		t.Fatalf("retry failed: %+v", retried)
	}
	if got := runReviewGit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commit count = %s, want 2", got)
	}
	replies := rec.snapshotReplies()
	if len(replies) != 1 || replies[0]["continue"] != true {
		t.Fatalf("retry reply wrong: %#v", replies)
	}
}

func TestWardenReviewCancelPreservesCommittedRounds(t *testing.T) {
	dir := initReviewGitRepo(t)
	ts, rec := newReviewFormServer(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	s := newReviewTestSession(t, dir, stateFile, ts)
	s.captureTurnBaseline(context.Background(), true)
	writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 2;\n")
	for _, name := range []string{"B", "C", "D", "E", "F"} {
		writeReviewFile(t, filepath.Join(dir, "src/"+name+".php"), "<?php\nclass "+name+" {}\n")
	}
	s.handleReviewFormCreated("frm_cancel", s.ID, reviewInput("feat: multi"))
	ev := nextReviewEvent(t, s)
	if ev.Interaction == nil || ev.Interaction.Review == nil || ev.Interaction.Review.TotalRounds != 2 {
		t.Fatalf("expected two rounds: %+v", ev.Interaction)
	}
	first := s.CommitReview(context.Background(), "frm_cancel", 1)
	if first.Error != nil || first.NextView == nil || first.NextView.Round != 2 {
		t.Fatalf("round1 failed: %+v", first)
	}
	if got := runReviewGit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commit count after round1 = %s", got)
	}
	cancelErr := s.cancelActiveReview(context.Background(), "interrupt")
	if cancelErr == nil || cancelErr.Code != review.CodeReviewCancelled || cancelErr.Continue {
		t.Fatalf("cancel error wrong: %#v", cancelErr)
	}
	committed, ok := cancelErr.Details["committed_rounds"].([]int)
	if !ok || len(committed) != 1 || committed[0] != 1 {
		t.Fatalf("cancelled details wrong: %#v", cancelErr.Details)
	}
	if s.reviewActive != nil {
		t.Fatal("cancelled review still active")
	}
	if got := runReviewGit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("cancel changed commit count: %s", got)
	}
	files := runReviewGit(t, dir, "show", "--name-only", "--pretty=", "HEAD")
	if strings.Contains(files, "src/F.php") {
		t.Fatalf("cancelled round was committed: %q", files)
	}
	cancelled := rec.snapshotCancelled()
	if len(cancelled) != 1 {
		t.Fatalf("form cancel calls = %d, want 1", len(cancelled))
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(cancelled[0]), &env); err != nil {
		t.Fatalf("cancel message not JSON: %q", cancelled[0])
	}
	if env["code"] != review.CodeReviewCancelled || env["continue"] != false {
		t.Fatalf("cancel envelope wrong: %#v", env)
	}
	if len(rec.snapshotReplies()) != 0 {
		t.Fatalf("cancelled review replied to form: %#v", rec.snapshotReplies())
	}
}

func TestWardenReviewErrorsReplyToForm(t *testing.T) {
	t.Run("not_a_git_repository", func(t *testing.T) {
		ts, rec := newReviewFormServer(t)
		s := newReviewTestSession(t, t.TempDir(), filepath.Join(t.TempDir(), "state.json"), ts)
		s.captureTurnBaseline(context.Background(), true)
		s.handleReviewFormCreated("frm_ng", s.ID, reviewInput("x"))
		replies := rec.snapshotReplies()
		if len(replies) != 1 || replies[0]["code"] != review.CodeNotAGitRepository || replies[0]["continue"] != false {
			t.Fatalf("non-git reply wrong: %#v", replies)
		}
		if len(s.events) != 0 {
			t.Fatalf("non-git review opened interaction: %d events", len(s.events))
		}
	})
	t.Run("no_changes", func(t *testing.T) {
		dir := initReviewGitRepo(t)
		ts, rec := newReviewFormServer(t)
		s := newReviewTestSession(t, dir, filepath.Join(t.TempDir(), "state.json"), ts)
		s.captureTurnBaseline(context.Background(), true)
		s.handleReviewFormCreated("frm_empty", s.ID, reviewInput("x"))
		replies := rec.snapshotReplies()
		if len(replies) != 1 || replies[0]["code"] != review.CodeNoChanges || replies[0]["continue"] != false {
			t.Fatalf("no_changes reply wrong: %#v", replies)
		}
		if len(s.events) != 0 {
			t.Fatalf("no_changes review opened interaction: %d events", len(s.events))
		}
	})
	t.Run("review_in_progress", func(t *testing.T) {
		dir := initReviewGitRepo(t)
		ts, rec := newReviewFormServer(t)
		s := newReviewTestSession(t, dir, filepath.Join(t.TempDir(), "state.json"), ts)
		s.captureTurnBaseline(context.Background(), true)
		writeReviewFile(t, filepath.Join(dir, "src/A.php"), "<?php\n$a = 2;\n")
		s.handleReviewFormCreated("frm_first", s.ID, reviewInput("x"))
		_ = nextReviewEvent(t, s)
		s.handleReviewFormCreated("frm_second", s.ID, reviewInput("y"))
		replies := rec.snapshotReplies()
		if len(replies) != 1 || replies[0]["code"] != review.CodeReviewInProgress || replies[0]["continue"] != false {
			t.Fatalf("review_in_progress reply wrong: %#v", replies)
		}
		if len(s.events) != 0 {
			t.Fatalf("second review emitted extra event: %d", len(s.events))
		}
	})
}
