package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Repo is a git worktree accessed through plumbing commands.
type Repo struct {
	Root    string
	Workdir string
	Prefix  string // workdir relative to repo root, slash-separated; empty at root
}

type treeEntry struct {
	Mode string
	Blob string
}

type indexEntry struct {
	Mode  string
	Blob  string
	Stage string
}

// OpenRepo opens the git repository containing workdir.
func OpenRepo(workdir string) (*Repo, error) {
	if strings.TrimSpace(workdir) == "" {
		workdir = "."
	}
	abs, err := filepath.Abs(workdir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	out, stderr, _, err := runGitRaw(context.Background(), abs, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	root := strings.TrimSpace(string(out))
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	prefix := ""
	if rel, err := filepath.Rel(root, abs); err == nil && rel != "." {
		prefix = filepath.ToSlash(rel)
	}
	return &Repo{Root: root, Workdir: abs, Prefix: prefix}, nil
}

// Fingerprint hashes the worktree, index and HEAD state into one stale token.
func (s Snapshot) FingerprintValue() string {
	h := sha256.New()
	h.Write([]byte(s.WorktreeTree))
	h.Write([]byte{0})
	h.Write([]byte(s.IndexTree))
	h.Write([]byte{0})
	h.Write([]byte(s.HeadTree))
	h.Write([]byte{0})
	h.Write([]byte(s.HeadCommit))
	return hex.EncodeToString(h.Sum(nil))
}

func runGitRaw(ctx context.Context, dir string, env []string, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exit = ee.ExitCode()
		} else {
			exit = -1
		}
	}
	return out.Bytes(), errb.Bytes(), exit, err
}

func (r *Repo) git(ctx context.Context, env []string, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	full := append([]string{"-C", r.Root}, args...)
	return runGitRaw(ctx, r.Root, env, stdin, full...)
}

func tempIndexEnv() (string, string, error) {
	dir, err := os.MkdirTemp("", "warden-review-index-*")
	if err != nil {
		return "", "", err
	}
	return dir, filepath.Join(dir, "index"), nil
}

// Snapshot captures the current worktree tree, real index tree and HEAD.
func (r *Repo) Snapshot(ctx context.Context) (Snapshot, error) {
	dir, idx, err := tempIndexEnv()
	if err != nil {
		return Snapshot{}, err
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + idx}
	// Capture all git-visible worktree content (tracked + untracked,
	// respecting .gitignore) without touching the real index or worktree.
	if _, stderr, _, err := r.git(ctx, env, nil, "add", "-A", "--", "."); err != nil {
		return Snapshot{}, fmt.Errorf("git add snapshot: %s", strings.TrimSpace(string(stderr)))
	}
	wtOut, stderr, _, err := r.git(ctx, env, nil, "write-tree")
	if err != nil {
		return Snapshot{}, fmt.Errorf("git write-tree: %s", strings.TrimSpace(string(stderr)))
	}
	worktreeTree := strings.TrimSpace(string(wtOut))

	indexTree, err := r.indexTree(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	headCommit, headTree, err := r.headState(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{
		WorktreeTree: worktreeTree,
		IndexTree:    indexTree,
		HeadTree:     headTree,
		HeadCommit:   headCommit,
	}
	snap.Fingerprint = snap.FingerprintValue()
	return snap, nil
}

func (r *Repo) indexTree(ctx context.Context) (string, error) {
	out, stderr, _, err := r.git(ctx, nil, nil, "write-tree")
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	// Unmerged index: keep a deterministic fingerprint over the index entries.
	ls, _, lsExit, lsRunErr := r.git(ctx, nil, nil, "ls-files", "-s", "-z")
	if lsRunErr != nil || lsExit != 0 {
		return "", fmt.Errorf("git write-tree: %s", strings.TrimSpace(string(stderr)))
	}
	h := sha256.Sum256(ls)
	return "index:" + hex.EncodeToString(h[:]), nil
}

func (r *Repo) headState(ctx context.Context) (string, string, error) {
	out, _, exit, err := r.git(ctx, nil, nil, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil && exit != 1 && exit != 128 {
		return "", "", err
	}
	commit := strings.TrimSpace(string(out))
	if exit != 0 || commit == "" {
		empty, eerr := r.EmptyTree(ctx)
		if eerr != nil {
			return "", "", eerr
		}
		return "", empty, nil
	}
	tout, stderr, _, err := r.git(ctx, nil, nil, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return "", "", fmt.Errorf("git rev-parse HEAD^{tree}: %s", strings.TrimSpace(string(stderr)))
	}
	return commit, strings.TrimSpace(string(tout)), nil
}

// HeadState returns the current HEAD commit and tree.
func (r *Repo) HeadState(ctx context.Context) (string, string, error) {
	return r.headState(ctx)
}

// EmptyTree returns a valid empty tree object hash in this repository.
func (r *Repo) EmptyTree(ctx context.Context) (string, error) {
	out, stderr, _, err := r.git(ctx, nil, []byte{}, "mktree")
	if err != nil {
		return "", fmt.Errorf("git mktree: %s", strings.TrimSpace(string(stderr)))
	}
	return strings.TrimSpace(string(out)), nil
}

// CaptureBaseline snapshots the turn-start worktree, index and HEAD.
func (r *Repo) CaptureBaseline(ctx context.Context) (Baseline, error) {
	s, err := r.Snapshot(ctx)
	if err != nil {
		return Baseline{}, err
	}
	return Baseline{
		WorktreeTree: s.WorktreeTree,
		IndexTree:    s.IndexTree,
		HeadTree:     s.HeadTree,
		HeadCommit:   s.HeadCommit,
	}, nil
}

func parseTreeEntry(out []byte) (treeEntry, bool) {
	out = bytes.TrimRight(out, "\x00")
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tab := bytes.IndexByte(rec, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tab]))
		if len(meta) < 3 {
			continue
		}
		return treeEntry{Mode: meta[0], Blob: meta[2]}, true
	}
	return treeEntry{}, false
}

