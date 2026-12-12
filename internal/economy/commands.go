package economy

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	goFailure = regexp.MustCompile(`(?i)(--- FAIL|^FAIL\b|panic:|\.go:\d+|build failed|\[build failed\]|undefined:|cannot use|expected|actual|got |want |no test files)`)
	goPass    = regexp.MustCompile(`^(ok\s|--- PASS)`)
	jsFailure = regexp.MustCompile(`(?i)(FAIL|✕|●|Error|expected|received|Tests:|Test Suites:|Snapshots:|Cannot find|assert|timeout|ECONN|npm ERR)`)
	pyFailure = regexp.MustCompile(`(?i)(FAILED|ERROR|^E\s|assert|short test summary|passed|failed)`)
)

// summarizeCommand applies a command-aware summary. It returns false when the
// command is not recognized or the summary would not be smaller.
func summarizeCommand(command, output string, opts Options) (string, bool) {
	if len(output) < 2048 && countLines(output) < 20 {
		return "", false
	}
	cmd := strings.ToLower(command)
	switch {
	case strings.Contains(cmd, "go test") || strings.Contains(cmd, "gotestsum"):
		return summarizeGoTest(output, opts)
	case strings.Contains(cmd, "go build") || strings.Contains(cmd, "go vet") || strings.Contains(cmd, "golangci-lint"):
		return summarizeGoBuild(output, opts)
	case strings.Contains(cmd, "npm test") || strings.Contains(cmd, "npm run test") ||
		strings.Contains(cmd, "pnpm test") || strings.Contains(cmd, "yarn test") ||
		strings.Contains(cmd, "jest") || strings.Contains(cmd, "vitest"):
		return summarizeJS(output, opts)
	case strings.Contains(cmd, "pytest"):
		return summarizePy(output, opts)
	case strings.Contains(cmd, "git status"):
		return summarizeGitStatus(output, opts)
	case strings.Contains(cmd, "git diff") || strings.Contains(cmd, "git show"):
		return summarizeGitDiff(output, opts)
	case strings.Contains(cmd, "git log"):
		return summarizeGitLog(output, opts)
	case strings.HasPrefix(cmd, "rg ") || strings.HasPrefix(cmd, "ripgrep ") || strings.HasPrefix(cmd, "grep "):
		return summarizeMatches(output, opts, "matches")
	case strings.HasPrefix(cmd, "ls") || strings.HasPrefix(cmd, "tree") || strings.HasPrefix(cmd, "find "):
		return summarizeMatches(output, opts, "entries")
	}
	return "", false
}

