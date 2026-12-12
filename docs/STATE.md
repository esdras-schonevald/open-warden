# Project state

Last updated: 2026-12-12 (0.11.0 engine upgrade + contract suite).

## Current version

`0.11.0` (the repository tags up to `v0.8.3`; 0.11.x is the next minor line).

## Delivered

### 0.9.0 — interactive interface

- `open-warden tui` and bare `open-warden` on a TTY.
- Full-screen bubbletea interface: ASCII logo, version under the logo,
  multi-line prompt (`Enter` sends, `Ctrl+J` newline), transcript with
  assistant text, reasoning, tool cards, fallback notices and errors.
- Consumption panel: budget/bar, cost, elapsed, turns, requests main/sub,
  sessions, tokens (input/output/reasoning/cache read/write), per-model cost,
  proactive RPM/TPM/RPD/TPD windows, gateway counters, context window and
  output cap, fallbacks and rate-limit waits.
- Session orchestration over the engine's local `serve` API (SSE): true text
  deltas, tool lifecycle, step cost/tokens and usage events.
- Session budget enforced by a polls + interrupt; `Esc` interrupts the turn,
  `Ctrl+R` retries on the next model after a failure.
- Ephemeral engine sessions by default (`DELETE` on exit, verified 0 rows left);
  `--keep-session` keeps them. `--no-logo` hides the splash logo.
- Auto-approval of engine permission requests while `run.auto_approve: true`;
  interactive permission prompts are intentionally deferred.
- Economy tool disabling: `question`, `execute` (Code Mode) and
  `experimental_image_generate` are removed from the agent by default in
  economy modes (`economy.disable_tools`). Measured on 2.0.29: system prompt
  8,241 → 3,424 chars, tools 12 → 10, ≈1.2k tokens saved per request.
- New shared runtime (`setupGateway`, `Engine.EnvWith`), `limiter.Usage`,
  `gateway.Stats`, and report/UI metrics.
- Docs: `README.md`, `docs/ROADMAP.md`, `docs/ARCHITECTURE.md`, this file.

### 0.9.1 — native token economy v1

- Proxy-side tool-output compaction in the gateway, deterministic per request:
  ANSI stripping, lossless JSON minification, command-aware summaries
  (`go test`/`go build`, npm/pnpm/yarn/jest/vitest, pytest, git status/diff/log,
  large rg/grep/ls/tree) and a bounded head/tail with error-line preservation.
- Modes `off`, `lossless`, `balanced` (default for economy modes) and
  `aggressive`, configured by `economy.input_compaction`; `off` restores
  byte-for-byte behavior.
- Reversible compression: summarized/truncated originals are written to
  `<state dir>/context/` with `0600`; the model receives the absolute path and
  can recall the full output with its existing tools.
- Metrics: gateway `Stats` and the run report expose `compacted_results`,
  `input_bytes_before/after` and `input_tokens_saved`; the TUI panel shows a
  COMPRESSION section.
- Tests: economy filter/body unit tests, gateway compaction test, config
  defaults/validation.

### 0.10.0 — context store v2

- JSONL metadata index (`<state dir>/context/index.jsonl`) recording time, tool,
  command, absolute path, original bytes/lines and compaction mode for every
  reversible side file. Appends are serialized; duplicate outputs do not grow
  the index.
- `open-warden context [--last N] [--json] [--state file]` lists compacted tool
  outputs.
- TUI `/context` shows the most recent entries with size and path.
- Fixed delegation policy now instructs the agent to use the `[warden] full
  output:` path with its existing tools and to delegate high-volume log triage
  and exploration to a subagent.
- Recall MCP remains optional/deferred; the index plus the existing tools covers
  current recall needs.

### 0.10.1 — retention and GC

- `open-warden gc --older-than 7d` prunes side files and index entries under
  `<state dir>/context/`, then deletes top-level engine sessions older than the
  cutoff through the engine CLI (`session delete --standalone`).
- Flags: `--dry-run`, `--no-context`, `--no-sessions`, `--json`, `--state`,
  `--config`; age accepts `7d`, `2w`, `48h`, etc.
- `doctor` now reports the context store size/file count/index entries, the
  engine DB size and the engine session count (warn above 5,000 sessions or
  100 MB of context).
- The TUI bounds its in-memory transcript at 1,000 messages between turns; the
  engine session keeps the full context.
- Side files and the index use a `0600` lock/`index.jsonl`; pruning rewrites the
  index atomically.

### 0.11.0 — engine upgrade and contract suite

- Docker image pinned from 2.0.29 to **2.5.1**.
- `engine-contract` GitHub workflow runs the real-engine one-shot and
  serve/SSE integration tests against **2.0.29** (baseline) and **2.5.1**
  (current pin), with a fake OpenAI-compatible provider and no API keys.
- `engine.Version`/`CompareVersions` and a `doctor` `engine-version` check;
  warns below 2.0.29 (interactive) and notes the 2.2.2 image minimum.
- Both integration tests pass locally against 2.0.29, 2.3.0 and 2.5.1.

## Verification

- `go test ./...` and `go vet ./...` pass.
- `TestRunIntegration` (one-shot) and `TestSessionIntegration` (serve/SSE) pass
  against **2.0.29**, **2.3.0** and **2.5.1**. They are skipped when no engine
  binary is present, so the normal CI stays hermetic; the `engine-contract`
  workflow downloads 2.0.29 and 2.5.1 and runs them explicitly.
- PTY smoke test of the TUI with a fake OpenAI-compatible provider: splash,
  logo, version, prompt, streaming, consumption panel, idle and session
  cleanup.
- Race detector on the session/UI packages: clean.
- Economy: unit tests for ANSI/JSON, command summaries, generic truncation,
  deterministic side files, OpenAI/Anthropic body rewriting, gateway wiring and
  config defaults/validation.
- End-to-end compaction with the pinned 2.0.29 engine and a fake provider:
  a 300-line `go test`-like output went from 4,947 to 269 bytes (~1,169 tokens
  saved), with one `0600` side file and populated report fields.
- Context store: index/read/append tests, `open-warden context` text/JSON smoke
  test, TUI `/context` test.
- Retention: context prune test (old file removed, new kept, index rewritten),
  `gc --dry-run`/real smoke test (4.8KB freed), `doctor` disk/session output,
  engine session deletion via the CLI and TUI transcript cap test.

## Known limitations

- Reactive fallback after a mid-turn failure is manual (`Ctrl+R`), not
  automatic; proactive fallback before the turn is automatic.
- Interactive permission prompts are not implemented; `run.auto_approve: true`
  is required. The engine's permission requests are auto-answered in that mode.
- The TUI uses the engine's local HTTP API, documented by the engine as
  experimental. It is pinned and covered by integration tests for 2.0.29.
- Input compaction is deterministic and conservative, but it is still lossy at
  the provider boundary; the side file is the source of truth for recall.
- Retention is manual (`gc`); there is no background scheduler. The recall MCP
  is optional and not implemented.
- `run` still leaves engine sessions in the engine database until `gc` runs;
  interactive sessions are deleted on exit.
- Image generation is disabled by default and not implemented; milestone 0.11.1.
  The engine now supports it (2.5.1), but warden has not wired the model flag,
  gateway image accounting or per-image budget yet.
- Playwright is not bundled; only an optional MCP connection is planned.

## Next

0.11.1 — image generation: `--image-model`, Z-Image-Turbo registry entry,
gateway image accounting and per-image budget/report. Then 0.12.x optional
Playwright MCP/full Code Mode. See `docs/ROADMAP.md`.