func (r *Repo) treeEntryAt(ctx context.Context, tree, repoPath string) (treeEntry, bool, error) {
	out, stderr, exit, err := r.git(ctx, nil, nil, "ls-tree", "-z", tree, "--", repoPath)
	if err != nil && exit != 0 {
		return treeEntry{}, false, fmt.Errorf("git ls-tree: %s", strings.TrimSpace(string(stderr)))
	}
	// Match the exact path, not a pathspec prefix result.
	for _, rec := range bytes.Split(out, []byte{0}) {
		tab := bytes.IndexByte(rec, '\t')
		if tab < 0 {
			continue
		}
		p := string(rec[tab+1:])
		if p != repoPath {
			continue
		}
		meta := strings.Fields(string(rec[:tab]))
		if len(meta) < 3 {
			continue
		}
		return treeEntry{Mode: meta[0], Blob: meta[2]}, true, nil
	}
	return treeEntry{}, false, nil
}

func (r *Repo) blob(ctx context.Context, hash string) ([]byte, error) {
	out, stderr, _, err := r.git(ctx, nil, nil, "cat-file", "blob", hash)
	if err != nil {
		return nil, fmt.Errorf("git cat-file blob %s: %s", hash, strings.TrimSpace(string(stderr)))
	}
	return out, nil
}

func isBinaryBytes(b []byte) bool {
	limit := len(b)
	if limit > 8000 {
		limit = 8000
	}
	for i := 0; i < limit; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}

func parseNameStatus(out []byte) [][]string {
	parts := bytes.Split(out, []byte{0})
	var recs [][]string
	for i := 0; i < len(parts); {
		status := strings.TrimSpace(string(parts[i]))
		i++
		if status == "" {
			continue
		}
		code := status[0]
		if code == 'R' || code == 'C' {
			if i+1 >= len(parts) {
				break
			}
			recs = append(recs, []string{status, string(parts[i]), string(parts[i+1])})
			i += 2
			continue
		}
		if i >= len(parts) {
			break
		}
		recs = append(recs, []string{status, string(parts[i])})
		i++
	}
	return recs
}

func (r *Repo) mapRepoToWorkdir(repoPath string) (string, bool) {
	if r.Prefix == "" {
		return repoPath, safeGitPath(repoPath)
	}
	prefix := r.Prefix + "/"
	if !strings.HasPrefix(repoPath, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(repoPath, prefix)
	return rel, safeGitPath(rel)
}

func safeGitPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") {
		return false
	}
	for _, part := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (r *Repo) mapWorkdirToRepo(rel string) string {
	if r.Prefix == "" {
		return rel
	}
	return r.Prefix + "/" + rel
}

