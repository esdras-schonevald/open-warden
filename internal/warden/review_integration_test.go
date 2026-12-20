package warden

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
)

// TestSessionIntegrationReviewChanges exercises the real review_changes
// interactive tool end-to-end through the engine session. It is skipped when
// the engine binary is not present.
func TestSessionIntegrationReviewChanges(t *testing.T) {
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	repoDir := t.TempDir()
	runReviewGit(t, repoDir, "init", "-q")
	runReviewGit(t, repoDir, "config", "user.email", "test@example.com")
	runReviewGit(t, repoDir, "config", "user.name", "Test User")
	runReviewGit(t, repoDir, "config", "commit.gpgsign", "false")
	writeReviewFile(t, filepath.Join(repoDir, "src/Cart.php"), "<?php\n$total = 10;\n")
	runReviewGit(t, repoDir, "add", "src/Cart.php")
	runReviewGit(t, repoDir, "commit", "-q", "-m", "initial")

	mock := mockReviewChanges(t, repoDir)
	defer mock.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))

	cfg := &config.Config{
		EngineBin: bin,
		Model:     "custom/fake-model",
		Budget:    1,
		StateFile: filepath.Join(t.TempDir(), "state.json"),
	}
	cfg.Defaults()
	cfg.Run.PollInterval = 100 * time.Millisecond
	cfg.Run.Timeout = 2 * time.Minute
	auto := true
	cfg.Run.AutoApprove = &auto

	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.Custom = &CustomRun{BaseURL: mock.URL, Model: "fake-model", APIKey: "x"}
	gw, err := gateway.New(map[string]registry.Provider{
		"custom": {ID: "custom", Name: "Custom", Upstream: mock.URL, Protocol: registry.OpenAI},
	}, limiter.New(nil, nil), gateway.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	r.GatewayURL = gw.URL
	r.GatewayToken = gw.Token

	runCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := r.StartSession(runCtx, Options{Prompt: "hello", Budget: 1, Workdir: repoDir})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	defer sess.Close()
	if err := sess.Send(runCtx, "implement order totals then review"); err != nil {
		t.Fatalf("send: %v", err)
	}

	var text strings.Builder
	var toolFailures []string
	var toolOutputs []string
	var reviewSeen bool
	var reviewView string
	deadline := time.After(60 * time.Second)
loop:
	for {
		select {
		case ev, ok := <-sess.Events():
			if !ok {
				break loop
			}
			switch ev.Kind {
			case EventTextDelta:
				text.WriteString(ev.Text)
			case EventTextEnd:
				if ev.Text != "" {
					text.Reset()
					text.WriteString(ev.Text)
				}
			case EventInteraction:
				inter := ev.Interaction
				if inter == nil || inter.Kind != "review_changes" || inter.Review == nil {
					t.Fatalf("unexpected interaction: %+v", inter)
				}
				reviewSeen = true
				reviewView = inter.Review.Diagram.Status + "|" + inter.Review.Comment
				if inter.Review.Diagram.Status != "ok" || len(inter.Review.Diagram.Nodes) != 2 {
					t.Fatalf("agent diagram fallback not presented: %+v", inter.Review.Diagram)
				}
				if len(inter.Review.Diff.Files) != 1 || inter.Review.Diff.Files[0].Path != "src/Cart.php" {
					t.Fatalf("unexpected review diff: %+v", inter.Review.Diff)
				}
				if inter.Review.Comment != "integration comment" {
					t.Fatalf("comment missing: %q", inter.Review.Comment)
				}
				res := sess.CommitReview(runCtx, inter.ID, inter.Review.Round)
				if res.Error != nil || res.Outcome == nil || !res.Outcome.Continue || len(res.Outcome.Commits) != 1 {
					t.Fatalf("review commit failed: %+v", res)
				}
			case EventToolSuccess:
				toolOutputs = append(toolOutputs, ev.Text)
			case EventToolFailed:
				toolFailures = append(toolFailures, ev.Text)
			case EventExecutionFailed:
				t.Fatalf("review integration failed: %s", ev.Err)
			case EventExecutionOK:
				break loop
			}
		case <-deadline:
			t.Fatal("timed out waiting for review integration")
		}
	}
	if !reviewSeen {
		t.Fatalf("review screen was not presented; text=%q", text.String())
	}
	if len(toolFailures) > 0 {
		t.Fatalf("review tool failures: %v", toolFailures)
	}
	joined := strings.Join(toolOutputs, "\n")
	if !strings.Contains(joined, "committed") || !strings.Contains(joined, "continue") {
		t.Fatalf("review tool output missing outcome: %q", joined)
	}
	if !strings.Contains(text.String(), "review committed and continued") {
		t.Fatalf("agent did not continue after review: %q (view=%s)", text.String(), reviewView)
	}
	if msg := runReviewGit(t, repoDir, "log", "-1", "--pretty=%s"); msg != "feat: review integration" {
		t.Fatalf("commit message = %q", msg)
	}
	if files := runReviewGit(t, repoDir, "show", "--name-only", "--pretty=", "HEAD"); !strings.Contains(files, "src/Cart.php") || !strings.Contains(files, "src/Order.php") {
		t.Fatalf("committed files wrong: %q", files)
	}
	if status := strings.TrimSpace(runReviewGit(t, repoDir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree not clean: %q", status)
	}
}

func mockReviewChanges(t *testing.T, repoDir string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fake-model","object":"model","owned_by":"fake"}]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
			Tools  []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c0","object":"chat.completion","model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":"title"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeChunks := func(chunks []string) {
			for _, c := range chunks {
				fmt.Fprintf(w, "data: %s\n\n", c)
				if flusher != nil {
					flusher.Flush()
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
		hasReview := false
		for _, tool := range body.Tools {
			if tool.Function.Name == "review_changes" {
				hasReview = true
			}
		}
		if !hasReview {
			writeChunks([]string{
				`{"id":"c2","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{"role":"assistant","content":"review tool missing"},"finish_reason":null}]}`,
				`{"id":"c2","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
			})
			return
		}
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			// This runs after Send captured the turn baseline.
			writeReviewFile(t, filepath.Join(repoDir, "src/Cart.php"), "<?php\n$total = 12;\n")
			writeReviewFile(t, filepath.Join(repoDir, "src/Order.php"), "<?php\nclass Order {}\n")
			raw, _ := json.Marshal(map[string]any{
				"commit_message": "feat: review integration",
				"comment":        "integration comment",
				"diagram": map[string]any{
					"languages": []string{"PHP"},
					"classes": []map[string]any{
						{"name": "Order", "kind": "new", "file": "src/Order.php", "details": []string{"total: Money"}},
						{"name": "Cart", "kind": "existing"},
					},
					"relationships": []map[string]any{{"from": "Order", "to": "Cart", "kind": "association"}},
				},
			})
			payload := map[string]any{
				"id": "c1", "object": "chat.completion.chunk", "model": "fake-model",
				"choices": []any{map[string]any{
					"index": 0, "finish_reason": nil,
					"delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
						"index": 0, "id": "call_review", "type": "function",
						"function": map[string]any{"name": "review_changes", "arguments": string(raw)},
					}}},
				}},
			}
			b, _ := json.Marshal(payload)
			writeChunks([]string{
				string(b),
				`{"id":"c1","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
			})
			return
		}
		writeChunks([]string{
			`{"id":"c3","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{"role":"assistant","content":"review committed and continued"},"finish_reason":null}]}`,
			`{"id":"c3","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":4,"total_tokens":24}}`,
		})
	})
	return httptest.NewServer(mux)
}