func summarizeGoTest(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	var failures, passes []string
	for _, line := range lines {
		if goPass.MatchString(strings.TrimSpace(line)) {
			passes = append(passes, strings.TrimSpace(line))
		}
		if goFailure.MatchString(line) {
			failures = append(failures, line)
		}
	}
	var b strings.Builder
	if len(failures) == 0 {
		b.WriteString(fmt.Sprintf("[warden] go test: %d package(s) passed", len(passes)))
		for i, line := range passes {
			if i >= 10 {
				b.WriteString(fmt.Sprintf("\n… %d more", len(passes)-i))
				break
			}
			b.WriteString("\n")
			b.WriteString(line)
		}
	} else {
		b.WriteString(fmt.Sprintf("[warden] go test: failures only (%d relevant line(s))", len(failures)))
		for i, line := range failures {
			if i >= 120 {
				b.WriteString(fmt.Sprintf("\n… %d more failure lines", len(failures)-i))
				break
			}
			b.WriteString("\n")
			b.WriteString(line)
		}
	}
	out := b.String()
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeGoBuild(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	var keep []string
	for _, line := range lines {
		if goFailure.MatchString(line) {
			keep = append(keep, line)
		}
	}
	if len(keep) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[warden] go build: %d relevant line(s)", len(keep)))
	for i, line := range keep {
		if i >= 120 {
			b.WriteString(fmt.Sprintf("\n… %d more", len(keep)-i))
			break
		}
		b.WriteString("\n")
		b.WriteString(line)
	}
	out := b.String()
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeJS(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	var keep []string
	for _, line := range lines {
		if jsFailure.MatchString(line) {
			keep = append(keep, line)
		}
	}
	if len(keep) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[warden] test: failures and summaries only (%d line(s))", len(keep)))
	for i, line := range keep {
		if i >= 120 {
			b.WriteString(fmt.Sprintf("\n… %d more", len(keep)-i))
			break
		}
		b.WriteString("\n")
		b.WriteString(line)
	}
	out := b.String()
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizePy(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	var keep []string
	for _, line := range lines {
		if pyFailure.MatchString(line) {
			keep = append(keep, line)
		}
	}
	if len(keep) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[warden] pytest: failures and summaries only (%d line(s))", len(keep)))
	for i, line := range keep {
		if i >= 120 {
			b.WriteString(fmt.Sprintf("\n… %d more", len(keep)-i))
			break
		}
		b.WriteString("\n")
		b.WriteString(line)
	}
	out := b.String()
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeGitStatus(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	if len(lines) <= 40 {
		return "", false
	}
	var keep []string
	untracked := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "On branch"),
			strings.HasPrefix(trimmed, "Your branch"),
			strings.HasPrefix(trimmed, "Changes to be committed"),
			strings.HasPrefix(trimmed, "Changes not staged"),
			strings.HasPrefix(trimmed, "Untracked files"),
			strings.HasPrefix(trimmed, "Unmerged paths"),
			strings.HasPrefix(trimmed, "modified:"),
			strings.HasPrefix(trimmed, "new file:"),
			strings.HasPrefix(trimmed, "deleted:"),
			strings.HasPrefix(trimmed, "renamed:"),
			strings.HasPrefix(trimmed, "both modified:"):
			keep = append(keep, line)
		default:
			if strings.HasPrefix(line, "\t") {
				untracked++
				if untracked <= 20 {
					keep = append(keep, line)
				}
			}
		}
	}
	if untracked > 20 {
		keep = append(keep, fmt.Sprintf("… %d more untracked entries", untracked-20))
	}
	if len(keep) == 0 {
		return "", false
	}
	out := "[warden] git status: changed paths only\n" + strings.Join(keep, "\n")
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeGitDiff(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	if len(lines) <= 60 {
		return "", false
	}
	var keep []string
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		if strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "index ") ||
			strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") ||
			strings.HasPrefix(line, "@@") || strings.HasPrefix(line, "+") ||
			strings.HasPrefix(line, "-") || strings.HasPrefix(line, "\\ No newline") ||
			strings.HasPrefix(trimmed, "Binary files") {
			keep = append(keep, line)
		}
	}
	if len(keep) == 0 {
		return "", false
	}
	out := "[warden] git diff: context lines omitted, changes only\n" + strings.Join(keep, "\n")
	if capped, ok := capGeneric(out, opts); ok {
		out = capped
	}
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeGitLog(output string, opts Options) (string, bool) {
	lines := strings.Split(output, "\n")
	if len(lines) <= 60 {
		return "", false
	}
	var keep []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "commit ") || strings.HasPrefix(trimmed, "Author:") ||
			strings.HasPrefix(trimmed, "Date:") || strings.HasPrefix(line, "    ") {
			keep = append(keep, line)
		}
		if len(keep) >= 80 {
			break
		}
	}
	if len(keep) == 0 {
		return "", false
	}
	out := "[warden] git log: one block per commit\n" + strings.Join(keep, "\n")
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}

func summarizeMatches(output string, opts Options, noun string) (string, bool) {
	lines := strings.Split(output, "\n")
	if len(lines) <= 60 {
		return "", false
	}
	limit := opts.MaxLines / 2
	if limit < 20 {
		limit = 20
	}
	if limit > 80 {
		limit = 80
	}
	if limit >= len(lines) {
		return "", false
	}
	out := strings.Join(lines[:limit], "\n") + fmt.Sprintf("\n… [warden] %d more %s; narrow the command to see them", len(lines)-limit, noun)
	if len(out) >= len(output) {
		return "", false
	}
	return out, true
}