// Delta computes the file-level implementation delta from baseline to current
// worktree trees, filtered to the workdir subtree.
func (r *Repo) Delta(ctx context.Context, baseTree, currentTree string) ([]Change, error) {
	out, stderr, exit, err := r.git(ctx, nil, nil, "diff", "--name-status", "-z", "-M", baseTree, currentTree)
	if err != nil && exit != 0 {
		return nil, fmt.Errorf("git diff name-status: %s", strings.TrimSpace(string(stderr)))
	}
	var changes []Change
	for _, rec := range parseNameStatus(out) {
		status := rec[0]
		code := status[0]
		var repoOld, repoNew string
		switch code {
		case 'R', 'C':
			repoOld, repoNew = rec[1], rec[2]
		default:
			repoOld, repoNew = rec[1], rec[1]
		}
		oldRel, oldOK := r.mapRepoToWorkdir(repoOld)
		newRel, newOK := r.mapRepoToWorkdir(repoNew)
		if code == 'R' || code == 'C' {
			if !oldOK && !newOK {
				continue
			}
			if !oldOK {
				code = 'A'
				oldRel = ""
				repoOld = ""
			} else if !newOK {
				code = 'D'
				newRel = oldRel
				repoNew = repoOld
			}
		} else if !newOK {
			continue
		}
		change := Change{RepoPath: repoNew, RepoOldPath: repoOld}
		switch code {
		case 'A':
			change.Status = "created"
			change.Path = newRel
		case 'D':
			change.Status = "deleted"
			change.Path = newRel
			change.RepoPath = repoOld
			change.RepoOldPath = repoOld
		case 'R':
			change.Status = "renamed"
			change.Path = newRel
			change.OldPath = oldRel
			change.RepoPath = repoNew
			change.RepoOldPath = repoOld
		default: // M, T, C-with-same path
			change.Status = "modified"
			change.Path = newRel
		}
		if change.Status != "created" {
			oldBytes, err := r.blobAt(ctx, baseTree, repoOld)
			if err != nil {
				return nil, err
			}
			newBytes := []byte(nil)
			if change.Status != "deleted" {
				newBytes, err = r.blobAt(ctx, currentTree, repoNew)
				if err != nil {
					return nil, err
				}
			} else {
				newBytes = []byte{}
			}
			if isBinaryBytes(oldBytes) || isBinaryBytes(newBytes) {
				change.Binary = true
			} else {
				hunks, err := diffHunks(ctx, oldBytes, newBytes)
				if err != nil {
					return nil, err
				}
				change.Hunks = hunks
			}
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func (r *Repo) blobAt(ctx context.Context, tree, repoPath string) ([]byte, error) {
	entry, ok, err := r.treeEntryAt(ctx, tree, repoPath)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []byte{}, nil
	}
	return r.blob(ctx, entry.Blob)
}

func diffHunks(ctx context.Context, oldBytes, newBytes []byte) ([]Hunk, error) {
	dir, err := os.MkdirTemp("", "warden-review-diff-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	oldPath := filepath.Join(dir, "old")
	newPath := filepath.Join(dir, "new")
	if err := os.WriteFile(oldPath, oldBytes, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(newPath, newBytes, 0o600); err != nil {
		return nil, err
	}
	out, stderr, exit, runErr := runGitRaw(ctx, dir, nil, nil,
		"diff", "--no-index", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv", "--", oldPath, newPath)
	if runErr != nil && exit != 1 {
		return nil, fmt.Errorf("git diff --no-index: %s", strings.TrimSpace(string(stderr)))
	}
	hunks := make([]Hunk, 0)
	var cur *Hunk
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			if cur != nil {
				hunks = append(hunks, *cur)
			}
			cur = &Hunk{Removed: []string{}, Added: []string{}}
			continue
		}
		if cur == nil {
			continue
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "\\") {
			continue
		}
		switch line[0] {
		case '-':
			cur.Removed = append(cur.Removed, line[1:])
		case '+':
			cur.Added = append(cur.Added, line[1:])
		}
	}
	if cur != nil {
		hunks = append(hunks, *cur)
	}
	return hunks, nil
}

// CommitOptions describes one isolated round commit.
type CommitOptions struct {
	Baseline    Baseline
	CurrentTree string
	HeadCommit  string
	HeadTree    string
	Changes     []Change
	Message     string
}

// IsolationError reports that implementation hunks could not be separated
// from pre-existing edits; no commit or index mutation occurred.
type IsolationError struct {
	Files []string
	Err   error
}

func (e *IsolationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return fmt.Sprintf("hunk isolation failed for %s: %v", strings.Join(e.Files, ", "), e.Err)
	}
	return "hunk isolation failed for " + strings.Join(e.Files, ", ")
}

// CommitError reports a git commit failure; the review can stay open and a
// later activation may retry.
type CommitError struct {
	Message string
	Exit    int
}

func (e *CommitError) Error() string { return e.Message }

func uniquePaths(changes []Change) []string {
	seen := map[string]bool{}
	var paths []string
	for _, ch := range changes {
		if ch.RepoPath != "" && !seen[ch.RepoPath] {
			seen[ch.RepoPath] = true
			paths = append(paths, ch.RepoPath)
		}
		if ch.RepoOldPath != "" && !seen[ch.RepoOldPath] {
			seen[ch.RepoOldPath] = true
			paths = append(paths, ch.RepoOldPath)
		}
	}
	return paths
}

func entriesEqual(a treeEntry, aok bool, b treeEntry, bok bool) bool {
	if !aok && !bok {
		return true
	}
	if aok != bok {
		return false
	}
	return a.Mode == b.Mode && a.Blob == b.Blob
}

// CommitRound constructs a commit containing only the selected round's
// implementation delta (baseline -> current), preserves pre-existing staged
// and unstaged work, and updates the real index only for committed paths.
func (r *Repo) CommitRound(ctx context.Context, opts CommitOptions) (string, error) {
	paths := uniquePaths(opts.Changes)
	if len(paths) == 0 {
		return "", &CommitError{Message: "no paths in round", Exit: 1}
	}
	displayFiles := make([]string, 0, len(opts.Changes))
	for _, ch := range opts.Changes {
		displayFiles = append(displayFiles, ch.Path)
	}
	dir, idx, err := tempIndexEnv()
	if err != nil {
		return "", &CommitError{Message: err.Error(), Exit: 1}
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + idx}
	if opts.HeadCommit == "" {
		if _, stderr, _, err := r.git(ctx, env, nil, "read-tree", "--empty"); err != nil {
			return "", &CommitError{Message: "git read-tree: " + strings.TrimSpace(string(stderr)), Exit: 1}
		}
	} else {
		if _, stderr, _, err := r.git(ctx, env, nil, "read-tree", opts.HeadCommit); err != nil {
			return "", &CommitError{Message: "git read-tree: " + strings.TrimSpace(string(stderr)), Exit: 1}
		}
	}

	diffArgs := []string{"diff", "--binary", "--full-index", "--no-renames", "--no-color", "--no-ext-diff", opts.Baseline.WorktreeTree, opts.CurrentTree, "--"}
	diffArgs = append(diffArgs, paths...)
	patch, stderr, _, err := r.git(ctx, nil, nil, diffArgs...)
	if err != nil {
		return "", &CommitError{Message: "git diff: " + strings.TrimSpace(string(stderr)), Exit: 1}
	}
	if _, stderr, exit, err := r.git(ctx, env, patch, "apply", "--cached", "--3way", "--whitespace=nowarn", "--binary"); err != nil {
		exitCode := exit
		return "", &IsolationError{Files: displayFiles, Err: fmt.Errorf("git apply exited %d: %s", exitCode, strings.TrimSpace(string(stderr)))}
	}

	// Read staged tree entries from the temp index.
	lsArgs := []string{"ls-files", "-s", "-z", "--"}
	lsArgs = append(lsArgs, paths...)
	lsOut, stderr, _, err := r.git(ctx, env, nil, lsArgs...)
	if err != nil {
		return "", &IsolationError{Files: displayFiles, Err: fmt.Errorf("git ls-files: %s", strings.TrimSpace(string(stderr)))}
	}
	staged := map[string]indexEntry{}
	for _, rec := range bytes.Split(lsOut, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tab := bytes.IndexByte(rec, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tab]))
		if len(meta) < 3 {
			continue
		}
		p := string(rec[tab+1:])
		staged[p] = indexEntry{Mode: meta[0], Blob: meta[1], Stage: meta[2]}
		if meta[2] != "0" {
			return "", &IsolationError{Files: displayFiles, Err: errors.New("unmerged entries after applying implementation patch")}
		}
	}

	headTree := opts.HeadTree
	if headTree == "" {
		headTree, err = r.EmptyTree(ctx)
		if err != nil {
			return "", &CommitError{Message: err.Error(), Exit: 1}
		}
	}
	updates, err := r.computeIndexUpdates(ctx, opts.Baseline, headTree, staged, paths, displayFiles)
	if err != nil {
		return "", err
	}

	// Commit the temp index using normal git commit semantics (hooks run).
	out, stderr, exit, err := r.git(ctx, env, nil, "commit", "-m", opts.Message)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", &CommitError{Message: fmt.Sprintf("git commit exited %d: %s", exit, msg), Exit: exit}
	}
	hashOut, stderr, _, err := r.git(ctx, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", &CommitError{Message: "git rev-parse HEAD: " + strings.TrimSpace(string(stderr)), Exit: 1}
	}
	hash := strings.TrimSpace(string(hashOut))

	// Sync the real index for committed paths only.
	if err := r.applyIndexUpdates(ctx, updates); err != nil {
		return hash, err
	}
	return hash, nil
}

