# Roadmap

Delivery is token-budgeted, not day-estimated. Budgets use the `deepseek-flash`
registry price (input $0.15/M, output $0.60/M, cache read $0.003/M) and assume
~50% cached input. Treat them as planning envelopes, not guarantees. Record the
actual consumption of every delivery in `docs/STATE.md` using
`warden report --json`.

## Compatibility policy

- `run` and `agents` remain the primary, stateless product. Their CLI, exit
  codes and report JSON are additive-only.
- The interactive interface is additive and uses the engine's local `serve`
  API. It is the only mode that keeps an engine session, and that session is
  ephemeral by default.
- Engine upgrades are isolated in their own delivery and gated by the contract
  suite. Features that require a newer engine are never mixed into a delivery
  that targets the current pinned engine.

## Versioning

Version numbers are assigned when a delivery ships, never reserved in advance.
The milestone table lists work, not promises about tag numbers. A milestone
that has not been delivered has no version; whatever ships next takes the next
free number, even if a different milestone was listed first.

This project is pre-1.0, so SemVer applies with the 0.x convention:

- new features or user-visible behavior: **minor** bump (0.13.x → 0.14.0);
- fixes, docs or packaging only: **patch** bump (0.14.0 → 0.14.1);
- never skip, hold back or reuse a number to match a plan.

Corollary: do not create a tag, a release or a version constant for
undelivered work. If a delivery lands out of order, it takes the next tag and
the previously planned milestone moves to the following free number. Fixing a
number already published is an exception, not a routine: move the tag and
release only while the mistake is still fresh, and record the correction in
`docs/STATE.md`.

## Milestones

| Version | Delivery | Engine | Budget | Status |
|---|---|---|---|---|
| 0.9.0 | Interactive interface (`tui`) with serve+SSE, consumption panel, logo/version, session budget, ephemeral sessions; economy tool disabling | 2.0.29 | $1.50 | done |
| 0.9.1 | Native token economy v1: proxy-side tool-output compaction, ANSI strip, JSON minification, command-aware summaries, side-file recall, compression metrics in report/TUI | 2.0.29 | $1.50 | done |
| 0.10.0 | Context store v2: metadata index (`index.jsonl`), `warden context` CLI, TUI `/context`, stronger subagent delegation policy for high-volume output; recall MCP deferred (optional) | 2.0.29 | $1.00 | done |
| 0.10.1 | Retention/GC: `warden gc` for side files/index and engine sessions, disk/session report in `doctor`, TUI transcript cap | 2.0.29 | $0.50 | done |
| 0.11.0 | Engine upgrade to 2.5.1 + contract suite (2.0.29 baseline, 2.5.1 current), `engine-contract` workflow, version gates in `doctor` | 2.5.1 | $1.50 | done |
| 0.11.1 | Image generation: `--image-model`, registry entry for `siliconflow/Tongyi-MAI/Z-Image-Turbo`, gateway image accounting, per-image budget/report | ≥ 2.2.2 | $1.00 | done |
| 0.12.0 | Code Mode: `off/full/repl`, TUI default full, run default off with `--codemode`, engine gate 2.5.1, benchmark and session tests | 2.5.1 | $1.50 | done |
| 0.12.1 | Token accounting by tool category (shell/read/web/subagent/MCP) in gateway stats, report and TUI | 2.5.1 | $0.50 | done |
| 0.12.2 | General MCP passthrough (thin warden schema + escape hatch), Playwright as an example, MCP + Code Mode composition | 2.5.1 | $1.00 | done |
| 0.13.0 | Evaluate external Headroom/ContextMode using the 0.12.1 by-tool data; decision: defer, collect real by-tool data first | 2.5.1 | $0.50 | decided |
| 0.13.1 | TUI: auto-follow/resize fix, scrolling and navigation hints, plan/agent mode, economy/savings visibility | 2.5.1 | $0.50 | done |
| 0.13.2 | Fix: surface engine startup/version stderr and document Docker `/data` permissions (`--user`/volume ownership) | 2.5.1 | $0.20 | done |
| 0.13.3 | Distribution A+B: AppImage/tarball, openSUSE RPM, `/usr/bin/warden` wrapper, OBS recipe; local `zypper` install tested | 2.5.1 | $0.75 | done |
| 0.14.0 | Skills, provider balance and self-update; TUI Markdown, collapsed details and jump to latest | 2.5.1 | $1.00 | done |
| 0.15.0 | TUI interactive question/confirm tool calls; event-stream reconnect, engine API timeouts/retries and session recovery | 2.5.1 | $1.00 | done |
| 0.15.1 | Document lean Git workflow (`docs/GITFLOW.md`): branches, PRs, Conventional Commits, SemVer tags and release flow | 2.5.1 | — | done |
| 0.15.2 | Align Git workflow guide with upstream: PR-only flow, all Conventional Commit prefixes, optional key, lightweight tags | 2.5.1 | — | done |
| 0.16.0 | TUI single-line live/final tool summary with per-category done/total ratios, tokens and elapsed time | 2.5.1 | $0.50 | done |
| 0.17.0 | TUI async prompt queue: unread/delivered styling, coalesced follow-up batch and context-budget splitting | 2.5.1 | $0.50 | done |
| 0.18.0 | Internal tool guard: per-tool execution timeout and safe read-only retries for execute/shell/MCP tools | 2.5.1 | $0.50 | done |
| 0.18.1 | TUI slash command input cleanup and styled command echo in the transcript | 2.5.1 | $0.20 | done |
| 0.18.2 | Fresh `/update` check, pinned 2.5.1 engine contract CI and keep-only-latest local packaging | 2.5.1 | $0.20 | done |
| 0.19.0 | TUI F2 copy mode toggle: release/restore mouse capture for native terminal selection with hints | 2.5.1 | $0.20 | done |
| 0.19.1 | Fix interactive question/confirm tool result output schemas and add success assertions | 2.5.1 | $0.10 | done |
| 0.20.0 | Automatic reactive fallback + provider cooldown; TUI workdir switching, formal permission panel, shell toggle and allowlist/symlink guard | 2.5.1 | $1.00 | done |
| 0.20.1 | Ignore repository README.md when a skill root is a harness-agnostic repo root | 2.5.1 | $0.05 | done |
| 0.21.0 | TUI interaction click reliability + keyboard controls (Enter confirm, Esc deny, number-key option selection) | 2.5.1 | $0.20 | done |
| 0.22.0 | Open-by-default interactive permissions with visible header/sidebar badge and Ctrl+G / /permissions open|guarded toggle | 2.5.1 | $0.25 | done |
| 0.23.0 | Persistent per-workdir TUI sessions: local transcript/config, locks, exit compaction, automatic resume, --ephemeral, /new and /workdir rekeying | 2.5.1 | $1.00 | done |
| next | Visual change review: TUI `review_changes` diagram + compact diff + optional comment + single Commit, current-implementation hunk-isolated multi-round commits, continuation failure recovery | 2.5.1 | $1.00 | implemented |
| — | Distribution B2: publish the OBS `home:` repo so `zypper install warden` works by name (requires OBS account) | 2.5.1 | $0.50 | planned |

