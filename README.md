# open-warden

Guarded, budgeted agent execution in a single container.

`open-warden` is an abstraction layer that runs coding agents on top of an
embedded inference engine. It adds what raw agent CLIs lack: **proactive**
rate-limit control, hard per-run cost ceilings, automatic model fallback,
subagent policy, parallel agents in one container, and a detailed usage report
that includes everything subagents consumed.

The engine is an implementation detail: its name, flags and output never reach
the user.

```
┌──────────────────────────────────────────────────────────┐
│ warden (CLI)                                              │
│                                                          │
│  prompts ──► admission ──► run ──► fallback chain         │
│  (global +   (RPM/TPM/     │        (rate_limit/quota/    │
│   per agent)  RPD/TPD)     │         unavailable)         │
│                            ▼                              │
│                     budget poller ──► stop at $ limit     │
│                            │                              │
│                            ▼                              │
│                  usage collector (session tree)           │
│                  main + subagents, per model              │
└──────────────────────────────────────────────────────────┘
```

## Features

1. Runs via `docker run` (no compose required).
2. Proactive RPM, TPM, RPD and TPD limits, defined by the application per
   model.
3. Per-run cost ceiling in USD; the run is interrupted when reached.
4. Automatic fallback on rate limit, insufficient balance, or provider
   unavailability. Rate limits are handled **before** the request: if the
   primary would exceed its window, the next model is used immediately.
5. Multiple agents running in parallel inside the same container, sharing one
   rate-limit ledger.
6. Global prompts plus per-agent prompts.
7. Detailed report: input, output, reasoning, cached tokens, subagent usage,
   request counts, cost, fallback events.
8. Fixed subagent delegation policy (not user configurable) plus a
   configurable subagent model and fallback.
9. Subagent fallback: when the main model falls back (e.g. free tier
   exhausted), subagents move to their fallback model too.
10. The embedded engine is never exposed to users: output and errors are
    sanitized and reported in warden vocabulary.
11. A loopback request gateway puts warden in the path of every provider call
    (per-request RPM/TPM/RPD/TPD) for OpenAI-compatible providers.
12. A built-in model/provider registry works without configuration and exposes
    aliases, labels, context and prices — never raw engine model ids or the
    fallback chain.
13. One-off runs against any OpenAI-compatible endpoint with `--base-url` and
    `--api-key`, still routed through the gateway.
14. An optional full-screen interactive interface (`tui`) with a session
    budget, multi-line prompt and live consumption panel. One-shot `run`/
    `agents` remain stateless and unchanged; interactive sessions persist per
    canonical workdir and resume where they stopped, unless `--ephemeral`.
15. Native proxy-side input compaction: ANSI stripping, lossless JSON
    minification, command-aware tool-output summaries and reversible side
    files, with compression metrics in reports and the TUI.
16. The TUI renders completed assistant blocks as Markdown (headings, lists,
    tables and syntax-highlighted code) while keeping the raw text for copy and
    streaming.
17. Progressive-disclosure skills: only name and description stay in the
    catalog; the body is loaded on demand. `warden skills list|validate`
    and TUI `/skills` make the catalog visible.
18. `warden update` checks the latest GitHub release, shows the right command
    for the installed format and upgrades RPM/AppImage installations.
19. The TUI can display the provider balance when the provider exposes it;
    the balance becomes the session ceiling when no budget is set or when it
    is lower than the configured budget. Otherwise the default session budget
    is US$ 2.00.
20. Tool calls are summarized in one live/final line with per-category
    success/total ratios, token usage and elapsed time; the detail buffer is
    cleared at turn end and reasoning is hidden. `Ctrl+O` or `/details`
    expands live tool details during a turn. Scrolling up shows a clickable
    “jump to latest” bar.
21. TUI follow-up messages can be queued while a turn is running: unread
    messages are dimmed with a `queued` badge and turn blue once sent; multiple
    queued messages are coalesced into one prompt (oldest batch first when the
    context budget is exceeded) so the agent catches up in one request.
22. Engine tool calls are guarded by an execution timeout (`run.tool_timeout`,
    default 5m) and conservative retries (`run.tool_retries`, default 1 for
    read-only/idempotent tools on timeouts or transient errors); mutating
    commands and edits are never retried automatically.
23. Slash commands in the TUI clear the input immediately and render as a
    distinct styled command line in the transcript before their output.
24. `/update` always forces a fresh GitHub release check, local packaging
    scripts prune obsolete versions, and CI only contracts the pinned 2.5.1
    engine.
25. `F2` toggles a native terminal copy/select mode by releasing mouse
    capture, then restores clicks, buttons and wheel scrolling with another
    press.
26. Interactive sessions automatically fall back on provider failures covered
    by `fallback.on`, with a fresh message id per retry; provider cooldowns
    are persisted as `blocked_until` so later turns skip exhausted models
    proactively.
27. The TUI shows the canonical active workdir, switches it in-place with
    `/workdir [path]`, and includes a symlink-escape workdir guard. Permissions
    default to `open` (all tools run without confirmation) with a visible
    header/sidebar indicator and `Ctrl+G` / `/permissions open|guarded`
    toggle; `guarded` opts into formal Confirm/Deny panels and the allowlist.
28. Interactive sessions are persisted per canonical project directory: one
    active session per workdir, local full transcript + session config storage,
    graceful exit compaction, automatic resume on reopen, explicit CLI
    overrides and `--ephemeral` isolation. `/new` replaces the session and
    `/workdir` rekeys it while refusing collisions.
29. Local post-implementation visual change review in the TUI: a single
    Commit screen with an OO class diagram, compact modified-code diff,
    optional comment and bounded rounds of current-implementation hunks.

## Project docs

- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — components, request flow and
  invariants.
- [`docs/ROADMAP.md`](docs/ROADMAP.md) — token-budgeted milestones and the
  compatibility policy.
