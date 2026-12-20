# Project state

Last updated: 2026-12-20 (visual change review implementation; 0.23.0 remains the current released version).

## Current version

`0.23.0` (tagged `v0.23.0`; the 0.13.0 external-integration evaluation remains a
docs-only decision without its own version bump).

## Delivered

### Unreleased — visual change review

- Added the TUI-only `review_changes` interactive tool and full-screen local
  review mode. One turn can present multiple rounds of at most five code files
  (sorted lexicographically); non-code files do not consume slots and attach to
  round one. Only current-implementation files/hunks from the turn-start git
  baseline are reviewed and committed. The screen contains only the diagram
  area (OO class boxes/edges with applicable languages and new-class details,
  related existing classes muted name-only, compact unrepresented-files list),
  a zero-context diff of modified code files (new files excluded, red `-` /
  green `+`, two columns at >=100 columns and paired single column below,
  binary/rename/deletion handling, no silent clipping), the optional agent
  comment, and one clickable/Enter `Commit` button. No other buttons are shown;
  `Esc`/session interrupt cancels without granting continuation.
- Commit isolation uses a temporary git index and a baseline-to-worktree patch
  applied with three-way isolation to HEAD, then commits only that round and
  updates the real index only for committed paths. Unrelated staged/unstaged
  work and same-file pre-existing edits are preserved; ambiguous overlap blocks
  with `hunk_isolation_failed` and no partial/whole-file fallback. Stale
  worktree/index/HEAD state returns `review_stale`; git/hook failures return
  `commit_failed` while keeping the screen open for retry. Multi-round messages
  use `<commit_message> (round i/n)`.
- Continuation permission is returned only as the successful final
  `review_changes` result with `continue: true`. If the final outcome cannot be
  delivered after all rounds commit, Warden preserves the commits and records
  an explicit `continuation_delivery_failed` envelope (`continue: false`,
  `review_id`, `all_rounds_committed: true`, `commits`, `recovery_required:
  true`) in `<state dir>/review-delivery-failures.json`, emits a recovery
  notice, and never rolls back or duplicates commits. Earlier committed rounds
  also remain committed on cancellation or later errors.
- Diagram generation stays behind `internal/review.DiagramProvider` with a
  non-blocking failure notice and agent-supplied diagram fallback. The
  timeboxed tree-sitter spike found `go-sitter-forest`/`go-tree-sitter-bare`
  require CGO (`import "C"`), incompatible with the current `CGO_ENABLED=0`
  build, so no deterministic provider is shipped yet; provider scope remains
  the round's changed (created/modified) code files with invalid/unsupported
  output falling back as contracted.
- Input validation and errors follow the approved contract: `validation_error`,
  `unsupported_mode`, `not_a_git_repository`, `no_changes`,
  `review_in_progress`, `review_stale`, `hunk_isolation_failed`,
  `commit_failed`, `review_cancelled`, `continuation_delivery_failed`; unsafe
  changed paths map to `validation_error` with `details.field=path`. The new
  interactive plugin tool is permissive at the engine schema boundary so Warden
  can return the structured validation envelope for malformed arguments.

### 0.23.0 — persistent per-directory TUI sessions

- Interactive sessions are keyed by canonical workdir with one active session
  per directory. Warden stores a local versioned transcript and session config
  record (model, agent mode, budget, permission mode) plus a per-directory
  exclusive lock under `<state dir>/sessions/`.
- Graceful TUI exits interrupt an active turn with a bounded wait, compact the
  session through `POST /api/session/:id/compact`, persist the full local
  transcript/config, and keep the engine session instead of deleting it.
  Compaction or interrupt failures save the uncompacted state and never block
  exit.
- Reopening the TUI in the same directory restores the transcript/config and
  reattaches to the engine session id without creating a new session. Explicit
  `-m`, `-b` and `--permissions` flags override and update stored settings;
  config defaults only seed new sessions. Explicit `--agent-mode` is not added
  (agent mode is restored and changed in the TUI).
