# Project state

Last updated: 2026-12-12 (0.9.0 interactive interface).

## Current version

`0.9.0` (the repository tags up to `v0.8.3`; 0.9.0 is the next minor).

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

## Verification

- `go test ./...` and `go vet ./...` pass.
- `TestRunIntegration` (one-shot) and `TestSessionIntegration` (serve/SSE) pass
  against the pinned **engine 2.0.29** and the local 2.3.0. Both are skipped
  when no engine binary is present, so CI stays hermetic.
- PTY smoke test of the TUI with a fake OpenAI-compatible provider: splash,
  logo, version, prompt, streaming, consumption panel, idle and session
  cleanup.
- Race detector on the session/UI packages: clean.

## Known limitations

- Reactive fallback after a mid-turn failure is manual (`Ctrl+R`), not
  automatic; proactive fallback before the turn is automatic.
- Interactive permission prompts are not implemented; `run.auto_approve: true`
  is required. The engine's permission requests are auto-answered in that mode.
- The TUI uses the engine's local HTTP API, documented by the engine as
  experimental. It is pinned and covered by integration tests for 2.0.29.
- `run` still leaves engine sessions in the engine database (existing
  behaviour). GC/retention is milestone 0.10.1.
- Proxy-side tool-output compaction and JSON minification are not implemented
  yet; only tool disabling is active. That is milestone 0.9.1.
- Image generation is disabled by default and not implemented; milestone 0.11.1.
- Playwright is not bundled; only an optional MCP connection is planned.

## Next

0.9.1 — native token economy v1: proxy tool-output compaction, ANSI strip,
JSON minification, command-aware summaries, side-file recall, compression
metrics in the report and TUI. See `docs/ROADMAP.md`.
