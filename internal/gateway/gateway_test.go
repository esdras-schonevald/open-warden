package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/limiter"
	"github.com/esdras-schonevald/open-warden/internal/registry"
)

func testServer(t *testing.T, upstream string, rpm int) (*Server, *limiter.Limiter) {
	t.Helper()
	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: upstream, Protocol: registry.OpenAI},
	}
	lim := limiter.New(func(string) config.Limits { return config.Limits{RPM: rpm} }, nil)
	s, err := New(providers, lim, Options{MaxWait: 50 * time.Millisecond, Headroom: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, lim
}

func do(t *testing.T, s *Server, body string, header map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, s.BaseURL("prov")+"/chat/completions", strings.NewReader(body))
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-warden-gateway", s.Token)
	req.Header.Set("authorization", "Bearer upstream-key")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestGatewayCompactsToolOutput(t *testing.T) {
	var gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","usage":{"prompt_tokens":12,"completion_tokens":3},"choices":[]}`)
	}))
	defer up.Close()

	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: up.URL, Protocol: registry.OpenAI},
	}
	lim := limiter.New(nil, nil)
	s, err := New(providers, lim, Options{
		MaxWait: 50 * time.Millisecond, Headroom: 100,
		Compaction: "balanced", StoreDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var noise strings.Builder
	for i := 0; i < 120; i++ {
		noise.WriteString("--- PASS: TestSomething (0.00s)\n")
	}
	noise.WriteString("--- FAIL: TestBroken (0.01s)\n    gateway_test.go:42: expected 1, got 2\nFAIL\n")
	body, _ := json.Marshal(map[string]any{
		"model": "coder",
		"messages": []any{
			map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "call_1", "type": "function", "function": map[string]any{
					"name": "shell", "arguments": `{"command":"go test ./..."}`,
				}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": noise.String()},
		},
	})
	resp := do(t, s, string(body), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if !strings.Contains(gotBody, "failures only") || !strings.Contains(gotBody, "expected 1, got 2") {
		t.Fatalf("tool output not compacted: %s", gotBody)
	}
	if strings.Contains(gotBody, strings.Repeat("--- PASS", 20)) {
		t.Fatal("pass noise was forwarded")
	}
	stats := s.Stats()
	if stats.CompactedResults != 1 || stats.StoredOutputs != 1 ||
		stats.InputBytesBefore <= stats.InputBytesAfter || stats.InputTokensSaved <= 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if got := stats.ByTool["shell"]; got.Results != 1 || got.TokensSaved <= 0 {
		t.Fatalf("by-tool stats: %+v", stats.ByTool)
	}
}

func TestGatewayForwardsAndAccountsUsage(t *testing.T) {
	var gotAuth, gotPath, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","usage":{"prompt_tokens":12,"completion_tokens":3,"completion_tokens_details":{"reasoning_tokens":2}},"choices":[]}`)
	}))
	defer up.Close()

	s, lim := testServer(t, up.URL, 10)
	resp := do(t, s, `{"model":"coder","messages":[{"role":"user","content":"hi"}]}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("upstream path %q", gotPath)
	}
	if gotAuth != "Bearer upstream-key" {
		t.Fatalf("auth not forwarded: %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"model":"coder"`) {
		t.Fatalf("body not forwarded: %s", gotBody)
	}
	// prompt 12 + completion 3 + reasoning 2 = 17
	win := lim.Snapshot()["prov/coder"]
	if win == nil || len(win.Tokens) != 1 || win.Tokens[0].Tokens != 17 {
		t.Fatalf("usage not reconciled: %+v", win)
	}
}

func TestGatewayRejectsOverLimit(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer up.Close()

	s, _ := testServer(t, up.URL, 1)
	if resp := do(t, s, `{"model":"m","messages":[{"role":"user","content":"a"}]}`, nil); resp.StatusCode != 200 {
		t.Fatalf("first status %d", resp.StatusCode)
	}
	resp := do(t, s, `{"model":"m","messages":[{"role":"user","content":"b"}]}`, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status %d, want 429", resp.StatusCode)
	}
}