- `/new` interrupts, deletes the old engine session and removes its record
  without compaction. `/workdir` rekeys the active record and refuses a target
  that already has a persisted session. `--ephemeral` and a second instance
  blocked by the per-directory lock run isolated without reading or writing
  persistent state. A missing engine session produces a notice and a clean new
  session.
- One-shot `run`/`agents` remain unchanged. `--keep-session` is accepted as a
  deprecated no-op because persistence is now the TUI default.

### 0.22.0 — open-by-default TUI permissions with visible toggle

- Interactive permissions are now a single session mode: `open` (default)
  allows shell commands and external paths without confirmation; `guarded`
  keeps the formal Confirm/Deny panels, allowlist auto-approvals and symlink
  workdir guard.
- The TUI shows the active mode prominently in the header (`PERMS OPEN` /
  `PERMS GUARDED`) and sidebar, and toggles it with `Ctrl+G` or
  `/permissions [open|guarded]`. `permissions.mode` in `warden.yaml`
  configures the default for new sessions.
- The workdir guard plugin receives the live mode update and skips prompts in
  `open` mode; toggling to `guarded` re-enables the allowlist and symlink
  checks without restarting the session. One-shot `run`/`agents` remain
  auto-approved.

### 0.21.0 — reliable TUI interaction clicks and keyboard controls

- Fixed option clicks in TUI question panels: hit rows are now derived from the
  actual rendered header/body/status line counts instead of a fixed
  `viewport + 3` offset, and left press/release mouse events are accepted.
- Added TTY-friendly keyboard controls for formal panels: `Enter` confirms
  `confirm` and permission panels, `Esc` denies permission panels, and number
  keys `1`-`9` select question options even when free-text answers are allowed.
  Mouse clicks remain supported outside the TTY.
- Updated panel labels and status hints to expose the keyboard alternatives.

### 0.20.1 — ignore repository README at skill roots

- Skill discovery now skips a top-level `README.md` so a harness-agnostic skill
  repository can use its root (with README and LICENSE) as a `skills.paths`
  entry without reporting the README as an invalid skill. Covered by a
  discovery regression test.

### 0.20.0 — autonomous fallback, TUI permissions and workdir switching

- Interactive sessions now fall back automatically on provider failures covered
  by `fallback.on` (`rate_limit`, `quota`, `unavailable`), respecting the
  fallback chain and retry budget. Each retry uses a fresh message id; the old
  id was deduplicated by the engine and ended the turn without a response. A
  late `session.idle` from the failed attempt cannot complete the retried turn.
- Provider-reported cooldowns (`retryAfterMs`, default 1 minute when absent)
  are persisted as `blocked_until` in the model windows, and the limiter skips
  blocked models proactively on later turns. Manual `Ctrl+R` shares the same
  fresh-id retry path.
- The TUI displays the canonical active workdir in the header, splash and
  sidebar. `/workdir [path]` switches the workdir in-place through the engine
  session move API, preserving the conversation and updating the permission
  state; relative paths resolve from the current workdir.
- Interactive permissions are now formal TUI panels with Confirm/Deny buttons
  (`once` / `reject`, never `always`); typed text and plain Enter cannot grant
  access, and `Esc` denies. Multiple requests are queued and subagent sessions
  are answered on the right session. The interactive defaults are
  `external_directory: ask` and `shell: ask`; `/shell ask|always` toggles
  shell approval per session. One-shot `run`/`agents` remain auto-approved.
- The interactive allowlist automatically covers the active workdir, warden
  config/state directories, engine XDG directories, skill roots,
  `permissions.allowed_paths`, and paths supplied via execution flags/config
  (`--config`, `--workdir`, `--skills`, `--allow-dir`/`--allow-path`,
  `--api-key-file`). A thin workdir-guard plugin resolves symlinks and asks for
  the same formal confirmation when a real target escapes the allowlist.

### 0.19.1 — interactive tool output schemas

- Fixed `question` and `confirm` tool results failing with `Tool result
  declared output without an output schema` after the user clicked/answered.
  The plugin now declares output schemas for `{answer}` and `{confirmed}` and
  the integration test asserts there are no tool failures and that all answer
  contents reach the model.

