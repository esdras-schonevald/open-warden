// Package economy implements warden's native token-economy filters.
//
// It runs in the request gateway, after the engine produced a tool result and
// before the request reaches the provider. Filters are deterministic so the
// same conversation history always produces the same provider request. When a
// result is summarized or truncated, the original is stored in a side file and
// the model receives a bounded summary plus the absolute path, so it can recall
// the full content with its existing read/grep/shell tools.
package economy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Mode is the input-compaction policy.
type Mode string

const (
	ModeOff        Mode = "off"
	ModeLossless   Mode = "lossless"
	ModeBalanced   Mode = "balanced"
	ModeAggressive Mode = "aggressive"
)

// Options tunes one filter invocation.
type Options struct {
	Mode     Mode
	StoreDir string
	MaxLines int
	MaxBytes int
}

func (o Options) normalized() Options {
	switch o.Mode {
	case ModeLossless:
		return o
	case ModeBalanced:
		if o.MaxLines <= 0 {
			o.MaxLines = 200
		}
		if o.MaxBytes <= 0 {
			o.MaxBytes = 24 * 1024
		}
	case ModeAggressive:
		if o.MaxLines <= 0 {
			o.MaxLines = 100
		}
		if o.MaxBytes <= 0 {
			o.MaxBytes = 12 * 1024
		}
	default:
		o.Mode = ModeOff
	}
	return o
}

// Meta describes one filtered tool result.
type Meta struct {
	Changed      bool
	Tool         string
	Command      string
	BytesBefore  int
	BytesAfter   int
	LinesBefore  int
	LinesAfter   int
	Stored       string
	Summarized   bool
	Truncated    bool
	JSONMinified bool
	ANSIStripped bool
}

var (
	ansiCSI = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSC = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	// errorish lines are preserved even when the middle of an output is cut.
	errorLine = regexp.MustCompile(`(?i)\b(error|failed|failure|fatal|panic|exception|traceback|denied|not found|cannot|undefined|timeout|assert|expected|got|want)\b`)
)

// Filter compacts one tool result. args is the tool-call input; for the shell
// tool it carries the command used by the command-aware rules.
func Filter(tool string, args map[string]any, output string, opts Options) (string, Meta) {
	opts = opts.normalized()
	meta := Meta{
		Tool: tool, BytesBefore: len(output), LinesBefore: countLines(output),
	}
	if opts.Mode == ModeOff {
		meta.BytesAfter, meta.LinesAfter = meta.BytesBefore, meta.LinesBefore
		return output, meta
	}

	s := stripANSI(output)
	if s != output {
		meta.ANSIStripped = true
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")

	if compacted, ok := minifyJSON(s); ok && compacted != s {
		s = compacted
		meta.JSONMinified = true
	}

	command := ""
	if tool == "shell" || tool == "bash" {
		command = stringArg(args, "command")
		meta.Command = command
	}

	if opts.Mode != ModeLossless {
		if command != "" {
			if summarized, ok := summarizeCommand(command, s, opts); ok {
				s = summarized
				meta.Summarized = true
			}
		}
		if !meta.Summarized {
			if capped, ok := capGeneric(s, opts); ok {
				s = capped
				meta.Truncated = true
			}
		}
		if meta.Summarized || meta.Truncated {
			if opts.StoreDir != "" {
				if path, err := storeOutput(opts.StoreDir, tool, command, output); err == nil {
					meta.Stored = path
				}
			}
			meta.BytesAfter = len(s)
			meta.LinesAfter = countLines(s)
			s = appendMarker(s, meta)
		}
	}

	meta.BytesAfter = len(s)
	meta.LinesAfter = countLines(s)
	meta.Changed = s != output
	return s, meta
}

// BodyStats aggregates the filters applied to one provider request.
type BodyStats struct {
	Changed      bool
	Results      int
	BytesBefore  int
	BytesAfter   int
	LinesBefore  int
	LinesAfter   int
	Stored       int
	Summarized   int
	JSONMinified int
	ANSIStripped int
}

// CompactBody rewrites tool results in a provider request body. protocol is
// "anthropic" or anything else for OpenAI-compatible Chat Completions. It
// returns the original bytes when nothing changed.
func CompactBody(body []byte, protocol string, opts Options) ([]byte, BodyStats) {
	opts = opts.normalized()
	var stats BodyStats
	if opts.Mode == ModeOff || len(body) == 0 {
		return body, stats
	}
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil {
		return body, stats
	}
	var changed bool
	if protocol == "anthropic" {
		changed = compactAnthropic(doc, opts, &stats)
	} else {
		changed = compactOpenAI(doc, opts, &stats)
	}
	if !changed {
		return body, stats
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body, BodyStats{}
	}
	stats.Changed = true
	return out, stats
}

func compactOpenAI(doc map[string]any, opts Options, stats *BodyStats) bool {
	messages, _ := doc["messages"].([]any)
	if len(messages) == 0 {
		return false
	}
	calls := map[string]map[string]any{}
	changed := false
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		if role, _ := msg["role"].(string); role == "assistant" {
			if toolCalls, ok := msg["tool_calls"].([]any); ok {
				for _, tc := range toolCalls {
					call, _ := tc.(map[string]any)
					if call == nil {
						continue
					}
					id, _ := call["id"].(string)
					if id != "" {
						calls[id] = call
					}
				}
			}
		}
	}
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "tool" && role != "function" {
			continue
		}
		id, _ := msg["tool_call_id"].(string)
		call := calls[id]
		tool := ""
		var args map[string]any
		if call != nil {
			if fn, ok := call["function"].(map[string]any); ok {
				tool, _ = fn["name"].(string)
				args = parseArgs(fn["arguments"])
			}
		}
		if tool == "" {
			tool, _ = msg["name"].(string)
		}
		if out, ok := filterOpenAIContent(msg["content"], tool, args, opts, stats); ok {
			msg["content"] = out
			changed = true
		}
	}
	return changed
}

