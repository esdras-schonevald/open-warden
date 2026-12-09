package gateway

import (
	"encoding/json"

	"github.com/esdras-schonevald/open-warden/internal/registry"
)

const (
	contextMinInputTokens  = 1024
	contextMinOutputTokens = 256
)

type contextWindowResult struct {
	body            []byte
	effectiveOutput int
	trimmedMessages int
	trimmedTokens   int
}

type contextWindowError struct {
	message string
}

func (e contextWindowError) Error() string {
	return e.message
}

// applyContextWindow trims the oldest conversation messages until the request
// fits the hard context window. The system prompt and the current turn are
// always preserved; a single message that cannot fit is an error.
func applyContextWindow(body []byte, protocol registry.Protocol, window, maxOutput int) (contextWindowResult, error) {
	result := contextWindowResult{body: body, effectiveOutput: maxOutput}
	if window <= 0 {
		return result, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return result, contextWindowError{"request body is not valid JSON"}
	}
	messages, ok := doc["messages"].([]any)
	if !ok || len(messages) == 0 {
		if estimateInput(body) > window {
			return result, contextWindowError{"request exceeds the context window and cannot be trimmed"}
		}
		return result, nil
	}

	systemTokens := systemPromptTokens(doc, messages, protocol)
	available := window - systemTokens - contextMinInputTokens
	if available < contextMinOutputTokens {
		return result, contextWindowError{"context window is smaller than the system prompt plus a minimum response"}
	}
	effective := maxOutput
	if effective <= 0 || effective > available {
		effective = available
	}
	if effective < contextMinOutputTokens {
		effective = available
	}
	result.effectiveOutput = effective
	inputLimit := window - effective

	trailing := trailingTurnStart(messages, protocol)
	if trailing < 0 {
		trailing = len(messages) - 1
	}
	if estimateInput(body) <= inputLimit {
		return result, nil
	}
	if systemTokens+estimateMessages(messages[trailing:]) > inputLimit {
		return result, contextWindowError{"the system prompt and the current turn exceed the context window"}
	}

	trimmed := messages
	for estimateInput(mustMarshal(docWithMessages(doc, trimmed))) > inputLimit {
		index := firstDroppable(trimmed, trailingTurnStart(trimmed, protocol), protocol)
		if index < 0 {
			return result, contextWindowError{"the system prompt and the current turn exceed the context window"}
		}
		drop, next := messageGroup(trimmed, index, protocol)
		result.trimmedTokens += estimateMessages(trimmed[index:next])
		result.trimmedMessages += drop
		trimmed = append(append([]any{}, trimmed[:index]...), trimmed[next:]...)
	}
	result.body = mustMarshal(docWithMessages(doc, trimmed))

	return result, nil
}

func docWithMessages(doc map[string]any, messages []any) map[string]any {
	doc["messages"] = messages
	return doc
}

func mustMarshal(value map[string]any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

func messageRole(message any) string {
	mapping, ok := message.(map[string]any)
	if !ok {
		return ""
	}
	role, _ := mapping["role"].(string)
	return role
}

func hasToolCalls(message any) bool {
	mapping, ok := message.(map[string]any)
	if !ok {
		return false
	}
	calls, ok := mapping["tool_calls"].([]any)
	return ok && len(calls) > 0
}

func hasToolResult(message any) bool {
	mapping, ok := message.(map[string]any)
	if !ok {
		return false
	}
	content, ok := mapping["content"].([]any)
	if !ok {
		return false
	}
	for _, block := range content {
		entry, ok := block.(map[string]any)
		if ok && entry["type"] == "tool_result" {
			return true
		}
	}
	return false
}

func hasToolUse(message any) bool {
	mapping, ok := message.(map[string]any)
	if !ok {
		return false
	}
	content, ok := mapping["content"].([]any)
	if !ok {
		return false
	}
	for _, block := range content {
		entry, ok := block.(map[string]any)
		if ok && entry["type"] == "tool_use" {
			return true
		}
	}
	return false
}

func isSystemMessage(message any, protocol registry.Protocol) bool {
	if protocol == registry.Anthropic {
		return false
	}
	role := messageRole(message)
	return role == "system" || role == "developer"
}

func systemPromptTokens(doc map[string]any, messages []any, protocol registry.Protocol) int {
	if protocol == registry.Anthropic {
		raw, ok := doc["system"]
		if !ok {
			return 0
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return 0
		}
		return len(encoded)/4 + 8
	}
	total := 0
	for _, message := range messages {
		if isSystemMessage(message, protocol) {
			total += estimateMessage(message)
		}
	}
	return total
}

func trailingTurnStart(messages []any, protocol registry.Protocol) int {
	start := -1
	for index, message := range messages {
		if messageRole(message) != "user" {
			continue
		}
		if protocol == registry.Anthropic && hasToolResult(message) {
			continue
		}
		start = index
	}
	return start
}

func firstDroppable(messages []any, trailing int, protocol registry.Protocol) int {
	for index := 0; index < trailing; index++ {
		if !isSystemMessage(messages[index], protocol) {
			return index
		}
	}
	return -1
}

// messageGroup returns how many messages the group removes and the index just
// after the group. Tool calls and their results are always removed together.
func messageGroup(messages []any, index int, protocol registry.Protocol) (int, int) {
	message := messages[index]
	if protocol == registry.Anthropic {
		if hasToolUse(message) {
			next := index + 1
			if next < len(messages) && hasToolResult(messages[next]) {
				next++
			}
			return next - index, next
		}
		return 1, index + 1
	}
	if hasToolCalls(message) {
		next := index + 1
		for next < len(messages) && messageRole(messages[next]) == "tool" {
			next++
		}
		return next - index, next
	}
	if messageRole(message) == "tool" {
		return 1, index + 1
	}
	return 1, index + 1
}

func estimateMessage(message any) int {
	encoded, err := json.Marshal(message)
	if err != nil {
		return 0
	}
	return len(encoded)/4 + 8
}

func estimateMessages(messages []any) int {
	total := 0
	for _, message := range messages {
		total += estimateMessage(message)
	}
	return total
}
