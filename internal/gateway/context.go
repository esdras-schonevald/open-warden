package gateway

import (
	"encoding/json"
	"fmt"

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

// applyContextWindow trims the oldest droppable messages until the request
// fits the hard context window. The system prompt, the latest user task and
// the final exchange are always preserved; tool calls and their results are
// removed together. The response is clamped to whatever room the preserved
// input leaves.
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

	fixed := fixedTokens(doc, messages, protocol)
	available := window - fixed
	if available < contextMinOutputTokens {
		return result, contextWindowError{fmt.Sprintf(
			"the system prompt and the current turn need %d tokens; the %d-token window leaves %d for the response (minimum %d)",
			fixed, window, available, contextMinOutputTokens,
		)}
	}
	effective := clampOutput(maxOutput, available)
	inputLimit := window - effective
	if estimateInput(body) <= inputLimit {
		result.effectiveOutput = effective

		return result, nil
	}

	trimmed := messages
	for estimateInput(mustMarshal(docWithMessages(doc, trimmed))) > inputLimit {
		index := firstDroppable(trimmed, protocol)
		if index < 0 {
			break
		}
		drop, next := messageGroup(trimmed, index, protocol)
		result.trimmedTokens += estimateMessages(trimmed[index:next])
		result.trimmedMessages += drop
		trimmed = append(append([]any{}, trimmed[:index]...), trimmed[next:]...)
	}
	encoded := mustMarshal(docWithMessages(doc, trimmed))
	result.body = encoded
	result.effectiveOutput = clampOutput(maxOutput, window-estimateInput(encoded))

	return result, nil
}

func clampOutput(maxOutput, available int) int {
	if maxOutput <= 0 || maxOutput > available {
		return available
	}

	return maxOutput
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

// fixedTokens counts the messages the window must always keep: the system
// prompt, the latest user task and the final exchange.
func fixedTokens(doc map[string]any, messages []any, protocol registry.Protocol) int {
	total := 0
	if protocol == registry.Anthropic {
		total += documentTokens(doc["system"])
	}
	protected := protectedIndices(messages, protocol)
	for index, message := range messages {
		if protected[index] {
			total += estimateMessage(message)
		}
	}

	return total
}

func documentTokens(value any) int {
	if value == nil {
		return 0
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return 0
	}

	return len(encoded)/4 + 8
}

func protectedIndices(messages []any, protocol registry.Protocol) map[int]bool {
	indices := map[int]bool{}
	for index, message := range messages {
		if isSystemMessage(message, protocol) {
			indices[index] = true
		}
	}
	if task := trailingTurnStart(messages, protocol); task >= 0 {
		indices[task] = true
	}
	if len(messages) == 0 {
		return indices
	}
	last := len(messages) - 1
	protectedGroup(messages, last, protocol, indices)

	return indices
}

// protectedGroup marks the final exchange, keeping a tool result tied to its
// call (and every sibling result of the same call).
func protectedGroup(messages []any, last int, protocol registry.Protocol, indices map[int]bool) {
	indices[last] = true
	if protocol == registry.Anthropic {
		if hasToolResult(messages[last]) && last > 0 {
			indices[last-1] = true
		}

		return
	}
	if messageRole(messages[last]) != "tool" {
		return
	}
	start := last
	for start > 0 && messageRole(messages[start-1]) == "tool" {
		start--
	}
	if start > 0 && hasToolCalls(messages[start-1]) {
		indices[start-1] = true
	}
	for index := start; index <= last; index++ {
		indices[index] = true
	}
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

func firstDroppable(messages []any, protocol registry.Protocol) int {
	protected := protectedIndices(messages, protocol)
	for index := range messages {
		if protected[index] {
			continue
		}
		_, next := messageGroup(messages, index, protocol)
		if groupTouchesProtected(protected, index, next) {
			continue
		}

		return index
	}

	return -1
}

func groupTouchesProtected(protected map[int]bool, start, end int) bool {
	for index := start; index < end; index++ {
		if protected[index] {
			return true
		}
	}

	return false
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