func filterOpenAIContent(content any, tool string, args map[string]any, opts Options, stats *BodyStats) (any, bool) {
	switch c := content.(type) {
	case string:
		out, meta := Filter(tool, args, c, opts)
		addStats(stats, meta)
		if meta.Changed {
			return out, true
		}
	case []any:
		changed := false
		for _, rawPart := range c {
			part, _ := rawPart.(map[string]any)
			if part == nil {
				continue
			}
			if typ, _ := part["type"].(string); typ != "text" {
				continue
			}
			text, _ := part["text"].(string)
			out, meta := Filter(tool, args, text, opts)
			addStats(stats, meta)
			if meta.Changed {
				part["text"] = out
				changed = true
			}
		}
		return c, changed
	}
	return content, false
}

func compactAnthropic(doc map[string]any, opts Options, stats *BodyStats) bool {
	messages, _ := doc["messages"].([]any)
	if len(messages) == 0 {
		return false
	}
	tools := map[string]map[string]any{}
	changed := false
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		blocks, _ := msg["content"].([]any)
		for _, rawBlock := range blocks {
			block, _ := rawBlock.(map[string]any)
			if block == nil {
				continue
			}
			if typ, _ := block["type"].(string); typ != "tool_use" {
				continue
			}
			id, _ := block["id"].(string)
			if id != "" {
				tools[id] = block
			}
		}
	}
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		blocks, _ := msg["content"].([]any)
		for _, rawBlock := range blocks {
			block, _ := rawBlock.(map[string]any)
			if block == nil {
				continue
			}
			if typ, _ := block["type"].(string); typ != "tool_result" {
				continue
			}
			id, _ := block["tool_use_id"].(string)
			use := tools[id]
			tool := ""
			var args map[string]any
			if use != nil {
				tool, _ = use["name"].(string)
				args, _ = use["input"].(map[string]any)
			}
			if out, ok := filterAnthropicContent(block["content"], tool, args, opts, stats); ok {
				block["content"] = out
				changed = true
			}
		}
	}
	return changed
}