### 0.19.0 — F2 copy mode toggle

- Added `F2` to release mouse capture (`tea.DisableMouse`) for native terminal
  text selection and copy while preserving keyboard navigation. Pressing `F2`
  again restores mouse cell motion for clickable options/buttons,
  jump-to-latest and wheel scrolling. Footer hints and notices show the active
  mode, and `F2` works even while a question panel is open.

### 0.18.2 — fresh update checks, pinned engine CI and version pruning

- `/update` now always requests a fresh GitHub release check (`force=true`),
  ignores the 24h cache/previous check result and rejects stale background
  results while a forced check is pending. This fixes the TUI staying on an old
  cached latest release.
- `engine-contract` CI only tests the bundled pinned engine 2.5.1; the legacy
  2.0.29 matrix entry was removed and the interactive minimum is now 2.5.1.
  Local TUI/packages always consume the bundled `/usr/libexec/warden/opencode`.
- Packaging now keeps only the newest local versions: `packaging/local-repo.sh`
  deletes older RPMs and repodata before rebuilding, and the RPM/AppImage build
  scripts prune obsolete artifacts from `dist/`.

### 0.18.1 — slash command echo and input cleanup

- Slash commands now clear the textarea and reset its height when executed,
  removing the need to erase the command manually.
- Executed commands are recorded in the transcript as a dedicated styled
  `⌘ /command` line (own foreground/background) before their output; commands
  that clear the screen (`/clear`, `/new`) discard the echo with the rest of the
  transcript. Commands blocked during a turn clear the input and show the
  availability notice without echoing or queueing.

### 0.18.0 — internal tool timeouts and safe retries

- Added an embedded tool-guard plugin for one-shot and interactive engine
  sessions. Every engine tool call except interactive prompts is wrapped with a
  configurable execution timeout (`run.tool_timeout`, default 5m) that aborts
  the tool context and rejects the call even if the underlying process ignores
  cancellation, preventing internal processes from stalling the session.
- Read-only/idempotent tools retry on timeouts and transient errors with
  `run.tool_retries` (default 1, bounded backoff); mutating tools (`execute`,
  shell, edits, writes, patches) are never retried automatically. The guard
  preserves the parent abort signal and skips `question`/`confirm`.

### 0.17.0 — async TUI prompt queue

- The TUI now accepts follow-up messages while a turn is running instead of
  blocking Enter. Unread messages render dimmed gray with a `queued` badge and
  switch to the vivid blue delivered style once the send succeeds; the input
  status shows the pending count.
- Multiple queued messages are coalesced in order into one prompt joined by
  blank lines, saving requests. If the combined batch exceeds the available
  context budget (configured context window or the model's context, minus
  output reserve), the oldest messages that fit are sent first and the newest
  stay queued for the next sequence; a single oversized message is still sent
  alone so the queue cannot stall.
- Send failures restore the batch at the front of the queue without losing the
  messages. `question`/`confirm` interactions keep priority over the queue,
  and slash commands remain blocked while a turn is running.

### 0.16.0 — single-line TUI tool summaries

- Replaced the per-call TUI tool cards with one live activity line showing the
  running tool, per-category `done/total` progress, token delta and elapsed
  time. On turn completion the transient buffer is cleared and a single
  summary line remains (`✓ 18/18 commands - 20/20 reads - 1/2 requests - 1.2k tokens - 5s`).
- Categories cover commands, reads, edits, requests (web/HTTP tools) and other
  tools; failed or interrupted calls appear as `done/total` ratios with `⚠`/`!`
  markers. `Ctrl+O`/`/details` can expand live tool details during the turn;
  singular/plural follows the exact-one rule (`1/1 edit`, `1.2k tokens`).

### 0.15.2 — Git workflow aligned with upstream

