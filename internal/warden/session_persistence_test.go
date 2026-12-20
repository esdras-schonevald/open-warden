package warden

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
)

func persistenceIntegrationRunner(t *testing.T) (*Runner, string) {
	t.Helper()
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	mock := mockOpenAI(t)
	t.Cleanup(mock.Close)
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
	t.Cleanup(func() { _ = gw.Close() })
	r.GatewayURL = gw.URL
	r.GatewayToken = gw.Token
	return r, home
}

func waitSessionTurn(t *testing.T, sess *Session, prompt string) {
	t.Helper()
	if err := sess.Send(context.Background(), prompt); err != nil {
		t.Fatalf("send %q: %v", prompt, err)
	}
	deadline := time.After(45 * time.Second)
	for {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case EventExecutionOK:
				return
			case EventExecutionFailed:
				t.Fatalf("execution failed: %s", ev.Err)
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn")
		}
	}
}

// Feature: per-directory persistent interactive sessions
// Scenario: a persistent session is compacted on exit and resumed by id.
func TestFeatureSessionPersistsCompactsAndResumes(t *testing.T) {
	r, _ := persistenceIntegrationRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := r.StartSession(ctx, Options{Prompt: "hello", Budget: 1})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	waitSessionTurn(t, sess, "hello")
	id := sess.ID
	exitCtx, exitCancel := context.WithTimeout(context.Background(), 45*time.Second)
	if err := sess.PrepareExit(exitCtx); err != nil {
		t.Fatalf("prepare exit: %v", err)
	}
	exitCancel()
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	resumed, err := r.ResumeSession(ctx, Options{Prompt: "hello", Budget: 1}, id)
	if err != nil {
		t.Fatalf("resume session: %v", err)
	}
	if resumed.ID != id {
		t.Fatalf("resumed id = %q, want %q", resumed.ID, id)
	}
	if !strings.Contains(strings.ToLower(resumed.AgentMode()), "agent") {
		t.Fatalf("unexpected resumed agent mode: %q", resumed.AgentMode())
	}
	waitSessionTurn(t, resumed, "continue")
	_ = resumed.Close()
}

// Scenario: an ephemeral session is deleted and cannot be resumed.
func TestFeatureEphemeralSessionCannotBeResumed(t *testing.T) {
	r, _ := persistenceIntegrationRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	sess, err := r.StartSession(ctx, Options{Prompt: "hello", Budget: 1, Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	waitSessionTurn(t, sess, "hello")
	id := sess.ID
	_ = sess.Close()
	if _, err := r.ResumeSession(ctx, Options{Prompt: "hello", Budget: 1}, id); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("resume ephemeral error = %v, want ErrSessionNotFound", err)
	}
}