Version numbers in the first column are historical except `next`, which
takes the next free tag when the work ships.

Envelope for the 0.9.0–0.13.3 milestones: **8.5–22.5M input tokens, 0.8–2.2M
output tokens, US$ 1–3 at flash prices**, with a **US$ 4–6 reserve** for rework.
The 0.14.0 delivery adds its own US$ 1.00 envelope. The 0.15.0 delivery adds
another US$ 1.00 envelope.

## 0.9.1 acceptance criteria

1. Tool results sent to providers are compacted deterministically; identical
   history produces identical bytes.
2. ANSI escapes are removed and valid JSON payloads are minified losslessly.
3. Command-aware summaries keep failures, errors, stack traces and exit
   summaries; passing/noisy lines are collapsed for `go test`, `npm/pnpm/yarn
   test`, `pytest`, `git status/diff/log`, `rg/grep`, `ls/tree`.
4. Outputs that are summarized or truncated are written to a side file with
   `0600`; the model receives a bounded summary plus the absolute path for
   recall with its existing `read`/`grep`/`shell` tools.
5. Gateway stats and the run report expose bytes before/after, compacted tool
   results and estimated tokens saved; the TUI consumption panel shows them.
6. Compaction is configurable (`off`, `lossless`, `balanced`, `aggressive`) and
   defaults to `balanced` for economy modes. `off` restores byte-for-byte
   behavior.
7. Gateway, engine, config and UI tests pass; the one-shot and interactive
   integration tests pass against the pinned 2.0.29.

## 0.11.0 acceptance criteria

1. The Docker image pins 2.5.1; the previous 2.0.29 pin remains a supported
   contract baseline for one-shot and interactive paths.
2. The `engine-contract` workflow runs `TestRunIntegration` and
   `TestSessionIntegration` against 2.0.29 and 2.5.1.
3. `warden doctor` reports the engine version and warns when it is below
   the interactive (2.0.29) or image (2.2.2) minimum.
4. CLI flags, exit codes and report JSON remain additive-only.

## 0.11.1 acceptance criteria