- Aligned `docs/GITFLOW.md` with Ensemble's upstream guide: PR-only merges,
  no direct pushes to `master`, all Conventional Commit prefixes, optional issue
  key in `<prefix>[(<key>)][!]: <title>` format, no agent metadata in commits,
  lightweight tags, local branch deletion after merge and removal of release
  instructions handled by GitHub Actions.

### 0.15.1 — Git workflow guide

- Added `docs/GITFLOW.md` documenting the lean branch/PR flow, Conventional
  Commits, SemVer tagging, release automation and pre-push checks. Borrowed and
  adapted from Ensemble's `docs/GITFLOW.md`.

### 0.15.0 — interactive tools and resilient TUI sessions

- Added interactive tool calls to the TUI: `question` asks one question with
  2–3 clickable options plus free-text input (disabled by `--only-options` /
  `only_options`), and `confirm` shows a clickable confirmation button before
  execution. The engine plugin is embedded in the binary and loaded only for
  interactive sessions; `/cancel` dismisses a pending prompt.
- Fixed sessions freezing when the engine event stream drops: the SSE stream
  reconnects with bounded backoff, reconciles the turn outcome through the
  session API, and emits a terminal failure if recovery is impossible. The TUI
  clears streaming state and accepts input again; `Esc` interrupts without
  blocking the event loop and restores state on error.
- Bounded engine HTTP calls with timeouts, retries only for transient
  idempotent GETs, and watches silent turns for missed completion events to
  protect the interface from internal process deadlocks.

### 0.14.0 — TUI polish, skills, balance and updates

- The TUI renders completed assistant blocks as Markdown (glamour/goldmark):
  headings, lists, links, tables and fenced code, cached per message and width.
  Streaming deltas remain plain text, and reasoning/tool output are unchanged.
- Fixed the consumption panel labels: `line()` no longer trims the leading
  indent or the trailing tab stop, so values are separated from labels again.
- Added native progressive-disclosure skills: `skills.paths`, automatic
  `.warden/skills` and user-config discovery, `warden skills list|validate`,
  TUI `/skills`, engine `skills.paths` injection and a `doctor` check. Only the
  name and description are cataloged; the body is loaded on demand.
- TUI details are collapsed by default: reasoning is hidden, tool cards show
  only `⚙ name · status`, and `Ctrl+O`/`/details` expands everything.
- Added a clickable `↓ jump to latest` status bar with the number of lines
  below; `End` re-pins the viewport.
- Added provider balance lookup (DeepSeek, OpenRouter, best-effort SiliconFlow),
  a balance line in the consumption panel, balance-as-limit when no budget is
  set or the balance is lower, and a US$ 2.00 default TUI session budget.
- Added `warden update --check`/`warden update` and TUI `/update` with install
  detection (RPM, AppImage, Docker, manual), release checksum verification and
  atomic AppImage replacement. Release packaging now publishes `checksums.txt`.
- Packaging exposes only `warden`: the Go binary lives at
  `/usr/libexec/warden/open-warden` and `/usr/bin/warden` is the wrapper.
- Correction: this delivery was first tagged `v0.13.4` to avoid colliding with
  a reserved roadmap number. That was wrong under the no-reserved-tags policy
  (see `docs/ROADMAP.md`): it is a minor feature delivery, so the tag and
  release were moved to `v0.14.0` the same day and `v0.13.4` was deleted.

### 0.9.0 — interactive interface

- `warden tui` and bare `warden` on a TTY.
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
  `input_bytes_before/after` and `input_tokens_saved`; the TUI panel shows
  them in its ECONOMY section.
- Tests: economy filter/body unit tests, gateway compaction test, config
  defaults/validation.

### 0.10.0 — context store v2

- JSONL metadata index (`<state dir>/context/index.jsonl`) recording time, tool,
  command, absolute path, original bytes/lines and compaction mode for every
  reversible side file. Appends are serialized; duplicate outputs do not grow
  the index.
- `warden context [--last N] [--json] [--state file]` lists compacted tool
  outputs.
- TUI `/context` shows the most recent entries with size and path.
- Fixed delegation policy now instructs the agent to use the `[warden] full
  output:` path with its existing tools and to delegate high-volume log triage
  and exploration to a subagent.
