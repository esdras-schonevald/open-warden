# Architecture

`open-warden` is a guarded execution layer around an embedded inference engine.
The engine's name, flags and raw output are an implementation detail: the
application only exposes warden concepts (models, budgets, limits, fallbacks).

## Components

```
CLI (cmd/open-warden)
├─ run / agents ──────────────► warden.Runner (one-shot)
│                                ├─ limiter (RPM/TPM/RPD/TPD)
│                                ├─ engine wrapper (engine run --format json)
│                                ├─ usage collector (engine SQLite tree)
│                                └─ report / state
├─ tui ───────────────────────► ui.Model (bubbletea)
│                                └─ warden.Session
│                                   ├─ engineserver (engine serve, HTTP + SSE)
│                                   ├─ gateway (loopback request proxy)
│                                   ├─ limiter / budget watcher
│                                   ├─ review (baseline, rounds, diff, git isolation)
│                                   └─ usage collector
└─ models / providers / doctor / report / validate
```

### One-shot path

`Runner.Run` composes the global prompt, agent prompt, fixed delegation/economy
policies and the task, picks a model through proactive admission, starts the
engine in standalone mode, streams text and enforces the per-run budget. State
and rate-limit windows are persisted in `state.json`; usage is read from the
engine database after each attempt. This path is unchanged by the interactive
mode.

### Interactive path (0.9.0)

1. On the first prompt, `Runner.StartSession` builds the scoped engine config
   (gateway provider overrides, subagent policy, economy, disabled tools) and
   starts `engine serve` on `127.0.0.1:0`.
2. The server prints its URL and a random password on stdout. Warden parses
   both, keeps them in memory, and speaks HTTP Basic Auth to the API. The
   password and engine details are never logged or shown.
3. Warden creates a session, selects the admitted model, and subscribes to the
   SSE event stream.
4. `Session.Send` composes the first prompt once (global + policy + task) and
   later sends only the user's text. Each turn re-runs proactive admission and
   may switch the session model.
5. SSE events are translated into `warden.SessionEvent` values. The UI never
   sees engine event names or API shapes.
6. A budget watcher polls the session tree, updates the usage snapshot and
   interrupts at the ceiling. Interactive sessions run in one permission mode:
   `open` (default) auto-allows every permission request and disables the
   workdir guard; `guarded` auto-allows only allowlisted paths and queues shell
   or external requests to the formal TUI Confirm/Deny panel (the workdir
   guard also enforces symlink checks). One-shot `run`/`agents` remain
   auto-approved.
7. On graceful exit, a persistent session is interrupted if active, compacted
   through the engine compact endpoint, and kept with its local transcript and
   config record; ephemeral sessions (including a second TUI in an already
   locked workdir) are deleted. The engine server process group is terminated
   and the scoped config is removed. Reopening a persistent workdir attaches
   to the saved engine session instead of creating a new one.
8. The interactive plugin also exposes `review_changes`. `Session.Send`
   snapshots the git worktree, index and HEAD as the turn baseline. When the
   agent opens a review, `internal/review` computes the baseline-to-worktree
   delta, builds lexicographic code-file rounds (at most five, non-code files
   in round one), resolves the diagram (deterministic `DiagramProvider` first,
   then the agent fallback, otherwise a non-blocking failure notice) and emits
   a `review_changes` interaction for the full-screen TUI review. Commit uses
   a temporary index and isolated baseline patch with three-way apply, commits
   only the round's implementation hunks, and synchronizes the real index only
   for committed paths so pre-existing staged/unstaged work stays untouched.
   Ambiguous isolation returns `hunk_isolation_failed`; stale worktree/index/
   HEAD state returns `review_stale`; commit failures keep the screen open for
   retry. Only the successful final `review_changes` result carries
   `continue: true`; failed post-commit delivery is persisted as
   `continuation_delivery_failed` without rolling back commits.

The one-shot and interactive paths share the gateway, limiter, state, registry,
usage collector and economy policy, so they cannot drift on enforcement.

## Request flow

```
engine ──► 127.0.0.1:<port>/<provider>/... ──► warden gateway ──► provider
                                                  │
                                                  ├─ proactive admission
                                                  ├─ context window / trim
                                                  ├─ output cap
                                                  └─ SSE usage reconciliation
```

The managed free tier is the only direct path (attestation requires the engine
client). Everything else is proxied. The gateway binds loopback and requires a
per-process token (`x-warden-gateway`).