func filterAnthropicContent(content any, tool string, args map[string]any, opts Options, stats *BodyStats) (any, bool) {
	switch c := content.(type) {
	case string:
		out, meta := Filter(tool, args, c, opts)
		addStats(stats, meta)
		if meta.Changed {
			return out, true
		}
	case []any:
		changed := false
		for _, rawPart := range c {
			part, _ := rawPart.(map[string]any)
			if part == nil {
				continue
			}
			if typ, _ := part["type"].(string); typ != "text" {
				continue
			}
			text, _ := part["text"].(string)
			out, meta := Filter(tool, args, text, opts)
			addStats(stats, meta)
			if meta.Changed {
				part["text"] = out
				changed = true
			}
		}
		return c, changed
	}
	return content, false
}

func addStats(stats *BodyStats, meta Meta) {
	if !meta.Changed {
		return
	}
	stats.Results++
	stats.BytesBefore += meta.BytesBefore
	stats.BytesAfter += meta.BytesAfter
	stats.LinesBefore += meta.LinesBefore
	stats.LinesAfter += meta.LinesAfter
	if meta.Stored != "" {
		stats.Stored++
	}
	if meta.Summarized || meta.Truncated {
		stats.Summarized++
	}
	if meta.JSONMinified {
		stats.JSONMinified++
	}
	if meta.ANSIStripped {
		stats.ANSIStripped++
	}
}

func parseArgs(raw any) map[string]any {
	switch v := raw.(type) {
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(v), &m) == nil {
			return m
		}
	case map[string]any:
		return v
	}
	return nil
}

func stringArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	s, _ := args[key].(string)
	return strings.TrimSpace(s)
}

func stripANSI(s string) string {
	s = ansiOSC.ReplaceAllString(s, "")
	return ansiCSI.ReplaceAllString(s, "")
}

func minifyJSON(s string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return s, false
	}
	if !json.Valid([]byte(trimmed)) {
		return s, false
	}
	var b bytes.Buffer
	if json.Compact(&b, []byte(trimmed)) != nil {
		return s, false
	}
	return b.String(), true
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func capGeneric(s string, opts Options) (string, bool) {
	lines := strings.Split(s, "\n")
	if len(lines) <= opts.MaxLines && len(s) <= opts.MaxBytes {
		return s, false
	}
	head := opts.MaxLines / 2
	tail := opts.MaxLines - head - 2
	if head < 1 {
		head = 1
	}
	if tail < 1 {
		tail = 1
	}
	if head+tail >= len(lines) {
		return s, false
	}
	kept := make([]string, 0, opts.MaxLines)
	kept = append(kept, lines[:head]...)
	var errors []string
	for _, line := range lines[head : len(lines)-tail] {
		if errorLine.MatchString(line) && len(errors) < 20 {
			errors = append(errors, line)
		}
	}
	if len(errors) > 0 {
		kept = append(kept, "…")
		kept = append(kept, errors...)
	}
	omitted := len(lines) - head - tail
	kept = append(kept, fmt.Sprintf("… [warden] %d lines omitted …", omitted))
	kept = append(kept, lines[len(lines)-tail:]...)
	out := strings.Join(kept, "\n")
	for len(out) > opts.MaxBytes && len(kept) > 6 {
		// Drop from the head first, keeping the tail and the marker.
		kept = kept[1:]
		out = strings.Join(kept, "\n")
	}
	return out, true
}

func appendMarker(current string, meta Meta) string {
	var b strings.Builder
	b.WriteString(current)
	b.WriteString("\n\n[warden] output compacted: ")
	fmt.Fprintf(&b, "%d → %d bytes, %d → %d lines", meta.BytesBefore, meta.BytesAfter, meta.LinesBefore, meta.LinesAfter)
	if meta.Stored != "" {
		b.WriteString("\n[warden] full output: ")
		b.WriteString(meta.Stored)
		b.WriteString(" (use read/grep to inspect)")
	}
	return b.String()
}

func storeOutput(dir, tool, command, output string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(tool + "\x00" + command + "\x00" + output))
	name := sanitizeName(tool) + "-" + hex.EncodeToString(sum[:8]) + ".log"
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		return absolute(path), nil
	}
	if err := os.WriteFile(path, []byte(output), 0o600); err != nil {
		return "", err
	}
	return absolute(path), nil
}

func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func sanitizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "tool"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "tool"
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}