- Recall MCP remains optional/deferred; the index plus the existing tools covers
  current recall needs.

### 0.10.1 — retention and GC

- `warden gc --older-than 7d` prunes side files and index entries under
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

### 0.11.1 — image generation

- `--image-model <alias>` for `run`/`tui` and `image_model` in the config;
  default alias `z-image-turbo` =
  `siliconflow/Tongyi-MAI/Z-Image-Turbo` (text input, image output,
  US$ 0.005/image).
- The image model is injected through a separate internal provider
  (`siliconflow-images`) routed by the gateway, so SiliconFlow's chat models are
  not replaced. `warden models` lists it under `IMAGE MODELS`.
- The native engine image tool is re-enabled only when an image model is set
  (it stays in the economy disabled-tools list otherwise).
- Gateway: image requests skip the chat output cap and context trim, are
  admitted by RPM with zero token weight, and increment `images`/`image_cost`
  from the registry price.
- Image cost is included in the run budget poller and final cost, in the report
  (`images`, `image_cost`), in `RunRecord` history, and in the TUI consumption
  panel.

### 0.12.0 — Code Mode

- `economy.codemode: off | full | repl`; `run` defaults to `off`, the TUI
  defaults to `full`. `--codemode full|repl` enables it for a run;
  `--no-codemode`/`--codemode off` disables it in the TUI.
- Engine config: `full` sets `experimental.full_codemode`; `repl` also sets
  `codemode_vm`, `codemode_agents` and `codemode_repl`. `execute` is removed
  from the disabled-tools list in Code Mode.
- Code Mode is gated to engine **>= 2.5.1**; `doctor` reports the minimum.
  The TUI header and splash show the active mode.
- Discovery: `full_codemode` moves shell/read/edit/write/websearch into the
  `execute` catalog (direct tools collapse to cancel/question/skill/subagent/
  execute); `repl` adds persistent state plus `agent()`, `agent.start()` and
  `llm()` helpers.
- Benchmark with five 5 KB shell outputs: normal loop 203,793 request bytes /
  7 requests; Code Mode 39,823 / 3 requests (**~80% fewer bytes**, ~51k vs ~10k
  estimated tokens at bytes/4). The fixed catalog prompt is larger
  (10.5k vs 6.6k chars), so simple tasks should stay `off`.
- Integration test runs a real `execute` script through a session; the TUI
  smoke test shows `codemode full` and a normal turn.

### 0.12.1 — token accounting by tool

- `economy.ToolStats` and `BodyStats.ByTool` aggregate results, bytes
  before/after, estimated tokens saved and side files per tool.
- Gateway `Stats.ByTool` exposes the same map; the run report adds
  `input_by_tool` and prints the top categories; the TUI ECONOMY panel adds
  a `BY TOOL` section.
- Categories follow the tool names: `shell`, `read`, `web`, `subagent` and MCP
  tool names. The data is additive and empty when nothing was compacted.
- This is the measurement needed to decide whether external Headroom/ContextMode
  integrations add value over the native compaction.

### 0.12.2 — general MCP

- Warden-owned `mcp.servers` schema: `transport` (local/remote, inferred),
  `url`, `command`, `headers`, `env`, `cwd`, `enabled`, `code_mode` and an
  `extra` escape hatch.
- Translated to the engine's `mcp.servers`; `${VAR}` is expanded from the
  environment at config generation (never logged).
- `code_mode` follows the effective Code Mode by default: true in full/repl,
  false in off; explicit values win. With Code Mode on, MCP tools are exposed
  through the `execute` catalog, enabling chained MCP workflows.
- Config validation rejects ambiguous or incomplete servers.
- Playwright/Sentry examples documented; Node/Chromium are not bundled.

### 0.13.0 — external integration evaluation

Measured native savings on representative samples (balanced mode):