- [`docs/STATE.md`](docs/STATE.md) — what is delivered, verified and still
  pending.
- [`docs/GITFLOW.md`](docs/GITFLOW.md) — branch, commit, merge, version and
  release workflow.

## Install without Docker

### AppImage (cross-distro)

Download `Warden-<version>-x86_64.AppImage` from the GitHub release, then:

```bash
chmod +x Warden-0.23.0-x86_64.AppImage
mkdir -p ~/.local/bin
mv Warden-0.23.0-x86_64.AppImage ~/.local/bin/warden

warden tui -m deepseek-flash --budget 2.00
warden run -m deepseek-flash "Fix the failing tests"
```

The AppImage bundles the Go binary and the engine. It isolates the engine
session database at `~/.local/share/warden/engine/opencode.db`, so it does not
touch a separate engine installation. If FUSE is unavailable:

```bash
APPIMAGE_EXTRACT_AND_RUN=1 warden tui -m deepseek-flash
```

A portable `Warden-<version>-x86_64.tar.gz` is published alongside it (extract
and use `bin/warden`); it has no FUSE dependency.

### openSUSE RPM / zypper

The GitHub release also carries an RPM (same payload as the tarball):

```bash
curl -LO https://github.com/esdras-schonevald/open-warden/releases/download/v0.23.0/warden-0.23.0-0.x86_64.rpm
sudo zypper --no-gpg-checks install ./warden-0.23.0-0.x86_64.rpm
warden tui -m deepseek-flash --budget 2.00
```

`--no-gpg-checks` is only for this unsigned locally built RPM. For
`sudo zypper install warden` from a repository, the OBS recipe is in
[`packaging/obs`](packaging/obs): add the `home:` repository once, then install
by name:

```bash
sudo zypper addrepo https://download.opensuse.org/repositories/home:/<user>/openSUSE_Tumbleweed/home:<user>.repo
sudo zypper refresh
sudo zypper install warden
```

The OBS recipe repackages the portable tarball; OBS signs the RPM.

For a local repository (no OBS account), build the RPM and run the helper:

```bash
./packaging/build-rpm.sh 0.23.0 2.5.1
./packaging/local-repo.sh 0.23.0
sudo cp dist/repo/warden-local.repo /etc/zypp/repos.d/
sudo zypper refresh
sudo zypper install warden
```

The local repo sets `gpgcheck=0` because the RPM is unsigned; OBS packages are
signed.

## Updating

`warden` checks the latest GitHub release in the background (TUI) or on
`doctor`, with a 24-hour cache. The explicit commands are:

```bash
warden update --check   # show current/latest and the install method
warden update           # download, verify and install (asks for confirmation)
warden update --yes     # no confirmation prompt
```

RPM installations download and verify the release RPM, then run
`sudo zypper --no-gpg-checks install`; OBS users can also keep using
`sudo zypper refresh && sudo zypper update warden`. AppImage installations
replace the running AppImage atomically and ask for a restart. Manual tarball
and Docker installs get the exact commands/URLs instead of an automatic
replacement.

> `sudo zypper dup warden` is **not** the right command: `dup` upgrades the
> distribution. Use `zypper update warden` or `warden update`.

If `open-warden` and `warden` point to different files, `warden update` warns
about the shadowed binary. Remove the older one (for example
`~/.local/bin/open-warden`) so only the installed `warden` is used.

## Quick start with Docker

```bash
# 1. Build or pull
docker pull esdrasschonevald/open-warden:latest

# 2. Run one agent against your repository
docker run --rm -it \
  -e SILICONFLOW_API_KEY -e DEEPSEEK_API_KEY \
  -v "$PWD:/workspace" \
  -v warden-data:/data \
  esdrasschonevald/open-warden:latest \
  run -c /workspace/warden.yaml "Fix the failing tests"
```

`/workspace` is the mounted repository. `/data` is the single persistent
volume: engine credentials/config, rate-limit windows and run history all live
there.

Run several agents in parallel (from `prompt.agents` in the config):

```bash
docker run --rm -it \
  -e SILICONFLOW_API_KEY -e DEEPSEEK_API_KEY \
  -v "$PWD:/workspace" -v warden-data:/data \
  esdrasschonevald/open-warden:latest \
  agents -c /workspace/warden.yaml "Implement the feature described in TASK.md"
```

No compose file is involved. Each invocation is a plain `docker run`.

Discover what is available without any config:

```bash
docker run --rm -e SILICONFLOW_API_KEY esdrasschonevald/open-warden:latest models
docker run --rm esdrasschonevald/open-warden:latest providers
```

> API keys are read from the environment (`SILICONFLOW_API_KEY`,
> `DEEPSEEK_API_KEY`, `ANTHROPIC_API_KEY`, `OPENROUTER_API_KEY`). Never bake
> them into the image.

## Local build

```bash
make build          # dist/warden
make test           # unit + integration tests
./dist/warden run -c warden.yaml "your task"
```

## Engine compatibility

The Docker image and packages bundle engine **2.5.1**, and the TUI/run use
that bundled binary by default. Unit tests stay hermetic; the `engine-contract`
workflow runs the one-shot and serve/SSE integration tests against the pinned
**2.5.1** engine. `warden doctor` reports the engine version and whether it is
new enough for the interactive interface (≥ 2.5.1) and image generation
(≥ 2.2.2).

## CLI

```
warden                     Open the interactive interface (TTY)
warden tui                 Open the interactive interface
warden run [prompt...]     Run one agent
warden agents [task...]    Run every configured agent in parallel
warden models              List available models (alias, context, price)
warden providers           Show provider credential status
warden doctor              Check engine, credentials and state
warden update [--check]    Check for and install the latest release
warden report              Show usage history
warden context             List compacted tool outputs (side files)
warden skills [list|validate] List or validate SKILL.md files
warden gc                  Prune old side files and engine sessions
warden validate            Validate config and print effective policy
warden help [command]      Show help
warden version
```