## Code Mode

On engine >= 2.5.1 warden can enable the engine's Code Mode. `full` sets
`experimental.full_codemode`; the agent writes JavaScript that calls
`tools.shell`, `tools.read`, `tools.edit`, `tools.write` and `tools.websearch`
inside the confined runtime, so intermediate outputs stay in the sandbox and
only the returned value is sent to the model. `repl` adds `codemode_vm`,
`codemode_agents` and `codemode_repl`: persistent top-level state plus
`agent()`, `agent.start()` and `llm()` helpers. `run` defaults to `off`; the TUI
defaults to `full`; `--codemode`/`--no-codemode` override. `execute` is removed
from the disabled-tools list in Code Mode. The catalog prompt is larger than
the direct-tools prompt, so simple one-shot tasks should stay off.

## MCP

Warden exposes a small, engine-owned `mcp.servers` schema (local/remote
transport, command/url, headers, env, cwd, enabled, code_mode, plus an `extra`
escape hatch). It is translated to the engine's MCP configuration; the engine
name and field vocabulary stay internal. `${VAR}` is expanded from the
environment at generation time and never logged. `code_mode` follows the
effective Code Mode by default (true in full/repl, false in off), so MCP tools
are either cataloged through `execute` or exposed directly. Warden never
installs or sandboxes the MCP server; Playwright/Node/Chromium are the user's
responsibility.

## Skills

Skills use the engine's native progressive disclosure. Warden resolves skill
roots (`<workdir>/.warden/skills`, the user config directory and
`skills.paths`), discovers `SKILL.md` files for `warden skills list` and
the TUI `/skills` command, and passes the roots to the engine as
`skills.paths`. The engine catalogs only name and description; the body is
loaded by the `skill` tool when the model invokes it, so unused skills do not
inflate the prompt. Warden does not execute skills itself and does not duplicate
the engine catalog. Native skills require engine >= 2.5.1.

## Image generation

When `image_model` is set, warden injects a separate internal provider
(`siliconflow-images`) that points at the gateway and declares the image model
with `type: image` and text-in/image-out capabilities. The engine's native image
tool is enabled through `experimental.image_generate.model`; the tool stays in
the disabled-tools list when no image model is configured. Image requests are
proxied like any other provider call but skip the chat output cap and context
trim, are admitted by RPM with zero token weight, and add the registry
per-image price to the gateway's image counters. The run budget poller, report
and TUI include that cost.

## Provider balance and session budget

The TUI reads the remaining provider credit when the provider exposes a
balance endpoint (DeepSeek `user/balance`, OpenRouter `credits`; SiliconFlow's
legacy endpoint is best-effort and may return 410). The reading is advisory and
never blocks the session. The effective ceiling is the configured budget,
capped by the balance when it is lower; without either, the default TUI
session budget is US$ 2.00. A zero balance is treated as exhausted, not
unlimited.

## Updates

`internal/update` checks the latest GitHub release with a 24-hour cache and
selects the asset for the detected installation: RPM (verified download plus
`zypper --no-gpg-checks install`), AppImage (verified download plus atomic
rename), or printed instructions for Docker/manual installs. Release assets
include `checksums.txt`. The TUI checks asynchronously, shows `↑ vX` in the
header and runs the upgrade through `/update`; RPM uses `tea.ExecProcess` so
sudo can prompt in the normal terminal.

## Token economy

Economy is application policy, not user prompt text:

- fixed delegation policy (always injected);
- prompt rules per mode;
- engine tool-output caps and compaction settings;
- disabled tools (`question`, `execute`, `experimental_image_generate` by
  default) which removes schemas and the Code Mode catalog from the system
  prompt;
- per-request output cap and hard context window.

Input compaction (0.9.1) runs in the **gateway**, before the provider request:

1. Detect tool results in OpenAI Chat Completions and Anthropic Messages.
2. Remove ANSI, minify valid JSON losslessly, apply command-aware summaries and
   bounded head/tail rules.
3. Store summarized/truncated originals in a side file under the warden state
   directory (`<state dir>/context/`, `0600`), append a metadata entry to
   `index.jsonl`, and send the model a bounded summary plus the absolute path
   for recall.
4. Record bytes before/after and estimated tokens saved in gateway stats and the
   run report, broken down **by tool/category** (`shell`, `read`, `web`,
   `subagent`, MCP tool names); the TUI shows savings in the ECONOMY and BY TOOL sections.

