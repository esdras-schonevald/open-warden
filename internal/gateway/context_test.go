package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/esdras-schonevald/open-warden/internal/registry"
)

func bodyWithMessages(t *testing.T, messages []any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"model": "test", "messages": messages})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func decodeMessages(t *testing.T, body []byte) []any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	messages, ok := doc["messages"].([]any)
	if !ok {
		t.Fatal("messages missing")
	}
	return messages
}

func TestApplyContextWindowDropsOldestMessages(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": strings.Repeat("s", 4000)},
		map[string]any{"role": "user", "content": strings.Repeat("a", 4000)},
		map[string]any{"role": "assistant", "content": strings.Repeat("b", 4000)},
		map[string]any{"role": "user", "content": strings.Repeat("c", 4000)},
		map[string]any{"role": "assistant", "content": strings.Repeat("d", 4000)},
		map[string]any{"role": "user", "content": strings.Repeat("t", 500)},
	}
	result, err := applyContextWindow(bodyWithMessages(t, messages), registry.OpenAI, 5000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if result.trimmedMessages == 0 {
		t.Fatal("expected messages to be trimmed")
	}
	trimmed := decodeMessages(t, result.body)
	if messageRole(trimmed[0]) != "system" {
		t.Fatal("system prompt must be preserved")
	}
	if messageRole(trimmed[len(trimmed)-1]) != "user" {
		t.Fatal("latest user turn must be preserved")
	}
	if len(trimmed) >= len(messages) {
		t.Fatal("oldest messages were not dropped")
	}
	if result.effectiveOutput != 1000 {
		t.Fatalf("effective output = %d, want 1000", result.effectiveOutput)
	}
}

func TestApplyContextWindowKeepsToolCallPairs(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": "rules"},
		map[string]any{"role": "user", "content": strings.Repeat("o", 4000)},
		map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []any{
				map[string]any{"id": "call-1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}},
			},
		},
		map[string]any{"role": "tool", "tool_call_id": "call-1", "content": strings.Repeat("r", 4000)},
		map[string]any{"role": "user", "content": "current task"},
	}
	result, err := applyContextWindow(bodyWithMessages(t, messages), registry.OpenAI, 1500, 300)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := decodeMessages(t, result.body)
	for _, message := range trimmed {
		if hasToolCalls(message) {
			t.Fatal("tool call without its result must not survive")
		}
		if messageRole(message) == "tool" {
			t.Fatal("tool result without its call must not survive")
		}
	}
	if messageRole(trimmed[len(trimmed)-1]) != "user" {
		t.Fatal("latest user turn must be preserved")
	}
}

func TestApplyContextWindowErrorsWhenSystemDoesNotFit(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": strings.Repeat("s", 8000)},
		map[string]any{"role": "user", "content": "task"},
	}
	_, err := applyContextWindow(bodyWithMessages(t, messages), registry.OpenAI, 1500, 500)
	if err == nil {
		t.Fatal("expected a context window error")
	}
}

func TestApplyContextWindowAnthropicDropsOldest(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"model":  "test",
		"system": "rules",
		"messages": []any{
			map[string]any{"role": "user", "content": strings.Repeat("a", 4000)},
			map[string]any{"role": "assistant", "content": strings.Repeat("b", 4000)},
			map[string]any{"role": "user", "content": strings.Repeat("c", 4000)},
			map[string]any{"role": "assistant", "content": strings.Repeat("d", 4000)},
			map[string]any{"role": "user", "content": "current task"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyContextWindow(body, registry.Anthropic, 5000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if result.trimmedMessages == 0 {
		t.Fatal("expected messages to be trimmed")
	}
	trimmed := decodeMessages(t, result.body)
	if role := messageRole(trimmed[len(trimmed)-1]); role != "user" {
		t.Fatalf("latest turn role = %q", role)
	}
}

func TestApplyContextWindowDisabled(t *testing.T) {
	body := bodyWithMessages(t, []any{
		map[string]any{"role": "user", "content": "task"},
	})
	result, err := applyContextWindow(body, registry.OpenAI, 0, 32768)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.body) != string(body) {
		t.Fatal("window disabled must not change the body")
	}
	if result.effectiveOutput != 32768 {
		t.Fatalf("effective output = %d", result.effectiveOutput)
	}
}

func TestApplyContextWindowTrimsAToolLoopAfterTheTask(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": "rules"},
		map[string]any{"role": "user", "content": "task"},
		map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []any{
				map[string]any{"id": "call-1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}},
			},
		},
		map[string]any{"role": "tool", "tool_call_id": "call-1", "content": strings.Repeat("r", 4000)},
		map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []any{
				map[string]any{"id": "call-2", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}},
			},
		},
		map[string]any{"role": "tool", "tool_call_id": "call-2", "content": strings.Repeat("s", 4000)},
		map[string]any{"role": "assistant", "content": "done"},
	}
	result, err := applyContextWindow(bodyWithMessages(t, messages), registry.OpenAI, 2000, 500)
	if err != nil {
		t.Fatal(err)
	}
	if result.trimmedMessages != 2 {
		t.Fatalf("trimmedMessages = %d, want 2 (the oldest tool pair)", result.trimmedMessages)
	}
	trimmed := decodeMessages(t, result.body)
	if messageRole(trimmed[0]) != "system" {
		t.Fatal("system prompt must be preserved")
	}
	if messageRole(trimmed[1]) != "user" || trimmed[1].(map[string]any)["content"] != "task" {
		t.Fatal("the latest user task must be preserved")
	}
	if messageRole(trimmed[len(trimmed)-1]) != "assistant" {
		t.Fatal("the final exchange must be preserved")
	}
	openCalls := 0
	for _, message := range trimmed {
		if hasToolCalls(message) {
			openCalls++
		}
		if messageRole(message) == "tool" {
			openCalls--
		}
	}
	if openCalls < 0 {
		t.Fatal("a tool result survived without its call")
	}
}

func TestApplyContextWindowClampsTheOutputToThePreservedInput(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": "rules"},
		map[string]any{"role": "user", "content": strings.Repeat("a", 12000)},
	}
	result, err := applyContextWindow(bodyWithMessages(t, messages), registry.OpenAI, 4000, 16000)
	if err != nil {
		t.Fatalf("expected the output to be clamped instead of an error: %v", err)
	}
	if result.effectiveOutput <= 0 || result.effectiveOutput >= 16000 {
		t.Fatalf("effective output = %d, want it clamped below 16000", result.effectiveOutput)
	}
	if result.effectiveOutput+estimateInput(result.body) != 4000 {
		t.Fatalf("output %d + input %d should fill the 4000-token window",
			result.effectiveOutput, estimateInput(result.body))
	}
}

func TestApplyContextWindowSplitsInputAndOutput(t *testing.T) {
	body := bodyWithMessages(t, []any{
		map[string]any{"role": "system", "content": "rules"},
		map[string]any{"role": "user", "content": "task"},
	})
	result, err := applyContextWindow(body, registry.OpenAI, 64000, 32768)
	if err != nil {
		t.Fatal(err)
	}
	if result.effectiveOutput != 32768 {
		t.Fatalf("effective output = %d, want 32768", result.effectiveOutput)
	}
	if result.trimmedMessages != 0 {
		t.Fatal("small request must not be trimmed")
	}
}
