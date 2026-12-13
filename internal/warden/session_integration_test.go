package warden

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/engine"
	"github.com/esdras-schonevald/open-warden/internal/gateway"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
)

// TestSessionIntegration runs the real engine server against an in-process
// OpenAI-compatible mock. It is skipped when the engine binary is not present,
// so the standard CI remains hermetic.
func TestSessionIntegration(t *testing.T) {
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	mock := mockOpenAI(t)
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

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := r.StartSession(ctx, Options{Prompt: "hello", Budget: 1})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	defer sess.Close()

	if err := sess.Send(ctx, "say hello"); err != nil {
		t.Fatalf("send: %v", err)
	}
	var text strings.Builder
	var failure string
	deadline := time.After(45 * time.Second)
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
			case EventExecutionOK:
				break loop
			case EventExecutionFailed:
				failure = ev.Err
				break loop
			}
		case <-deadline:
			t.Fatal("timed out waiting for the engine")
		}
	}
	if failure != "" {
		t.Fatalf("execution failed: %s", failure)
	}
	if !strings.Contains(text.String(), "hello from mock") {
		t.Fatalf("unexpected text: %q", text.String())
	}
	snap := sess.Snapshot()
	if snap.SessionID == "" || !strings.Contains(snap.Model, "fake-model") {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestRunIntegration(t *testing.T) {
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	mock := mockOpenAI(t)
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
	r.Out = io.Discard
	gw, err := gateway.New(map[string]registry.Provider{
		"custom": {ID: "custom", Name: "Custom", Upstream: mock.URL, Protocol: registry.OpenAI},
	}, limiter.New(nil, nil), gateway.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	r.GatewayURL = gw.URL
	r.GatewayToken = gw.Token

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rep, err := r.Run(ctx, Options{Prompt: "say hello", Budget: 1})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rep == nil || rep.Status != "ok" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if !strings.Contains(rep.Output, "hello from mock") {
		t.Fatalf("unexpected output: %q", rep.Output)
	}
}

func mockOpenAI(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fake-model","object":"model","owned_by":"fake"}]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c0","object":"chat.completion","model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":"title"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"id":"c1","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{"role":"assistant","content":"hello from mock"},"finish_reason":null}]}`,
			`{"id":"c1","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`,
		}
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
	})
	return httptest.NewServer(mux)
}

func TestSessionIntegrationCodeMode(t *testing.T) {
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	ctx := context.Background()
	version, err := engine.Version(ctx, bin)
	if err != nil || engine.CompareVersions(version, engine.MinCodeMode) < 0 {
		t.Skipf("Code Mode requires engine >= %s (found %s)", engine.MinCodeMode, version)
	}
	mock := mockCodeMode(t)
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
	cfg.Economy.CodeMode = "full"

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
	sess, err := r.StartSession(runCtx, Options{Prompt: "hello", Budget: 1})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	defer sess.Close()
	if err := sess.Send(runCtx, "use code mode"); err != nil {
		t.Fatalf("send: %v", err)
	}
	var text strings.Builder
	var sawExecute bool
	deadline := time.After(45 * time.Second)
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
			case EventToolStart:
				if ev.ToolName == "execute" {
					sawExecute = true
				}
			case EventExecutionOK:
				break loop
			case EventExecutionFailed:
				t.Fatalf("execution failed: %s", ev.Err)
			}
		case <-deadline:
			t.Fatal("timed out waiting for Code Mode")
		}
	}
	if !sawExecute {
		t.Fatal("execute tool was not used")
	}
	if !strings.Contains(text.String(), "code mode done") {
		t.Fatalf("unexpected text: %q", text.String())
	}
}

func mockCodeMode(t *testing.T) *httptest.Server {
	t.Helper()
	called := false
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fake-model","object":"model","owned_by":"fake"}]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Stream bool              `json:"stream"`
			Tools  []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c0","object":"chat.completion","model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":"title"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if len(body.Tools) > 0 && !called {
			called = true
			chunks := []string{
				`{"id":"c1","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_exec","type":"function","function":{"name":"execute","arguments":"{\"code\":\"return {value: 42};\"}"}}]},"finish_reason":null}]}`,
				`{"id":"c1","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
			}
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
			return
		}
		chunks := []string{
			`{"id":"c2","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{"role":"assistant","content":"code mode done"},"finish_reason":null}]}`,
			`{"id":"c2","object":"chat.completion.chunk","model":"fake-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":3,"total_tokens":33}}`,
		}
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
	})
	return httptest.NewServer(mux)
}

func TestSessionIntegrationPlanMode(t *testing.T) {
	bin := os.Getenv("OPENCODE_BIN")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("engine binary not found")
		}
	}
	ctx := context.Background()
	version, err := engine.Version(ctx, bin)
	if err != nil || engine.CompareVersions(version, engine.MinCodeMode) < 0 {
		t.Skipf("plan mode requires engine >= %s (found %s)", engine.MinCodeMode, version)
	}
	mock := mockOpenAI(t)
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
	cfg.Economy.CodeMode = "full"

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
	sess, err := r.StartSession(runCtx, Options{Prompt: "hello", Budget: 1, AgentMode: "plan"})
	if err != nil {
		t.Fatalf("start plan session: %v", err)
	}
	defer sess.Close()
	if sess.AgentMode() != "plan" || sess.Snapshot().Agent != "plan" {
		t.Fatalf("plan mode not selected: %q / %q", sess.AgentMode(), sess.Snapshot().Agent)
	}
	if err := sess.Send(runCtx, "say hello"); err != nil {
		t.Fatalf("send: %v", err)
	}
	var text strings.Builder
	deadline := time.After(45 * time.Second)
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
			case EventExecutionOK:
				break loop
			case EventExecutionFailed:
				t.Fatalf("plan execution failed: %s", ev.Err)
			}
		case <-deadline:
			t.Fatal("timed out waiting for plan mode")
		}
	}
	if !strings.Contains(text.String(), "hello from mock") {
		t.Fatalf("unexpected text: %q", text.String())
	}
}