Every command supports `--help` (for example `warden run --help`).

Common flags for `run` / `agents`:

| Flag | Description |
| --- | --- |
| `-c, --config <file>` | Configuration file (default: `./warden.yaml`, then `$WARDEN_CONFIG`). |
| `--agent <name>` | Agent profile from `prompt.agents`. |
| `-m, --model <model>` | Override the primary model. |
| `--fallback <model>` | Prepend a fallback model. |
| `-b, --budget <usd>` | Override the per-run budget. |
| `-w, --workdir <dir>` | Working directory for the agent. |
| `--prompt-file <file>` | Read the task from a file. |
| `--timeout <duration>` | Run timeout (e.g. `20m`). |
| `--json` | Machine-readable output, including the full report. |
| `-q, --quiet` | Do not stream assistant text. |
| `--base-url <url>` | One-off OpenAI-compatible endpoint; requires `-m`. |
| `--api-key <key>` | Override the provider credential (also `WARDEN_API_KEY`). |
| `--api-key-file <file>` | Read the credential from a file. |
| `--economy <mode>` | Token economy: `off`, `balanced` (default), `aggressive`. |
| `--no-economy` | Disable the economy mode. |
| `--subagents-model <alias>` | Model used by subagents. |
| `--subagents-fallback <alias>` | Subagent fallback model. |
| `--report-file <file>` | Write the run report as JSON while still streaming text. |
| `--image-model <alias>` | Enable the native image tool with this image model (e.g. `z-image-turbo`). |
| `--codemode <mode>` | Code Mode: `off`, `full` or `repl` (`run` defaults to `off`). |
| `--no-codemode` | Disable Code Mode in the interactive interface (TUI defaults to `full`). |

`models` accepts `--all` (include models whose provider key is not set) and
`--json`. `providers` accepts `--json`. Neither needs a configuration file.

The prompt comes from arguments, `--prompt-file`, or stdin when piped.

Exit codes: `0` success, `1` failure, `2` usage error, `3` budget reached.

## Code Mode

On engine 2.5.1+, warden can enable the engine's **Code Mode**: the agent writes
JavaScript that calls tools inside a confined runtime and returns only the
composed result, so intermediate tool outputs never inflate the model context.
This is the same idea as programmatic tool calling / Code Mode.

```bash
warden run --codemode full -m deepseek-flash "Triagem de logs e resumo"
warden tui --codemode repl -m deepseek-flash
warden tui --no-codemode            # TUI defaults to full
```

| Mode | Engine flags | Use |
|---|---|---|
| `off` | none | default for `run`; cheapest fixed prompt |
| `full` | `experimental.full_codemode` | multi-tool tasks; direct tools reduced to `execute` + management |
| `repl` | full + `codemode_vm` + `codemode_agents` + `codemode_repl` | long/TUI sessions; persistent REPL, `agent()` and `llm()` helpers |

The **interactive interface defaults to `full`**; `run` defaults to `off`. The
mode is also configurable:

```yaml
economy:
  codemode: full   # off | full | repl
```

Code Mode requires engine ≥ 2.5.1; `warden doctor` reports the engine
version and the minimum. The system prompt/tool catalog is larger than the
direct-tools prompt, so use `off` for simple one-shot tasks. A synthetic
benchmark with five 5 KB tool outputs showed **~80% fewer request bytes** with
Code Mode (203,793 → 39,823 bytes; 7 → 3 requests). Tool outputs stay in the
sandbox; only the script result reaches the model.

## MCP servers

