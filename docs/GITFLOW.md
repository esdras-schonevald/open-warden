# GITFLOW.md — Git workflow

> Guide to the Git flows of open-warden: how to create branches, commit, open a
> PR, merge, version and tag. **Follow this document** when contributing.

---

## 1. Overview

We adopt a **lean** flow based on short-lived branches and PRs into `master`. We do
not use classic gitflow (`develop` + `release/*` + `hotfix/*`): it adds ceremony
without value for our team size.

```text
master ──●────────────────●───────────────●──────────►
        \              / \             /
         ●──●──●──────●   ●──●──●─────●
        feat/...          fix/...
```

- **`master`** is the only permanent, always-stable branch.
- All work starts from a **short branch** (`<prefix>/...`, e.g. `feat/*`, `fix/*`,
  `docs/*`, `refactor/*`, `test/*`, `chore/*`, `perf/*`).
- Work reaches `master` **only via PR**.
- Each relevant change produces a **semver tag** (§3).

---

## 2. Step by step

### 2.1 Update `master`

```bash
git checkout master
git pull origin master
```

### 2.2 Create the working branch

From the **updated** `master`:

```bash
git checkout -b feat/short-description   # new feature
git checkout -b fix/short-description    # bug fix
```

Naming rules:

- All Conventional Commit prefixes are allowed as branch types: `feat`, `fix`,
  `docs`, `refactor`, `test`, `chore`, `perf`, `ci`, `build`, etc.
- Use `kebab-case`, descriptive and short.
- When the work belongs to a tracked issue, include the key:
  `<prefix>/<KEY>-<slug>` (for example `feat/OW-123-stream-reconnect`).
- When there is no tracked issue key, use `<prefix>/<slug>` (for example
  `fix/gitflow-guide`).

### 2.2.1 Automated agent work

Agent worktrees follow the same convention without a human choosing names:

- **Branch:** `<prefix>/<KEY>-<slug>` when there is a tracked issue key, or
  `<prefix>/<slug>` otherwise.
- **Commit subject:** `<prefix>[(<key>)][!]: <title>` — never include an agent
  name or role in the commit.
- **Commit body/footer:** short lines with context (issue/task key when
  applicable) instead of stuffing everything into the subject.
- **PR title:** the commit subject. **PR body:** the task description and test
  notes.
- **Merge:** performed through the provider's PR merge; the work branch is
  deleted after success. Agents never push directly to `master`.
- **SemVer is not used in branches or commits.** SemVer belongs to tags (§3);
  branches and commits use Conventional Commits.

### 2.3 Implement and stage

```bash
git add <files>
```

> **Remember:** before implementing, read the state documents. When done, update
> `docs/STATE.md`, `docs/ROADMAP.md`, `docs/ARCHITECTURE.md` and `README.md` when
> applicable.

### 2.4 Commit (Conventional Commits)

Format:

```text
<prefix>[(<key>)][!]: <title>[\n\n<body>][\n\n<footer>]
```

Examples:

```text
feat(OW-123): add stream reconnect
fix: recover from engine event stream loss
docs: align git workflow guide
refactor!: drop legacy configuration
```

Common prefixes: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `perf`, `ci`,
`build`.

- `<key>` is the optional task identifier (for example `OW-123`); omit it
  entirely when there is no tracked issue key.
- `!` marks a breaking change.
- The title is short, imperative, lowercased.
- The body and footer are optional; multi-line bodies carry context instead of
  stuffing everything into the subject.

### 2.5 Push and PR

```bash
git push -u origin feat/short-description

gh pr create \
  --base master \
  --title "feat(OW-123): short description" \
  --body "## What changed
- ...

## How to test
- ...

## Checklist
- [ ] Tests green
- [ ] Documents updated"
```

### 2.6 Check conflicts and merge

```bash
gh pr view <number> --json mergeable,mergeStateStatus
```

If there is **no conflict**, merge and delete the branch:

```bash
gh pr merge <number> --merge --delete-branch
```

If there **is** a conflict, resolve locally:

```bash
git checkout feat/short-description
git fetch origin
git rebase origin/master
# resolve conflicts
git add <files>
git rebase --continue
git push --force-with-lease
```

### 2.7 Update local `master`

```bash
git checkout master
git pull origin master
git branch -d feat/short-description
```

---

## 3. Versioning (Semantic Versioning)

After merging, create a **tag** following [SemVer](https://semver.org/):

| Change | Bump | Example |
|---|---|---|
| `fix` | **patch** | `v1.0.0` → `v1.0.1` |
| `feat` | **minor** | `v1.0.0` → `v1.1.0` |
| *breaking change* | **major** | `v1.0.0` → `v2.0.0` |

> **Tag policy: always prefixed with `v`** (e.g. `v1.0.0`). Tags are
> lightweight.

### 3.0 Development version (`0.y.z`)

While the API is not stable, we version in **`0.y.z`** (SemVer: "initial
development; anything may change"). **`v1.0.0`** is only declared when all
roadmap phases are done and the API is considered stable.

### 3.0.1 Tag immutability

From `v0.1.0`, **tags are immutable**: never delete or rewrite a published tag.
Do not reserve version numbers: use the next free tag when the delivery ships
(see `docs/ROADMAP.md`).

### 3.1 Release policy

**One release per tag.** Each published tag triggers the repository's GitHub
Actions workflow; a release never moves. Publish only the tag, never push
`master` directly:

```bash
git describe --tags --abbrev=0
git tag v0.21.0
git push origin v0.21.0
```

---

## 4. Golden rules

- **Never** commit directly to `master`.
- **Never** push directly to `master`; only work branches and tags are pushed.
- **Never** commit secrets (`.env`, keys, tokens).
- **Always** open a PR, even for small changes.
- **Always** delete the branch after merge (`--delete-branch` and local
  `git branch -d`).
- **Always** update the state documents before opening the PR.
- **Always** run before pushing:

```bash
gofmt -l .
go vet ./...
go test ./...
# when the engine contract or interactive session changes:
OPENCODE_BIN=/usr/libexec/warden/opencode go test ./internal/warden -run 'TestRunIntegration|TestSessionIntegration'
```