type indexUpdate struct {
	Path   string
	Mode   string
	Blob   string
	Remove bool
}

func (r *Repo) computeIndexUpdates(ctx context.Context, baseline Baseline, headTree string, staged map[string]indexEntry, paths, displayFiles []string) ([]indexUpdate, error) {
	var updates []indexUpdate
	indexValid := baseline.IndexTree != "" && !strings.HasPrefix(baseline.IndexTree, "index:")
	for _, p := range paths {
		t, tok := staged[p]
		target := indexUpdate{Path: p, Remove: !tok}
		if tok {
			target.Mode, target.Blob = t.Mode, t.Blob
		}
		if !indexValid {
			updates = append(updates, target)
			continue
		}
		baseEnt, baseOK, err := r.treeEntryAt(ctx, baseline.HeadTree, p)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: err}
		}
		idxEnt, idxOK, err := r.treeEntryAt(ctx, baseline.IndexTree, p)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: err}
		}
		if entriesEqual(baseEnt, baseOK, idxEnt, idxOK) {
			updates = append(updates, target)
			continue
		}
		// There was a pre-existing staged change for this path. Preserve it
		// in the real index relative to the new commit without touching the
		// committed tree.
		if !tok {
			if idxOK && !baseOK {
				// pre-existing staged deletion and implementation deletion
				updates = append(updates, target)
				continue
			}
			return nil, &IsolationError{Files: displayFiles, Err: fmt.Errorf("path %s has pre-existing staged changes and was deleted by the implementation", p)}
		}
		if !baseOK && idxOK {
			return nil, &IsolationError{Files: displayFiles, Err: fmt.Errorf("path %s was added in the index and changed by the implementation", p)}
		}
		if baseOK && !idxOK {
			return nil, &IsolationError{Files: displayFiles, Err: fmt.Errorf("path %s has a pre-existing staged deletion and was changed by the implementation", p)}
		}
		if !idxOK || !baseOK {
			updates = append(updates, target)
			continue
		}
		if entriesEqual(idxEnt, true, baseEnt, true) {
			updates = append(updates, target)
			continue
		}
		// If the implementation left the staged version unchanged or equals
		// the staged version, the staged change can be kept directly.
		if entriesEqual(treeEntry{Mode: t.Mode, Blob: t.Blob}, true, baseEnt, true) {
			target.Mode, target.Blob, target.Remove = idxEnt.Mode, idxEnt.Blob, false
			updates = append(updates, target)
			continue
		}
		if entriesEqual(treeEntry{Mode: t.Mode, Blob: t.Blob}, true, idxEnt, true) {
			updates = append(updates, target)
			continue
		}
		mergedMode := t.Mode
		if t.Mode == baseEnt.Mode && idxEnt.Mode != baseEnt.Mode {
			mergedMode = idxEnt.Mode
		}
		baseBytes, err := r.blob(ctx, baseEnt.Blob)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: err}
		}
		oursBytes, err := r.blob(ctx, t.Blob)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: err}
		}
		theirsBytes, err := r.blob(ctx, idxEnt.Blob)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: err}
		}
		if isBinaryBytes(baseBytes) || isBinaryBytes(oursBytes) || isBinaryBytes(theirsBytes) {
			return nil, &IsolationError{Files: displayFiles, Err: fmt.Errorf("binary path %s has overlapping pre-existing staged changes", p)}
		}
		merged, err := mergeText(ctx, oursBytes, baseBytes, theirsBytes)
		if err != nil {
			return nil, &IsolationError{Files: displayFiles, Err: fmt.Errorf("path %s overlaps pre-existing staged changes: %v", p, err)}
		}
		blobHash, stderr, _, err := r.git(ctx, nil, merged, "hash-object", "-w", "--stdin")
		if err != nil {
			return nil, &CommitError{Message: "git hash-object: " + strings.TrimSpace(string(stderr)), Exit: 1}
		}
		target = indexUpdate{Path: p, Mode: mergedMode, Blob: strings.TrimSpace(string(blobHash))}
		updates = append(updates, target)
	}
	return updates, nil
}