| Category | Before | After | Saved |
|---|---:|---:|---:|
| `go test` output | 6.470 | 186 | 97,1% |
| `git diff` with context | 2.436 | 505 | 79,3% |
| Pretty JSON (`read`) | 22.598 | 18.992 | 16,0% (lossless minify) |
| Prose below the cap (`read`) | 14.160 | 14.160 | 0% |
| Large web output (`webfetch`) | 18.190 | 12.011 | 34,0% (head/tail + side file) |

Decision: **do not bundle Headroom/ContextMode now**. Native compaction covers
command/log/git output strongly; the gaps are prose and lightly formatted JSON.
Headroom could add roughly 10–30% on prose/code-heavy inputs and ContextMode
mostly overlaps with the side-file recall. The 0.12.1 by-tool data is the input
to decide later; an optional external passthrough can be evaluated if real
`read`/`webfetch`/MCP traffic dominates the remaining input budget. No version
bump for this decision.

### 0.13.1 — TUI navigation, plan/agent mode and economy visibility

- Transcript auto-follow is now explicit state: new output stays pinned to the
  bottom; scrolling up stops following and `End` returns to the latest message.
  Resizing reflows the transcript without hiding the newest lines.
- Added navigation: `PgUp`/`PgDn`, `Ctrl+U`/`Ctrl+D`, `Shift+Up`/`Shift+Down`,
  `Home`/`End` and mouse-wheel scrolling. The footer and `/help` expose the keys.
- Added `/plan` and `/agent` (and `Shift+Tab`) for TUI-only mode switching. Plan
  uses the engine's primary `plan` agent, which denies file edits; agent uses the
  default `build` agent. The plan agent now receives the economy-disabled tools
  and no longer inherits the subagent model.
- The consumption panel always shows the active economy mode (including `off`),
  compaction mode, token savings, compaction bytes/results, budget remaining and
  total tokens. The header shows the current plan/agent mode and economy mode.
- Fixed the short-terminal overflow: header and sidebar are constrained to the
  terminal width/height so they cannot push the newest transcript lines away.
- `Enter` sends; `Ctrl+J` and `Alt+Enter` insert a newline, and `Shift+Enter`
  works when the terminal reports it.

### 0.13.2 — engine version diagnostics and Docker volume permissions

- `engine.Version` now captures combined stdout/stderr and sanitizes the engine
  branding, so a failed `--version` reports the real cause (for example an
  `EACCES` under `/data/share/.../log`) instead of a bare `exit status 1`.
- `ensureEngineMin` adds a hint for Docker `--user` runs: the `/data` volume
  must be writable by that UID; the README documents the one-time `chown`.
- Added a unit test with a fake engine that exits 1 with an `EACCES` message.

### 0.13.3 — AppImage, portable tarball and openSUSE RPM

- `packaging/build-appimage.sh` builds a self-contained AppImage (Go binary +
  engine 2.5.1 + AppRun) and a portable `.tar.gz` fallback.
- The AppRun prepends the bundled engine to PATH and isolates the engine session
  DB at `${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db` unless
  the caller provides one. It works with FUSE or
  `APPIMAGE_EXTRACT_AND_RUN=1`/`--appimage-extract-and-run`.
- The `.github/workflows/packaging.yml` workflow builds both artifacts on a
  `v*` tag and attaches them to the GitHub release.
- Verified locally: AppImage `--version`, `models --all`, `doctor` (engine
  2.5.1), and the tarball wrapper. The AppImage is ~127 MB.
- `packaging/build-rpm.sh` builds `warden-0.13.3-0.x86_64.rpm` (119 MB,
  installed size 287 MB) with `/usr/bin/warden` wrapper,
  `/usr/libexec/warden/open-warden` and `/usr/libexec/warden/opencode`.
  Tested in `opensuse/tumbleweed` with
  `zypper --no-gpg-checks install`, then `warden version` and `warden doctor`
  (engine 2.5.1). The RPM is attached to the v0.13.3 release.
- `packaging/local-repo.sh` generates a local `rpm-md` repository (with
  `gpgcheck=0`, since the RPM is unsigned) and the README documents
  `sudo zypper install warden` from it. Verified end-to-end in a Tumbleweed
  container.