Warden can connect optional [Model Context Protocol](https://modelcontextprotocol.io/)
servers without bundling Playwright, Node or Chromium. The public schema is
warden-owned and translated to the engine configuration; tools can be used
directly or through Code Mode.

```yaml
mcp:
  servers:
    playwright:
      transport: local
      command: ["npx", "-y", "@playwright/mcp@latest"]
      env:
        PLAYWRIGHT_BROWSERS_PATH: /ms-playwright
      code_mode: true      # default: true when codemode is full/repl
      enabled: true

    sentry:
      transport: remote
      url: https://mcp.sentry.dev/mcp
      headers:
        Authorization: "Bearer ${SENTRY_TOKEN}"
      extra:               # advanced engine fields, passed through
        oauth: false
```

- `transport` is `local` or `remote`; it is inferred from `command`/`url` when
  omitted.
- `${VAR}` is expanded from the environment when generating the engine config;
  values are never logged. Do not put secrets directly in `warden.yaml`.
- `code_mode` defaults to the warden Code Mode: `true` in `full`/`repl`,
  `false` when Code Mode is `off`. With Code Mode on, MCP tools are exposed
  through the `execute` catalog, so the agent can chain them and only the
  composed result reaches the model.
- `extra` is an escape hatch for advanced engine fields; warden-owned fields
  win. Only connect trusted servers: an MCP server can expose tools that change
  files or run commands, and its tool definitions consume context.
- Warden does not install or sandbox MCP servers. Playwright/Cypress/Node/
  Chromium are the user's responsibility (a separate image or sidecar is fine).

## Skills

Skills are optional instructions loaded **on demand**. Warden exposes the
engine's native `SKILL.md` discovery: the catalog carries only each skill's
name and description, and the body enters the context only when the model
invokes it. This keeps the base prompt small while still letting the agent
follow specialised procedures for a step such as editing code or reviewing a
change.

Warden discovers skills in:

- `<workdir>/.warden/skills`
- `$XDG_CONFIG_HOME/open-warden/skills` (usually `~/.config/open-warden/skills`)
- every directory listed in `skills.paths`

A skill is a directory with a `SKILL.md` (or a top-level `<name>.md`).
Register extra roots in `warden.yaml`:

```yaml
skills:
  paths:
    - ./team-skills
```

Example `team-skills/go-edit/SKILL.md`:

```markdown
---
name: go-edit
description: Use when about to edit Go code, before changing files.
---
# Editing Go

- Read the surrounding package and tests first.
- Keep the diff minimal; run `go test ./...` before finishing.
```

- The description is the trigger. Write it as "Use when ..." so the model can
  decide when the step applies.
- Set `disable-model-invocation: true` in the frontmatter to hide a skill from
  the model and keep it user-invoked only.
- Skills loaded once remain in the session history until compaction; the
  savings come from not sending every body up front.
- `warden skills list` shows the catalog and roots; `warden skills
  validate` fails on malformed names, unterminated frontmatter or other
  warnings. Both accept `--workdir` and `--json`.
- In the TUI, `/skills` shows the same catalog.
- Native skills require engine `>= 2.5.1`; `warden doctor` reports it.
  Treat a skill like code: only load directories you trust, because its body
  can instruct the agent to run commands.
- The engine also auto-discovers its own native directories (for example
  `.opencode/skills`, `~/.config/opencode/skills` and `.claude/skills`). Those
  skills work even though `warden skills list` only reports the roots
  above.

## Interactive mode

`warden` (or `warden tui`) opens a full-screen interface. It is an
**additive** mode: one-shot `run`/`agents` behavior is unchanged.

- **Full screen** with a multi-line prompt (`Enter` sends; `Ctrl+J`,
  `Alt+Enter` or `Shift+Enter` when the terminal reports it adds a line).
- **Auto-follow transcript**: new output stays pinned to the bottom; scroll up
  with `PgUp`/`PgDn`, `Ctrl+U`/`Ctrl+D`, `Shift+Up`/`Shift+Down`, the mouse
  wheel or `Home`/`End`. While scrolled up, the status line shows a clickable
  `↓ jump to latest · N lines below` bar; `End` also returns and re-pins.
- **Plan and agent modes**: `Shift+Tab` toggles them, and `/plan` or `/agent`
  selects one explicitly. Plan mode uses the engine's planning agent, which
  denies file edits; agent mode allows them.
- **Workdir and permissions**: the canonical active workdir is shown in the
  header, splash and sidebar. `/workdir [path]` switches to another project
  directory in the same session, preserving the conversation. Permissions are
  a single session mode shown prominently as `PERMS OPEN` or
  `PERMS GUARDED` in the header (and `perms` in the sidebar):
  - `open` is the default: shell commands and external paths run without
    confirmation;
  - `guarded` asks for shell commands and access outside the allowlist through
    formal Confirm/Deny panels; confirms grant only the current operation
    (`once`), typed text cannot unlock access, and the active workdir,
    warden/engine config/state dirs, skill roots, `permissions.allowed_paths`
    and CLI-supplied paths are allowlisted automatically (with the symlink
    guard active).
  Toggle with `Ctrl+G` or `/permissions [open|guarded]`; the mode can also be
  configured with `permissions.mode` in `warden.yaml`.
- **Interactive tool calls**: the TUI exposes `question`, `confirm`,
  `review_changes` and the permission panel to the agent. `question` asks one
  question with 2-3 clickable options plus a free-text answer (disabled when
  the agent passes `--only-options` / `only_options`); in the TTY, number
  keys `1`-`9` select options without a mouse. `confirm` and permission panels
  accept `Enter` to confirm and `Esc` to deny/cancel, and remain clickable
  outside the TTY. Use `/cancel` to dismiss a pending prompt or deny a
  permission request.
- **Visual change review**: after an implementation the agent can call
  `review_changes` to open a local review screen for the turn's current
  implementation. The screen shows an OO class diagram (new classes detailed,
  related existing classes muted, applicable languages), any unrepresented
  files, a zero-context diff of modified code files (red `-` / green `+`, two
  columns at 100+ columns or single column below; binary, rename and deletion
  placeholders), the optional agent comment, and one `Commit` button. `Enter`
  or a click commits the round; no other button is shown and `Esc` interrupts
  the pending review. Code files are committed in lexicographic rounds of at
  most five, while non-code files ride in the first round. Only hunks from the
  current turn are committed through a temporary git index; pre-existing
  staged/unstaged work is preserved or the commit is blocked with
  `hunk_isolation_failed`. Commit failures keep the screen open for retry; a
  successful final round is the only `continue: true` outcome. If that outcome
  cannot be delivered, Warden records `continuation_delivery_failed` with the
  committed rounds, `recovery_required: true` and never rolls back or
  duplicates commits. Diagram generation failures are non-blocking notices.
- **Slash commands**: typing `/...` and pressing `Enter` clears the input
  immediately and records the command as a distinct styled line in the
  transcript, followed by its output. Commands are unavailable while a turn is
  running.
- **Copy mode**: press `F2` to release mouse capture for native terminal
  selection/copy (`copy mode · drag to select · f2 restore mouse`); press `F2`
  again to restore clickable options, jump-to-latest and mouse-wheel scrolling.
  Keyboard navigation keeps working in copy mode.
- **Consumption panel** with budget used, remaining and percentage, tokens
  (input/output/reasoning/cache/total), requests, per-model cost, proactive
  rate-limit windows, gateway counters, the active economy/compaction mode and
  input-compaction savings by tool (bytes and estimated tokens).
- **Streaming** assistant text and fallback notices. Tool calls are summarized
  in one line with per-category `done/total` ratios, tokens and elapsed time
  (`✓ 18/18 commands - 20/20 reads - 1/2 requests - 1.2k tokens - 5s`); the
  live line becomes the final summary and the detail buffer is cleared at turn
  end. `Ctrl+O` or `/details` expands live tool details; reasoning is hidden by
  default.
- **Async prompt queue**: while a turn is running, `Enter` queues follow-up
  text instead of blocking. Queued messages render dimmed gray with a
  `queued` badge and switch to the blue delivered style once sent. Multiple
  queued messages are joined with blank lines into one prompt; when they
  exceed the available context budget the oldest batch is sent first and the
  rest stay queued for the next sequence. Slash commands remain unavailable
  while a turn is running.
- **Session budget**: `--budget` is enforced across the session; when it is not
  set, the provider balance is used when available, otherwise the default is
  US$ 2.00. `/balance` refreshes the reading and `/budget` changes the limit.
  Balance lookup is best-effort: DeepSeek and OpenRouter expose endpoints;
  SiliconFlow's legacy `user/info` currently returns HTTP 410, so the default
  budget applies there. `Esc` interrupts the current turn.
- **Updates**: the header shows `↑ vX.Y.Z` when a newer release exists; `/update`
  downloads and installs it through the detected package format.
- **Project sessions**: one persistent session per canonical workdir. Opening
  the TUI in the same directory restores the transcript, model, agent mode,
  budget and permission mode, and continues the same engine session. Graceful
  exits compact the session first; `/new` replaces it without compaction and
  `--ephemeral` runs an isolated session that is deleted on exit. A second TUI
  opened in a directory already in use runs ephemeral with a notice.
- **ASCII logo** and the warden version. Hide the logo with `--no-logo`.
- **Code Mode on by default** (`full`); disable with `--no-codemode` or
  `--codemode off`.

```bash
warden tui -c warden.yaml -m qwen-coder-30b --budget 2.00
# or, on a TTY:
warden
```

With Docker, the interface needs a TTY:

```bash
docker run --rm -it \
  -e SILICONFLOW_API_KEY -e DEEPSEEK_API_KEY \
  -v "$PWD:/workspace" -v warden-data:/data \
  esdrasschonevald/open-warden:latest \
  tui -c /workspace/warden.yaml
```

### Docker data volume permissions

The container writes its engine database, logs and state under `/data`. If you
run with `--user "$(id -u):$(id -g)"` against a volume created by an earlier
root run, the engine may fail with `EACCES` under `/data` or with
`check engine version ... exit status 1`. Fix the volume ownership once:

```bash
docker run --rm -v warden-data:/data alpine chown -R "$(id -u):$(id -g)" /data
```

Alternatively, run the container as root (omit `--user`). The same applies to a
bind-mounted `/data` directory.

Interactive mode defaults to `permissions.mode: open`, so shell commands and
external paths run without confirmation; one-shot `run`/`agents` remain
auto-approved. Use `Ctrl+G` or `/permissions guarded` to opt into formal
Confirm/Deny approvals for shell commands and non-allowlisted paths. In guarded
mode permission grants are scoped to one operation and typed confirmations
never unlock access. Plan mode is an authorization mode, not a sandbox: it
denies file-edit tools, while shell commands still run with the container
user's permissions. The same flags as `run` apply, except `--json`,
`--quiet`, `--prompt-file`, `--report-file` and `--timeout`.

Commands inside the interface: `/model <alias>`, `/workdir [path]`,
`/permissions [open|guarded]`, `/budget <usd>`, `/cost`, `/context`,
`/plan`, `/agent`, `/mode`, `/cancel`, `/clear`, `/new`, `/help`, `/quit`.
`Ctrl+G` toggles `open`/`guarded` at any time.

## Usage examples

### Discover models

```bash
warden models
```

No configuration file is needed. By default this lists models whose provider
has a key configured, plus the managed `free-tier` models. Use `--all` to see
every model known to the application.

```
ALIAS             LABEL               CTX      $IN/M     $OUT/M
qwen-coder-30b    Qwen3 Coder 30B     262k       0.07       0.28
glm-5.3-flash     GLM-5.3 Flash       200k       0.15       0.50
deepseek-flash    DeepSeek Flash      128k       0.15       0.60
```

The list is intentionally small: **alias, label, context, input price, output
price**. Models, providers, prices and limits are built into the application;
they cannot be overridden by configuration. The underlying engine model id and
fallback chain stay internal.

`warden models --json` returns the same fields for a UI, and
`warden models qwen-coder-30b` shows one entry.

### Run with an alias

```bash
warden run -c warden.yaml -m qwen-coder-30b --budget 2.00 \
  "Fix the failing tests"
```

Aliases are resolved internally; `-m` also accepts a raw provider/model id for
administrative use. A reference may carry a reasoning variant suffix, for
example `siliconflow/zai-org/GLM-5.3-Flash#high`, `free-tier/glm-5.3-flash#low`
or `free-glm#low`. The suffix is preserved for the engine and ignored when
resolving the model, its price and its limits.

### Image generation

The engine's native image tool is off by default. Attach an image model to a
run or to the interactive session:

```bash
warden run -m qwen-coder-30b --image-model z-image-turbo "Draw a lighthouse"
warden tui -m qwen-coder-30b --image-model z-image-turbo
```

The default alias is `z-image-turbo`, which maps to
`siliconflow/Tongyi-MAI/Z-Image-Turbo` (text input, image output,
**US$ 0.005/image**). It is listed by `warden models` under `IMAGE MODELS`.
The image provider is a separate internal provider routed through the gateway,
so injecting the image model never replaces SiliconFlow's chat models.

Image requests are admitted against the model's RPM window, counted by the
gateway and added to the run/session cost and budget. The report includes
`images` and `image_cost`; the TUI shows the count and cost in the consumption
panel. Without `--image-model` (or `image_model` in the config), the image tool
stays disabled.

The engine's image tool runs as a **background job**. In the TUI the cost
appears when the job completes; a one-shot `run` may exit before a late job, in
which case that image cost is not in the final report. The gateway counters
remain authoritative.

### One-off endpoint without config

```bash
warden run \
  --base-url https://api.deepseek.com \
  --api-key "$DEEPSEEK_API_KEY" \
  -m deepseek-flash \
  "Fix the failing tests"
```

The custom endpoint still goes through the local gateway. `--api-key` alone
overrides the credential of the provider selected by `-m`/config, without
changing the provider. Prefer `--api-key-file` or `WARDEN_API_KEY` to keep the
key out of shell history.

### Run every configured agent in parallel

```bash
warden agents -c warden.yaml "Implement the feature described in TASK.md"
```

### Check providers and credentials

```bash
warden providers
```

No configuration file is needed.

```
PROVIDER     UPSTREAM                              ENV                        STATUS
deepseek     https://api.deepseek.com              DEEPSEEK_API_KEY           configured
siliconflow  https://api.siliconflow.com/v1        SILICONFLOW_API_KEY        configured
```

The command never prints key values. Use `warden doctor` to check the
engine, state directory, gateway and model catalog as well:

```bash
warden doctor -c warden.yaml
```

### Reports

```bash
warden report -c warden.yaml --last 20
warden report -c warden.yaml --json
```

### Docker with an env file or secret

```bash
# env file (chmod 600, never committed)
docker run --rm -it --env-file ./warden.env \
  -v "$PWD:/workspace" -v warden-data:/data \
  esdrasschonevald/open-warden:latest \
  run -c /workspace/warden.yaml -m qwen-coder-30b "Fix the tests"

# Docker secret: name the variable <ENV>_FILE
docker run --rm -it \
  -e SILICONFLOW_API_KEY_FILE=/run/secrets/siliconflow \
  -v /run/secrets:/run/secrets:ro \
  -v "$PWD:/workspace" -v warden-data:/data \
  esdrasschonevald/open-warden:latest \
  models
```

## How requests flow

The gateway is always on for pay-as-you-go providers:

```
engine -> 127.0.0.1:<random>/<provider> -> warden gateway -> provider
```

Before forwarding, the gateway estimates the request weight and checks the
application-defined RPM, TPM, RPD and TPD windows for the model. If a window is
closed, it waits up to 20 seconds and then returns 429; actual tokens from the
response (including SSE usage frames) reconcile the estimates. This is **per
request**, so tool calls and subagent requests are covered too.

- **OpenAI-compatible providers** (SiliconFlow, DeepSeek, OpenRouter and
  `--base-url`) are proxied transparently.
- **Anthropic** is proxied through its native `/v1/messages` protocol, with
  streaming usage merged from `message_start`/`message_delta`.
- **Managed free tier** is the only direct path: the engine's free models
  require client attestation, which a local proxy would break. Publicly these
  models are always shown as provider `free-tier`; the engine provider id never
  appears in output.
- Other providers are rejected with a clear error instead of silently bypassing
  the gateway.

The engine always runs in standalone mode so that the generated provider
configuration and credentials apply to the run.

## Configuration

Models, providers, prices and limits are **not** configurable: they are part of
the application. The config selects behavior only.

```yaml
model: qwen-coder-30b
fallbacks:
  - glm-5.3-flash
  - deepseek-flash
budget: 2.00

# Optional native image generation. The default alias is z-image-turbo
# (siliconflow/Tongyi-MAI/Z-Image-Turbo, $0.005/image).
# image_model: z-image-turbo

subagents:
  model: free-glm
  fallback_model: deepseek-flash

economy:
  mode: balanced
  input_compaction: balanced

prompt:
  global_file: prompts/global.md
  agents:
    builder:
      prompt_file: prompts/builder.md
      workdir: /workspace

skills:
  paths:
    - ./team-skills

run:
  timeout: 30m
  tool_timeout: 5m
  tool_retries: 1
  poll_interval: 2s
  auto_approve: true
```

See [`warden.example.yaml`](warden.example.yaml) for the complete reference.

Provider credentials come from the environment. `warden providers` shows
the expected variables and which ones are configured.

## Built-in registry

The application ships with this provider set:

| Provider | Credential | Protocol |
| --- | --- | --- |
| `siliconflow` | `SILICONFLOW_API_KEY` | OpenAI-compatible, proxied |
| `deepseek` | `DEEPSEEK_API_KEY` | OpenAI-compatible, proxied |
| `openrouter` | `OPENROUTER_API_KEY` | OpenAI-compatible, proxied |
| `anthropic` | `ANTHROPIC_API_KEY` | Anthropic `/v1/messages`, proxied |
| `free-tier` | none | managed free models, direct |

`free-tier` is the public identity for the engine's managed free models
(`free-glm`, `free-deepseek`, `free-minimax`, `free-longcat`). Internally they
map to the engine's own provider; that name never appears in `models`,
`providers`, reports or errors. They can also be referenced as
`free-tier/<model>` (for example `free-tier/glm-5.3-flash` or
`free-tier/deepseek-flash`; the legacy `free-tier/deepseek-v4.1-flash` keeps
working), with an optional variant suffix.

Every model has application-defined context, price and rate limits. The
list is deliberately curated; use `warden models --all` to see everything
and `warden models --json` for machine consumption.

## Token economy

The **delegation policy is fixed** and always injected into the main prompt.
It cannot be viewed or changed by users: it defines when and how to delegate,
what never to delegate, and that the primary agent remains accountable.
Users can only choose the subagent model and fallback.

Economy mode adds prevention rules on top:

| Mode | Prompt rules | Tool output | Compaction |
|---|---|---|---|
| `off` | none | engine default | engine default |
| `balanced` (default) | selective reads, summaries, artifacts | 200 lines / 20 KB | keep 8k / buffer 16k |
| `relaxed` | selective reads, summaries, artifacts | 200 lines / 20 KB | keep 16k / buffer 32k |
| `generous` | selective reads, summaries, artifacts | 200 lines / 20 KB | keep 32k / buffer 64k |
| `aggressive` | stricter | 100 lines / 10 KB | keep 4k / buffer 8k |

When economy is on, `question`, `execute`, the engine's management/automation
tools, video generation and image generation (unless `image_model` is set) are
disabled by default. Removing a tool also removes its JSON schema and, for
`execute`, the Code Mode catalog from the system prompt. On the current engine
that is about **1.2k fewer tokens per request**. Set `economy.disable_tools: []`
to keep everything, or list specific tools:

```yaml
economy:
  mode: balanced
  disable_tools: [question, execute, generate_image, generate_video]
```

### Input compaction

Tool results are compacted in the request gateway, before they reach the
provider. The filter is deterministic (the same history produces the same
bytes) and never touches user, system or assistant messages.

| Mode | What it does |
|---|---|
| `off` | nothing; byte-for-byte behaviour |
| `lossless` | strips ANSI escapes and minifies valid JSON |
| `balanced` (default) | lossless + command-aware summaries + a bounded head/tail |
| `aggressive` | stricter bounds (100 lines / 12 KB) |

Command-aware rules cover `go test`/`go build`, `npm`/`pnpm`/`yarn`/`jest`/
`vitest`, `pytest`, `git status`/`git diff`/`git log`, and large `rg`/`grep`/
`ls`/`tree` output. Failures, errors, stack traces and summaries are kept;
noise and passing lines are collapsed.

When a result is summarized or truncated, the original is stored under the
warden state directory (`<state dir>/context/`, `0600`) and the model receives
the summary plus the absolute path. It can recall the full output with its
existing `read`, `grep` or `shell` tools, so compaction is reversible.

Reports and the TUI consumption panel expose `compacted_results`,
`input_bytes_before/after`, `input_tokens_saved` and a **by-tool** breakdown
(`shell`, `read`, `web`, `subagent`, MCP tool names) so you can see where the
input budget goes. Configure it with:

```yaml
economy:
  mode: balanced
  input_compaction: balanced  # off | lossless | balanced | aggressive
```

Inspect the stored side files with:

```bash
warden context --last 20
warden context --json
```

### Retention and cleanup

```bash
warden gc --older-than 7d --dry-run   # preview
warden gc --older-than 7d             # side files + engine sessions
warden gc --older-than 30d --no-sessions
```

`gc` prunes side files and their index entries, then deletes engine sessions
older than the cutoff through the engine CLI. Use `--no-context` or
`--no-sessions` to scope it, and `--json` for machine output. `warden
doctor` reports the context store size/file count, the engine DB size and the
session count. The TUI keeps its in-memory transcript bounded between turns
and persists the complete transcript/config per project under the warden state
directory; graceful exits compact the engine session, while `--ephemeral`
deletes its isolated session on exit.

The output cap is **independent of the mode**: `economy.max_output_tokens`
defaults to **32768**, and an explicit `0` disables the cap. The
`--max-output` flag overrides it per run (same K/M suffixes). The gateway
applies it to `max_tokens`, `max_completion_tokens`, `max_output_tokens` or
Anthropic `max_tokens`, never raising a smaller value chosen by the caller.

### Measured savings

Representative samples through the native compaction (balanced mode, bytes):

| Category | Before | After | Saved |
|---|---:|---:|---:|
| `go test` output (200 pass + failures) | 6.470 | 186 | **97,1%** |
| `git diff` with context lines | 2.436 | 505 | **79,3%** |
| Pretty JSON (`read`) | 22.598 | 18.992 | **16,0%** (lossless minify) |
| Prose below the cap (`read`) | 14.160 | 14.160 | 0% |
| Large web output (`webfetch`) | 18.190 | 12.011 | **34,0%** (head/tail + side file) |

Command/log/git output is already well covered. The remaining gaps are prose
and lightly formatted JSON; the by-tool breakdown (`input_by_tool`) shows how
much of a real run falls into those buckets. Headroom could add roughly 10–30%
on prose/code-heavy inputs, and ContextMode mostly overlaps with the side-file
recall already implemented. Neither is bundled; the decision is to collect real
by-tool data first and only add an optional external passthrough if the gap
justifies the extra runtime/licence.

### Hard context window

`context_window` sets a hard input+output budget in tokens (plain number,
`64K` or `2M`; K = 1000, M = 1000000):

```yaml
context_window: 64K
```

The gateway trims the oldest user/assistant messages until the request fits,
removing tool calls and their results together. The system prompt and the
current turn are always preserved; a single message or the system prompt that
does not fit is an error (HTTP 413, `context_overflow`). The effective output
is `min(max_output_tokens, window - system - min_input)`; the output cap is a
ceiling, so a window smaller than the configured output clamps the response.
The window must not exceed the model context (validated at startup), and the
report records `context_window`, `context_trimmed_messages`,
`context_trimmed_tokens` and `context_effective_output`.

```bash
warden run --economy aggressive "Task"
warden run --no-economy "Task"
warden run --economy balanced --subagents-model qwen3-30b "Task"
warden run --economy relaxed --context-window 128K --max-output 32K "Task"
```

`off` disables only warden's economy policy. The engine's own defaults and any
global engine config still apply.

## Proactive rate limiting

Limits are application-defined per model and stored as sliding windows
persisted in the state file, so they survive across `docker run` invocations
that share the `/data` volume. Windows are consumed **per request** by the
gateway; direct free-tier runs use a pre-flight estimate reconciled from
session usage:

| Window | Meaning |
| --- | --- |
| RPM | Requests in the last 60 seconds. |
| TPM | Estimated tokens in the last 60 seconds. |
| RPD | Requests in the last 24 hours. |
| TPD | Estimated tokens in the last 24 hours. |

Before each dispatch the warden estimates the request weight
(`prompt_chars / estimate_divisor + output_headroom`) and checks the windows.
If the primary model has no room, the **next model in the fallback chain is
selected immediately** — no 429, no wait. When every model is blocked:

- `wait_when_all_blocked: true` sleeps until the nearest window opens;
- `false` fails fast with a `rate_limit` error.

Actual token usage is reconciled into the windows after the run, so estimates
never drift for long. Subagent tokens are counted in the report and in the
budget; TPM windows track dispatches made by warden, while subagent model
fallback uses its own proactive admission check (`subagents.fallback_model`).

## Fallbacks

The chain is `model` → agent fallback → CLI fallback → `fallbacks`.

- **Proactive** (before the request): rate-limit windows.
- **Reactive** (after the request): `rate_limit`, `quota`
  (balance/credits), `unavailable`, timeouts.

Every decision is recorded in the report with from/to, reason, scope
(`main` or `subagents`) and timestamp.

Subagent fallback is enabled with `fallback.subagents: true`: whenever the
main model moves to a fallback, the subagent policy is regenerated with
`subagents.fallback_model` before the next run.

## Cost control

`budget` is enforced **per run**. While the agent streams, a poller reads the
run's session tree every `run.poll_interval` and sums cost, including
subagents; at the ceiling the run is interrupted and reported as
`budget_exceeded` (exit code 3).

Cost comes from provider-reported pricing when available. The built-in price
table acts as a lower bound, so the ceiling also works for free tiers that
report zero cost. For a custom `--base-url` whose model is not in the registry,
there is no price information and the budget cannot be computed.

## Prompts

Prompts are composed in this order:

1. `prompt.global` / `prompt.global_file` — applied to every agent;
2. `prompt.agents.<name>.prompt` / `prompt_file` — per agent;
3. the task prompt (CLI/stdin).

`warden agents` runs every agent in `prompt.agents` concurrently, capped by
`max_parallel`. All agents share one limiter, so the combined traffic respects
the configured windows.

## Reports

Every run ends with a report like:

```
=== warden report | builder | ses_... ===
status: ok_with_fallback (budget $2.00, spent $0.041200)
tokens:
  main         in=15230 out=840 reasoning=1200 cache_read=40960 cache_write=0 requests=6 cost=$0.031000
  subagents    in=4210 out=210 reasoning=90 cache_read=10240 cache_write=0 requests=2 cost=$0.010200
  total        in=19440 out=1050 reasoning=1290 cache_read=51200 cache_write=0 requests=8 cost=$0.041200
by model:
  siliconflow/zai-org/GLM-5.3-Flash  in=15230 out=840 ... cost=$0.031000
  deepseek/deepseek-flash            in=4210  out=210 ... cost=$0.010200
fallback events:
  [main] siliconflow/... → deepseek/deepseek-flash (12:03:11) reason=rate_limit
input compaction: results=8 bytes=120000→18000 saved_tokens≈25500
images: count=2 cost=$0.0100
duration: 84.2s
```

Subagent consumption is collected by walking the session tree, so delegated
work is never invisible. History is persisted in the state file and available
via `warden report` (or `report --json`).

`--report-file <path>` writes the same report as JSON while keeping normal text
streaming on stdout. This is the integration path for external orchestration
(claim/run/log/usage scripts): the caller gets `id`, `status`, `model`,
`economy_mode`, `subagents_model`, `fallback_events`, `budget`, the full
`usage` tree (including `sessions` and subagent splits) without parsing logs.

Output-limit fields:

- `output_cap_applied`: requests where the gateway lowered the output cap.
- `output_cap_tokens`: cap value used.
- `output_truncated`: responses that actually stopped at the cap
  (`finish_reason=length`, Anthropic `max_tokens`, Responses
  `max_output_tokens`).

`capped` is not "bytes removed". The model never generates beyond the cap, so
the removed content is not observable; `truncated` is the real signal.

## Integrating with an orchestrator

Any scheduler that used to spawn a raw agent CLI can shell out to warden and
consume machine-readable results:

```bash
warden run \
  -c /workspace/warden.yaml \
  --agent coder \
  --workdir /workspace/.worktrees/coder \
  --budget 2.00 \
  --json \
  --prompt-file /tmp/task.md
```

The JSON document contains `status`, `model`, `fallback_events`, `usage`
(main/subagents/total and per model) and the final `output` — enough to feed an
external ledger without parsing logs. Exit code `3` means the budget ceiling
was reached, `1` means failure, `0` success.

This one-process-per-item model maps directly onto watcher-style
orchestrators: unique sessions, isolated workdirs, proactive limits shared
through the state volume, and no engine details to scrape.

## Credentials

- Keys are read from the environment. `warden.yaml` never contains key values.
- `--api-key`, `--api-key-file` and `WARDEN_API_KEY` override the credential
  for a single run; they are never written to disk.
- `warden providers` shows which variables are configured without
  revealing them.
- `<ENV>_FILE` is supported for Docker/Kubernetes secrets (for example
  `SILICONFLOW_API_KEY_FILE=/run/secrets/siliconflow`).
- Logs, reports and JSON output redact key material; the gateway binds to
  `127.0.0.1` and requires a per-process token.

## Security notes

- The container runs with the mounted workspace as its working directory and
  auto-approves tool execution by default (`run.auto_approve`). Mount only the
  repository the agent should touch.
- Do not mount the Docker socket or your home directory into the container.
- Pass provider keys as environment variables, never in the config file.

## Publishing

Pushing a `v*` tag runs `.github/workflows/release.yml`: it lints/tests, builds the
Docker image, pushes `vX.Y.Z` and `X.Y.Z`, updates `latest` only for the highest
tag, and creates a GitHub release for that highest tag. Configure the repository
secrets `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN`; without them the image is
built but not pushed.

For a backfill or a re-run, use **Actions → release → Run workflow** with the tag
name (e.g. `v0.11.1`). The job checks out that tag but runs the workflow from the
default branch, so older tags can be published without moving their commits.

Manual fallback:

```bash
IMAGE=esdrasschonevald/open-warden make push VERSION=0.1.0
```

Requires `docker login` (or `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN`).

## License

GPL-3.0. See [LICENSE](LICENSE).
