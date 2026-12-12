package economy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLosslessStripAndMinify(t *testing.T) {
	opts := Options{Mode: ModeLossless}
	raw := "\x1b[31m{\"a\": 1, \"b\": [1, 2]}\x1b[0m"
	out, meta := Filter("read", nil, raw, opts)
	if strings.Contains(out, "\x1b") {
		t.Fatalf("ansi not stripped: %q", out)
	}
	if !strings.Contains(out, `{"a":1,"b":[1,2]}`) {
		t.Fatalf("json not minified: %q", out)
	}
	if !meta.Changed || !meta.JSONMinified || !meta.ANSIStripped {
		t.Fatalf("meta: %+v", meta)
	}
	if meta.Stored != "" {
		t.Fatal("lossless must not store a side file")
	}
}

func TestGoTestSummaryAndStore(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Mode: ModeBalanced, StoreDir: dir}
	var b strings.Builder
	for i := 0; i < 80; i++ {
		b.WriteString("=== RUN   TestSomething\n--- PASS: TestSomething (0.00s)\n")
	}
	b.WriteString("--- FAIL: TestBroken (0.01s)\n")
	b.WriteString("    gateway_test.go:42: expected 1, got 2\n")
	b.WriteString("FAIL\n")
	raw := b.String()
	out, meta := Filter("shell", map[string]any{"command": "go test ./..."}, raw, opts)
	if !meta.Changed || !meta.Summarized {
		t.Fatalf("not summarized: %+v", meta)
	}
	if !strings.Contains(out, "failures only") || !strings.Contains(out, "expected 1, got 2") {
		t.Fatalf("failure lines missing: %q", out)
	}
	if strings.Count(out, "PASS") > 2 {
		t.Fatalf("pass noise not collapsed: %q", out)
	}
	if meta.Stored == "" {
		t.Fatal("side file missing")
	}
	full, err := os.ReadFile(meta.Stored)
	if err != nil {
		t.Fatal(err)
	}
	if string(full) != raw {
		t.Fatal("side file must contain the original output")
	}
	if !strings.Contains(out, meta.Stored) {
		t.Fatalf("marker missing path: %q", out)
	}
}

func TestGenericTruncation(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Mode: ModeBalanced, StoreDir: dir}
	var b strings.Builder
	for i := 0; i < 500; i++ {
		b.WriteString("plain line with no useful signal\n")
	}
	b.WriteString("ERROR: something failed\n")
	raw := b.String()
	out, meta := Filter("read", nil, raw, opts)
	if !meta.Changed || !meta.Truncated {
		t.Fatalf("not truncated: %+v", meta)
	}
	if !strings.Contains(out, "lines omitted") || !strings.Contains(out, "ERROR: something failed") {
		t.Fatalf("marker/error line missing: %q", out)
	}
	if meta.Stored == "" {
		t.Fatal("side file missing")
	}
	if filepath.Ext(meta.Stored) != ".log" {
		t.Fatalf("unexpected side file: %s", meta.Stored)
	}
}

func TestDeterministicStore(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Mode: ModeBalanced, StoreDir: dir}
	raw := strings.Repeat("noise\n", 400)
	_, first := Filter("shell", map[string]any{"command": "ls -la"}, raw, opts)
	_, second := Filter("shell", map[string]any{"command": "ls -la"}, raw, opts)
	if first.Stored == "" || first.Stored != second.Stored {
		t.Fatalf("side file must be deterministic: %q vs %q", first.Stored, second.Stored)
	}
}

func TestCompactOpenAIBody(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Mode: ModeBalanced, StoreDir: dir}
	toolOutput := strings.Repeat("--- PASS: TestX (0.00s)\n", 100) + "--- FAIL: TestY\n    x_test.go:1: boom\nFAIL\n"
	body, _ := json.Marshal(map[string]any{
		"model": "m",
		"messages": []any{
			map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "call_1", "type": "function", "function": map[string]any{
					"name": "shell", "arguments": `{"command":"go test ./..."}`,
				}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": toolOutput},
		},
	})
	out, stats := CompactBody(body, "openai", opts)
	if !stats.Changed || stats.Results != 1 || stats.Stored != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if got := stats.ByTool["shell"]; got.Results != 1 || got.TokensSaved == 0 {
		t.Fatalf("by-tool stats: %+v", stats.ByTool)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	msg := doc["messages"].([]any)[1].(map[string]any)
	content := msg["content"].(string)
	if !strings.Contains(content, "failures only") {
		t.Fatalf("tool result not compacted: %q", content)
	}
	if !strings.Contains(content, "boom") {
		t.Fatalf("failure detail missing: %q", content)
	}
}

func TestCompactAnthropicBody(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Mode: ModeBalanced, StoreDir: dir}
	var status strings.Builder
	status.WriteString("On branch main\nChanges not staged for commit:\n")
	for i := 0; i < 60; i++ {
		status.WriteString("\tmodified:   file" + string(rune('a'+i%26)) + ".go\n")
	}
	status.WriteString("Untracked files:\n")
	for i := 0; i < 60; i++ {
		status.WriteString("\tuntracked-" + string(rune('a'+i%26)) + ".txt\n")
	}
	body, _ := json.Marshal(map[string]any{
		"messages": []any{
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "t1", "name": "shell", "input": map[string]any{"command": "git status"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": status.String()},
			}},
		},
	})
	out, stats := CompactBody(body, "anthropic", opts)
	if !stats.Changed || stats.Results != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	block := doc["messages"].([]any)[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	content := block["content"].(string)
	if !strings.Contains(content, "git status: changed paths only") {
		t.Fatalf("tool result not compacted: %q", content)
	}
}

func TestOffAndNoToolResults(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	out, stats := CompactBody(body, "openai", Options{Mode: ModeOff})
	if string(out) != string(body) || stats.Changed {
		t.Fatal("off mode must not change the body")
	}
	out, stats = CompactBody(body, "openai", Options{Mode: ModeBalanced})
	if string(out) != string(body) || stats.Changed {
		t.Fatal("requests without tool results must not change")
	}
}