- `packaging/obs` has the tarball-based OBS spec/service. Publishing the public
  `home:` repo (so `zypper install warden` works by name everywhere) requires
  an OBS account; that is 0.14.0.

## Verification

- `go test ./...` and `go vet ./...` pass.
- `TestRunIntegration` (one-shot) and `TestSessionIntegration` (serve/SSE) pass
  against the pinned **2.5.1**. They are skipped when no engine
  binary is present, so the normal CI stays hermetic; the `engine-contract`
  workflow downloads the pinned 2.5.1 and runs it explicitly.
- PTY smoke test of the TUI with a fake OpenAI-compatible provider: splash,
  logo, version, prompt, streaming, consumption panel, idle and session
  cleanup.
- TUI navigation/layout: resize keeps the latest message visible, the view never
  exceeds the terminal height, PgUp/End restore follow state, `/plan` and
  `/agent` switch modes, the help panel lists the navigation keys, and a mode
  change requested during a turn is queued and applied when it ends. The engine
  server's `SwitchAgent` endpoint has a unit test and a real-engine plan-session
  integration test on 2.5.1.
- Race detector on the session/UI packages: clean.
- Economy: unit tests for ANSI/JSON, command summaries, generic truncation,
  deterministic side files, OpenAI/Anthropic body rewriting, gateway wiring and
  config defaults/validation.
- End-to-end compaction with the pinned 2.0.29 engine and a fake provider:
  a 300-line `go test`-like output went from 4,947 to 269 bytes (~1,169 tokens
  saved), with one `0600` side file and populated report fields.
- Context store: index/read/append tests, `warden context` text/JSON smoke
  test, TUI `/context` test.
- Retention: context prune test (old file removed, new kept, index rewritten),
  `gc --dry-run`/real smoke test (4.8KB freed), `doctor` disk/session output,
  engine session deletion via the CLI and TUI transcript cap test.
- Image: registry resolution/public ref/image provider/price test, engine config
  injection test, and a gateway test asserting image requests skip the output
  cap and increment images/image cost.
- Code Mode: engine flag injection tests, disabled-tools test, a real-engine
  `execute` session test (2.5.1), TUI default-full smoke test, and the 5x5 KB
  request-byte benchmark.
- Token accounting: economy/gateway/report/UI tests for the by-tool map.
- Engine diagnostics: fake-engine `--version` test asserts stderr is surfaced
  and sanitized.
- MCP: config validation, warden-to-engine mapping (local/remote, env expansion,
  enabled, code_mode default/override, extra) and engine config injection tests.
  No live third-party MCP server is exercised in the hermetic suite.
- Visual change review (unreleased): review-package unit and real-git tests
  for input/path validation, classification, lexicographic round split,
  non-code placement, diagram provider precedence/agent fallback/failure,
  binary/rename/deletion diffs, multi-round messages/outcomes, workdir subdir
  filtering, commit retry, stale detection, cancellation, unrelated staged/
  unstaged preservation, overlapping-edit `hunk_isolation_failed`, and
  `continuation_delivery_failed` envelope/persistence; TUI review rendering
  tests for boxes/edges, muted existing classes, unrepresented list, two/single
  column diffs, binary/rename/deletion, optional comment, one Commit button,
  click/Enter idempotency, commit-failure retry screen, round advancement,
  scrolling, Esc interrupt and terminal error surfacing; Warden fake-server
  tests for form replies, continuation delivery failure recovery, retry, cancel
  preserving committed rounds and error envelopes; real-engine
  `TestSessionIntegrationReviewChanges` covering plugin execution, diagram
  fallback, commit and agent continuation.
- 0.23.0: native Go BDD scenarios for per-workdir session store/locking,
  transcript/config round-trip and precedence, ephemeral/locked isolation,
  /new and /workdir collision, real-engine compact/resume and ephemeral
  deletion.
- 0.22.0: open/guarded permission mode defaults, config/state propagation,
  TUI `/permissions` and `Ctrl+G` toggles, and guarded-mode allowlist tests.
