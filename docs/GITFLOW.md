# GITFLOW.md — Git workflow

> Guide to the Git flows of open-warden: how to create branches, commit, open a
> PR, merge, version and publish. **Follow this document** when contributing.

---

## 1. Overview

We adopt a **lean** flow based on short-lived branches and PRs into `main`. We do
not use classic gitflow (`develop` + `release/*` + `hotfix/*`): it adds ceremony
without value for our team size.

```text
main ──●────────────────●───────────────●──────────►
        \              / \             /
         ●──●──●──────●   ●──●──●─────●
        feat/...          fix/...
```

- **`main`** is the only permanent, always-stable branch.
- All work starts from a **short branch** (`feat/*`, `fix/*`, `docs/*`, `test/*`,
  `refactor/*` or `chore/*`).
- Work reaches `main` **only via PR** (maintainers may use a local `--no-ff`
  merge only when a PR is impossible; never commit directly on `main`).
- Each relevant change produces a **semver tag** and a **release** (§3).

---

## 2. Step by step

### 2.1 Update `main`

```bash
git checkout main
git pull origin main
```

### 2.2 Create the working branch

From the **updated** `main`:

```bash
git checkout -b feat/short-description   # new feature
git checkout -b fix/short-description    # bug fix
git checkout -b docs/short-description   # documentation
```

Naming rules:

- `feat/<description>` — new feature
- `fix/<description>` — bug fix
- `docs/<description>`, `test/<description>`, `refactor/<description>`,
  `chore/<description>` — other work
- Use `kebab-case`, descriptive and short.
- When the work belongs to a tracked issue, include the key:
  `<type>/<KEY>-<slug>` (for example `feat/OW-123-stream-reconnect`).

### 2.2.1 Automated agent work

Agents follow the same convention without a human choosing names:

- **Branch:** `<type>/<slug>`, using the same types as §2.2; the slug is the
  normalized task summary, kept short and readable.
- **Commit subject:** `<type>(<scope>): <imperative summary>`.
- **Commit body:** short lines with context (issue/task, agent/role when
  applicable). Do not mix refactors or unrelated changes in the same commit.
- **No commit directly on `main`.** The agent works on its branch; the final
  merge is performed with `--merge`/`--no-ff` and the branch is deleted after
  success. SemVer belongs to tags and releases (§3), never to branch or commit
  names.

### 2.3 Implement and stage

```bash
git add <files>
```

> **Remember:** before implementing, read `docs/STATE.md`, `docs/ROADMAP.md`,
> `docs/ARCHITECTURE.md` and the relevant README sections. When behavior,
> verification or scope changes, update those documents before opening the PR.

### 2.4 Commit (Conventional Commits)

Format:

```text
<type>(<scope>): <imperative description>
```

Examples:

```text
feat(tui): add interactive question and confirm tool calls
fix(tui): recover from engine event stream loss
docs: add git workflow guide
```

Common types: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `ci`, `build`.

- `<scope>` is optional; omit it when there is no clear component.
- The description is short, imperative, lowercased.
- Multi-line bodies carry context instead of stuffing everything into the subject.

### 2.5 Push and PR

```bash
git push -u origin feat/short-description

gh pr create \
  --base main \
  --title "feat(scope): short description" \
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
git rebase origin/main
# resolve conflicts
git add <files>
git rebase --continue
git push --force-with-lease
```

Maintainer fallback without a PR (no remote branch/PR available):

```bash
git checkout main
git pull origin main
git merge --no-ff <type>/<slug> -m "Merge branch '<type>/<slug>'"
git branch -d <type>/<slug>
```

### 2.7 Update local `main`

```bash
git checkout main
git pull origin main
```

---

## 3. Versioning (Semantic Versioning)

After merging, create a **tag** following [SemVer](https://semver.org/):

| Change | Bump | Example |
|---|---|---|
| `fix`, `docs`, `test`, `chore`, packaging | **patch** | `v1.0.0` → `v1.0.1` |
| `feat` | **minor** | `v1.0.0` → `v1.1.0` |
| *breaking change* | **major** | `v1.0.0` → `v2.0.0` |

> **Tag policy: always prefixed with `v`** (e.g. `v1.0.0`).

### 3.0 Development version (`0.y.z`)

While the API is not stable, we version in **`0.y.z`** (SemVer: "initial
development; anything may change"). **`v1.0.0`** is only declared when the
roadmap is done and the API is considered stable.

### 3.0.1 Tag immutability

From `v0.1.0`, **tags are immutable**: never delete or rewrite a published tag.
Do not reserve version numbers: use the next free tag when the delivery ships
(see `docs/ROADMAP.md`).

### 3.1 Release policy

**One release per tag.** Each published tag produces its own release with its own
notes. A release never moves.

Before tagging, update `cmd/open-warden/main.go` (version), `README.md`,
packaging/version references and `docs/STATE.md`/`docs/ROADMAP.md` as needed:

```bash
git describe --tags --abbrev=0
git tag -a v0.15.1 -m "warden 0.15.1"
git push origin main
git push origin v0.15.1
```

---

## 4. Publication (GitHub + Docker Hub + packaging)

Releases are driven by the `v*` tag:

1. **`.github/workflows/release.yml`** — runs `gofmt`, `go vet` and `go test`,
   pushes the Docker image tags (`vX.Y.Z`, numeric and `latest`) and creates the
   GitHub release with generated notes (for the highest tag).
2. **`.github/workflows/packaging.yml`** — builds and attaches the AppImage,
   portable tarball, openSUSE RPM and `checksums.txt` to the release.

Local packaging steps are documented in `packaging/README.md`. Production and
downstream repositories consume the latest published release tag, never `main`;
rollback is a redeploy of the previous tag. Docker Hub publication requires
`DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN` repository secrets.

---

## 5. Golden rules

- **Never** commit directly to `main`.
- **Never** commit secrets (`.env`, keys, tokens).
- **Always** work on a short branch and open a PR, even for small changes.
- **Always** delete the branch after merge.
- **Always** update `docs/STATE.md`, `docs/ROADMAP.md`, `docs/ARCHITECTURE.md` and
  `README.md` when the change affects them.
- **Always** run before pushing:

```bash
gofmt -l .
go vet ./...
go test ./...
# when the engine contract or interactive session changes:
OPENCODE_BIN=/usr/libexec/warden/opencode go test ./internal/warden -run 'TestRunIntegration|TestSessionIntegration'
```