func TestGatewayRequiresToken(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	s, _ := testServer(t, up.URL, 10)
	req, _ := http.NewRequest(http.MethodPost, s.BaseURL("prov")+"/chat/completions", bytes.NewReader([]byte(`{"model":"m"}`)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

func TestGatewayStreamsAndParsesUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		fl.Flush()
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	s, lim := testServer(t, up.URL, 10)
	resp := do(t, s, `{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`, nil)
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "[DONE]") || !strings.Contains(string(body), `"content":"hi"`) {
		t.Fatalf("stream not forwarded: %s", body)
	}
	win := lim.Snapshot()["prov/m"]
	if win == nil || len(win.Tokens) != 1 || win.Tokens[0].Tokens != 13 {
		t.Fatalf("stream usage not applied: %+v", win)
	}
}

func TestAnthropicStreamUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11,\"cache_read_input_tokens\":3}}}\n\n")
		fl.Flush()
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\n")
	}))
	defer up.Close()

	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: up.URL, Protocol: registry.Anthropic},
	}
	lim := limiter.New(func(string) config.Limits { return config.Limits{RPM: 10} }, nil)
	s, err := New(providers, lim, Options{MaxWait: time.Second, Headroom: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	resp := do(t, s, `{"model":"claude","messages":[{"role":"user","content":"x"}]}`, nil)
	io.ReadAll(resp.Body)
	win := lim.Snapshot()["prov/claude"]
	if win == nil || len(win.Tokens) != 1 || win.Tokens[0].Tokens != 21 {
		t.Fatalf("anthropic usage not merged: %+v", win)
	}
}

func TestGatewayAppliesOutputCap(t *testing.T) {
	var seen string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen = string(raw)
		fmt.Fprint(w, `{"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer up.Close()
	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: up.URL, Protocol: registry.OpenAI},
	}
	lim := limiter.New(func(string) config.Limits { return config.Limits{RPM: 10} }, nil)
	s, err := New(providers, lim, Options{MaxWait: time.Second, Headroom: 100, MaxOutput: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	do(t, s, `{"model":"m","max_tokens":100,"messages":[{"role":"user","content":"x"}]}`, nil)
	if !strings.Contains(seen, `"max_tokens":10`) {
		t.Fatalf("cap not applied: %s", seen)
	}
	do(t, s, `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"x"}]}`, nil)
	if !strings.Contains(seen, `"max_tokens":5`) {
		t.Fatalf("explicit smaller cap overwritten: %s", seen)
	}
	do(t, s, `{"model":"m","messages":[{"role":"user","content":"x"}]}`, nil)
	if !strings.Contains(seen, `"max_tokens":10`) {
		t.Fatalf("cap not added when absent: %s", seen)
	}
}

func TestGatewayInputGuard(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		fmt.Fprint(w, `{}`)
	}))
	defer up.Close()
	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: up.URL, Protocol: registry.OpenAI},
	}
	lim := limiter.New(func(string) config.Limits { return config.Limits{} }, nil)
	s, err := New(providers, lim, Options{MaxWait: time.Second, Headroom: 100, MaxInput: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	resp := do(t, s, `{"model":"m","messages":[{"role":"user","content":"a long request"}]}`, nil)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", resp.StatusCode)
	}
	if called {
		t.Fatal("upstream should not be called")
	}
}

func TestGatewayDetectsTruncation(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"finish_reason":"length"}],"usage":{"prompt_tokens":1,"completion_tokens":10}}`)
	}))
	defer up.Close()
	providers := map[string]registry.Provider{
		"prov": {ID: "prov", Upstream: up.URL, Protocol: registry.OpenAI},
	}
	lim := limiter.New(func(string) config.Limits { return config.Limits{} }, nil)
	s, err := New(providers, lim, Options{MaxWait: time.Second, Headroom: 100, MaxOutput: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	do(t, s, `{"model":"m","messages":[{"role":"user","content":"x"}]}`, nil)
	if s.Capped() != 1 || s.Truncated() != 1 {
		t.Fatalf("capped=%d truncated=%d", s.Capped(), s.Truncated())
	}
}

func TestGatewayDecompressesGzipStream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		fl := w.(http.Flusher)
		fmt.Fprint(zw, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n")
		zw.Flush()
		fl.Flush()
		fmt.Fprint(zw, "data: [DONE]\n\n")
		zw.Close()
	}))
	defer up.Close()

	s, lim := testServer(t, up.URL, 10)
	resp := do(t, s, `{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`,
		map[string]string{"accept-encoding": "gzip"})
	body, _ := io.ReadAll(resp.Body)
	if got := resp.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("content-encoding leaked: %q", got)
	}
	if !strings.Contains(string(body), "data: [DONE]") || !strings.Contains(string(body), `"content":"hi"`) {
		t.Fatalf("gzip stream not decoded: %q", body)
	}
	win := lim.Snapshot()["prov/m"]
	if win == nil || len(win.Tokens) != 1 || win.Tokens[0].Tokens != 7 {
		t.Fatalf("gzip stream usage not applied: %+v", win)
	}
}

func TestGatewayImageAccounting(t *testing.T) {
	var gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"url":"http://img/z.png"}]}`)
	}))
	defer up.Close()

	providers := map[string]registry.Provider{
		"siliconflow-images": {ID: "siliconflow-images", Upstream: up.URL, Protocol: registry.OpenAI},
	}
	lim := limiter.New(nil, nil)
	s, err := New(providers, lim, Options{MaxWait: 50 * time.Millisecond, Headroom: 100, MaxOutput: 4096, ContextWindow: 64000})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	body := `{"model":"Tongyi-MAI/Z-Image-Turbo","prompt":"a lighthouse"}`
	req, _ := http.NewRequest(http.MethodPost, s.BaseURL("siliconflow-images")+"/images/generations", strings.NewReader(body))
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-warden-gateway", s.Token)
	req.Header.Set("authorization", "Bearer key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if strings.Contains(gotBody, "max_tokens") {
		t.Fatalf("output cap applied to image request: %s", gotBody)
	}
	stats := s.Stats()
	if stats.Images != 1 || stats.ImageCost != 0.005 {
		t.Fatalf("image stats: %+v", stats)
	}
}