func mergeText(ctx context.Context, ours, base, theirs []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "warden-review-merge-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	paths := []string{filepath.Join(dir, "ours"), filepath.Join(dir, "base"), filepath.Join(dir, "theirs")}
	for i, b := range [][]byte{ours, base, theirs} {
		if err := os.WriteFile(paths[i], b, 0o600); err != nil {
			return nil, err
		}
	}
	out, stderr, exit, err := runGitRaw(ctx, dir, nil, nil, "merge-file", "-p", "--diff3", paths[0], paths[1], paths[2])
	if err != nil && exit == 1 {
		return nil, errors.New("merge conflict")
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return out, nil
}

func (r *Repo) applyIndexUpdates(ctx context.Context, updates []indexUpdate) error {
	for _, up := range updates {
		if up.Remove {
			_, stderr, _, err := r.git(ctx, nil, nil, "update-index", "--force-remove", "--", up.Path)
			if err != nil {
				// Removing an absent entry is harmless.
				if strings.Contains(strings.ToLower(string(stderr)), "not in the cache") {
					continue
				}
				return fmt.Errorf("git update-index remove %s: %s", up.Path, strings.TrimSpace(string(stderr)))
			}
			continue
		}
		_, stderr, _, err := r.git(ctx, nil, nil, "update-index", "--add", "--cacheinfo", up.Mode, up.Blob, up.Path)
		if err != nil {
			return fmt.Errorf("git update-index %s: %s", up.Path, strings.TrimSpace(string(stderr)))
		}
	}
	return nil
}

// UpdateTreePaths returns baseTree with the listed repo paths replaced by
// their entries in sourceTree (or removed when absent in sourceTree).
func (r *Repo) UpdateTreePaths(ctx context.Context, baseTree, sourceTree string, repoPaths []string) (string, error) {
	dir, idx, err := tempIndexEnv()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + idx}
	if _, stderr, _, err := r.git(ctx, env, nil, "read-tree", baseTree); err != nil {
		return "", fmt.Errorf("git read-tree: %s", strings.TrimSpace(string(stderr)))
	}
	for _, p := range repoPaths {
		ent, ok, err := r.treeEntryAt(ctx, sourceTree, p)
		if err != nil {
			return "", err
		}
		if !ok {
			_, _, _, _ = r.git(ctx, env, nil, "update-index", "--force-remove", "--", p)
			continue
		}
		if _, stderr, _, err := r.git(ctx, env, nil, "update-index", "--add", "--cacheinfo", ent.Mode, ent.Blob, p); err != nil {
			return "", fmt.Errorf("git update-index %s: %s", p, strings.TrimSpace(string(stderr)))
		}
	}
	out, stderr, _, err := r.git(ctx, env, nil, "write-tree")
	if err != nil {
		return "", fmt.Errorf("git write-tree: %s", strings.TrimSpace(string(stderr)))
	}
	return strings.TrimSpace(string(out)), nil
}

// RepoPathsForChanges returns the unique repo-relative paths for a round's
// changes.
func RepoPathsForChanges(changes []Change) []string {
	return uniquePaths(changes)
}