1. `--image-model z-image-turbo` (and `image_model` in the config) enables the
   engine's native image tool for `run` and `tui`; without it the tool stays
   disabled.
2. The registry exposes `z-image-turbo` as
   `siliconflow/Tongyi-MAI/Z-Image-Turbo` with text input, image output and a
   per-image price; `warden models` lists it under `IMAGE MODELS`.
3. The image provider is a separate internal provider routed through the
   gateway; injecting it never replaces SiliconFlow's chat models.
4. Image requests skip the chat output cap and context trim, are admitted by
   RPM, and their per-image cost is counted by the gateway and included in the
   budget, report and TUI consumption panel.

## 0.12.0 acceptance criteria

1. `run` defaults to `off`; `--codemode full|repl` enables it. `tui` defaults to
   `full`; `--no-codemode`/`--codemode off` disables it.
2. The engine config receives `experimental.full_codemode` (and the REPL flags
   for `repl`); `execute` is removed from the disabled-tools list in Code Mode.
3. Code Mode is gated to engine >= 2.5.1; `doctor` reports the minimum.
4. A real-engine session test drives an `execute` script and receives only the
   composed result; the TUI header shows the active mode.
5. Benchmark recorded: five 5 KB tool outputs, 203,793 -> 39,823 request bytes
   (~80% fewer) and 7 -> 3 requests.

## 0.12.1 acceptance criteria

1. Gateway stats, report JSON/text and the TUI expose bytes before/after, results
   and estimated tokens saved per tool/category.
2. The breakdown covers shell, read, web, subagent and MCP tool names.
3. The data is additive-only in the report JSON and remains empty when nothing
   was compacted.
4. Unit tests cover the economy aggregation, gateway stats, report text and the
   TUI panel.

## 0.12.2 acceptance criteria

1. A warden-owned `mcp.servers` schema supports local and remote servers,
   inferred transport, environment expansion, `enabled`, `code_mode` and an
   `extra` escape hatch.
2. The translation lands in the engine's `mcp.servers` config without exposing
   engine-specific field names in the public schema.
3. `code_mode` follows the effective Code Mode by default (true in full/repl,
   false in off); explicit overrides are respected.
4. Config validation rejects ambiguous/incomplete servers; unit tests cover the
   mapping and engine config injection.
5. Playwright is documented as an example only; Node/Chromium are not bundled.

## Visual change review acceptance criteria

1. `review_changes` is available only in interactive TUI sessions through the
   form/interaction bridge; invalid input, non-git workdirs, no changes and
   concurrent reviews return structured error envelopes with `continue: false`.
2. A round contains at most five code files sorted lexicographically by path;
   non-code files consume no slots and attach to round one; multi-round commits
   use `<commit_message> (round i/n)` and only the final successful result
   returns `continue: true`.
3. The full-screen review contains only the diagram area (OO class boxes/edges,
   applicable languages, detailed new classes, muted name-only related existing
   classes, compact unrepresented-files list), the modified-code diff (new
   files excluded, zero context, red `-` / green `+`, two columns at >=100
   columns, single column below with no silent clipping, binary/rename/deletion
   handling), optional comment, optional error and one Commit action.
4. Only current-implementation files/hunks are committed using temporary-index
   patch isolation; unrelated staged/unstaged work and same-file pre-existing
   edits are preserved, and overlapping ambiguity blocks with
   `hunk_isolation_failed` without whole-file fallback. Worktree/index/HEAD
   changes after presentation return `review_stale`; hook/git failures return
   `commit_failed` while keeping the screen open for retry; cancellation keeps
   already-committed rounds and commits nothing pending.
5. Deterministic diagram providers stay behind `DiagramProvider` with agent
   fallback and non-blocking failure notices; invalid/unsupported provider
   output falls back as contracted. The tree-sitter spike documented CGO as a
   blocker under `CGO_ENABLED=0`, so v1 ships the fallback path.
6. If final continuation delivery fails after commits succeed, Warden records
   `continuation_delivery_failed` with `continue: false`, `review_id`,
   `all_rounds_committed: true`, `commits`, `recovery_required: true`, persists
   the state for recovery, and never rolls back/duplicates commits or reports
   `continue: true` as delivered.

## Open decisions

- Side files default to `<state dir>/context/`; retention is implemented by
  `warden gc` (0.10.1).
- The recall MCP is optional and deferred; the JSONL index plus the agent's
  existing `read`/`grep`/`shell` tools cover recall for now. General MCP servers
  are now supported through the thin `mcp.servers` schema (0.12.2).
- Full Code Mode is available in 2.5.1 behind `experimental.full_codemode` and
  is now implemented (0.12.0).
- Image generation stays disabled by default until 0.11.1.