Compaction is deterministic so repeated requests keep a stable prefix. Modes are
`off`, `lossless`, `balanced` (default for economy modes) and `aggressive`.

## Data and persistence

- `state.json`: rate-limit windows and the last 500 run records (flock-protected,
  merged across processes).
- Engine database (`XDG_DATA_HOME/opencode/opencode.db`): per-session tokens,
  cost and messages; read-only access from warden.
- `<state dir>/context/`: side files for reversible tool-output compaction and
  `index.jsonl`, a metadata index consumed by `warden context` and the TUI
  `/context` command. The recall MCP is optional and deferred.
- `<state dir>/review-delivery-failures.json`: explicit `continuation_delivery_failed`
  records keyed by review id, preserving committed round metadata and
  `recovery_required: true` when the final continuation outcome cannot be
  delivered to the agent session.
- `warden gc` prunes side files/index and top-level engine sessions older
  than a cutoff (via the engine CLI); `doctor` reports context/DB sizes and the
  session count. The TUI transcript is persisted per canonical workdir under
  `<state dir>/sessions/` (atomic 0600 JSON records with per-directory locks)
  and remains bounded in memory.
- Temporary scoped engine configs: created with `0600` per run/session and
  removed on exit.

## Security invariants

- API keys come from the environment or secret files; never from `warden.yaml`.
- The engine's URL, password, provider ids and error vocabulary are sanitized
  before reaching users.
- The gateway and the engine server bind loopback only.
- Interactive mode defaults to `permissions.mode: open`; the header/sidebar
  badge shows the active mode and `Ctrl+G` / `/permissions open|guarded`
  switches it live. In `guarded` mode permission grants are scoped to one
  operation (`once`) or rejected; typed text never grants access. The active
  workdir, configured/CLI-supplied paths, warden/engine state directories and
  skill roots are allowlisted explicitly, and a workdir-guard plugin checks
  symlink escapes.
- Interactive sessions persist per canonical workdir with one active session
  per directory and a per-workdir lock; `--ephemeral` keeps the old
  delete-on-exit behavior. One-shot runs keep the existing GC behavior.
- Visual change review commits only paths inside the active workdir and only
  hunks belonging to the current implementation delta. Paths are normalized
  and rejected with `validation_error` (`details.field: "path"`) when unsafe;
  ambiguous hunk isolation blocks the commit without whole-file fallback. The
  review screen exposes only the diagram/unrepresented list, diff, optional
  comment, error (when present) and one Commit action; no cancel button or
  post-commit push/publish flow exists in Warden.

## Distribution

- Docker image: Go binary + engine + runtime tools; `/data` for engine/state.
- AppImage/tarball: self-contained Go binary + engine, `AppRun`/wrapper sets PATH
  and isolates the engine DB; no Docker or system package required.
- RPM: only `/usr/bin/warden` is exposed; the Go binary is installed at
  `/usr/libexec/warden/open-warden` and the bundled engine at
  `/usr/libexec/warden/opencode`. Local `zypper` install is tested. OBS recipe
  and tarball-based source service are in `packaging/obs`; publishing the
  `home:` repo (by-name `zypper install warden`) is the remaining step.

## Testing strategy

- Unit tests for config, limiter, gateway, engine config generation, usage and
  report.
- UI tests for splash/logo, event lifecycles, tool cards and formatting.
- Hermetic integration tests with a fake OpenAI-compatible provider, run
  against the real engine binary when available (`OPENCODE_BIN` or `opencode` in
  PATH). They cover both the one-shot path and the serve/SSE session path,
  including the real `review_changes` plugin/form/commit/continuation flow.
- Real-git review tests cover round splitting, file classification, diagram
  precedence/fallback, binary/rename/deletion diffs, unrelated staged/unstaged
  preservation, overlapping-edit `hunk_isolation_failed`, commit retry, stale
  detection, cancellation and `continuation_delivery_failed` persistence.
  The timeboxed tree-sitter spike found its Go bindings require CGO, which is
  incompatible with the `CGO_ENABLED=0` build; the deterministic provider stays
  behind `review.DiagramProvider` with the agent fallback active.
- PTY smoke tests for the full-screen interface.
- `engine-contract.yml` downloads the pinned engine 2.5.1 and runs the same
  integration tests against it. The Docker image and packages bundle 2.5.1;
  `doctor` reports the version and feature minimums (interactive 2.5.1, image
  2.2.2).