- 0.21.0: TUI question click hit-testing and keyboard confirmation/selection
  tests.
- 0.20.1: skill discovery ignores repository root README.md.
- 0.20.0: automatic provider fallback and fresh-id retry tests, persisted
  limiter cooldown/merge tests, TUI permission panel/queue/shell/workdir tests,
  allowlist and relative move-workdir tests, and engine permission-state/plugin
  config tests.
- 0.19.1: interactive question/confirm output-schema and successful tool-result
  integration assertions.
- 0.19.0: F2 copy-mode toggle, mouse command types, footer/help hints and
  interaction compatibility tests.
- 0.18.2: forced fresh `/update` check, stale-result rejection, pinned 2.5.1
  contract workflow and packaging prune behavior.
- 0.18.1: slash command input cleanup, styled echo and clear/new/blocked
  command tests.
- 0.18.0: tool guard config/plugin injection and real-engine execute timeout
  integration test.
- 0.17.0: prompt queue batching/splitting/priority, unread/delivered styling
  and send-failure restore tests.
- 0.16.0: tool summary category/ratio/grammar, live line, failure/interruption
  and detail cleanup tests.
- 0.15.0: interactive question/confirm panel, engine plugin and form API tests;
  stream reconnect/failure, API timeout/retry, stale-state reconciliation and
  silent-turn recovery tests.
- 0.14.0: Markdown render/cache tests, skills discovery/validation/injection
  tests, balance parsing/lookup tests, and update version-compare, cache and
  install-detection tests.
- `go build ./...`, `go vet ./...` and `go test ./...` pass on the 0.20.0 tree.

## Known limitations

- Visual change review has no deterministic diagram provider yet; the
  provider interface and fallback path are in place, but the CGO requirement
  of the evaluated Go tree-sitter bindings blocks shipping one under the
  current static `CGO_ENABLED=0` build. Agent-supplied diagrams and explicit
  failure notices remain the fallback.
- A `continuation_delivery_failed` state is persisted for recovery and surfaced
  in the TUI/events, but Warden does not automatically resume the agent or roll
  back committed rounds; recovery is explicit.

- The first free-tier limit occurrence still requires the provider response to
  learn its cooldown; after that the persisted `blocked_until` lets the limiter
  skip the model proactively until the window reopens.
- Plugin/form and permission events are engine-local APIs documented as
  experimental; they are pinned and covered by tests for engine 2.5.1.
- Plan mode is an authorization mode, not a sandbox: it denies file-edit tools
  through the engine's `plan` agent, but shell commands still run with the
  container user's permissions.
- The TUI uses the engine's local HTTP API, documented by the engine as
  experimental. It is pinned and covered by integration tests for 2.5.1.
- Input compaction is deterministic and conservative, but it is still lossy at
  the provider boundary; the side file is the source of truth for recall.
- Retention is manual (`gc`); there is no background scheduler. The recall MCP
  is optional and not implemented.
- `run` still leaves engine sessions in the engine database until `gc` runs;
  persistent interactive sessions stay on disk until `/new`, `--ephemeral`, or
  `gc`, while `--ephemeral` sessions are deleted on exit.
- Image generation requires an image model (`--image-model` / `image_model`);
  it is off by default. The TUI shows the image count and cost but does not
  render images inline. The SiliconFlow image endpoint is not exercised by the
  hermetic integration tests (the gateway accounting is covered separately).
  The engine image tool is a background job: a one-shot run can exit before a
  late job, so its cost may miss the final report (the gateway counters remain
  authoritative).
- Playwright is not bundled; only an optional MCP connection is planned.

## Next

Ship the visual change review delivery (commit/PR/release per Gitflow and
user confirmation), then publish the OBS `home:` repository for `warden` so
`sudo zypper install warden` works by name (requires an OBS account/credentials);
the RPM and recipe are already built. It takes the next free tag when it ships. Then revisit an optional external
Headroom/ContextMode passthrough using the by-tool data. There is no stable 1.0
milestone; the product remains experimental. See `docs/ROADMAP.md`.
