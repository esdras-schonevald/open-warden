package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "go-edit/SKILL.md", `---
name: go-edit
description: Use when editing Go code.
---
# Edit
`)
	writeSkill(t, root, "review.md", `---
description: Review changes.
disable-model-invocation: true
---
# Review
`)
	writeSkill(t, root, "Bad_Name/SKILL.md", `---
name: Bad_Name
description: invalid
---
`)
	writeSkill(t, root, "nodesc/SKILL.md", `---
name: nodesc
---
`)
	writeSkill(t, root, "README.md", `# Skills

Repository overview, not a skill.
`)

	res := Discover([]string{root})
	if len(res.Skills) != 3 {
		t.Fatalf("skills = %d want 3: %+v", len(res.Skills), res.Skills)
	}
	byName := map[string]Skill{}
	for _, s := range res.Skills {
		byName[s.Name] = s
	}
	if !byName["go-edit"].ModelVisible || !byName["go-edit"].AutoInvoke {
		t.Fatalf("go-edit should be model-visible: %+v", byName["go-edit"])
	}
	if byName["review"].ModelVisible || byName["review"].AutoInvoke {
		t.Fatalf("review should be user-only: %+v", byName["review"])
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "invalid name") {
		t.Fatalf("missing invalid-name warning: %v", res.Warnings)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "missing description") {
		t.Fatalf("missing description warning: %v", res.Warnings)
	}
	if strings.Contains(strings.Join(res.Warnings, "\n"), "README") {
		t.Fatalf("README.md should not be treated as a skill: %v", res.Warnings)
	}
}

func TestResolve(t *testing.T) {
	workdir := t.TempDir()
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	if err := os.MkdirAll(filepath.Join(workdir, ".warden", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(t.TempDir(), "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	roots, err := Resolve(workdir, []string{extra, "~/.does-not-exist"})
	if err == nil {
		t.Fatal("expected error for missing explicit path")
	}
	if roots != nil {
		t.Fatalf("unexpected roots on error: %v", roots)
	}

	roots, err = Resolve(workdir, []string{extra})
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 {
		t.Fatalf("roots = %v want project and extra", roots)
	}
	if !strings.HasSuffix(roots[0], filepath.Join(".warden", "skills")) {
		t.Fatalf("unexpected project root: %s", roots[0])
	}
}

func TestSplitFrontmatterCRLF(t *testing.T) {
	body, ok, err := splitFrontmatter("---\r\nname: x\r\ndescription: y\r\n---\r\nbody\r\n")
	if err != nil || !ok {
		t.Fatalf("split = ok %v err %v", ok, err)
	}
	if !strings.Contains(body.frontmatter, "name: x") || !strings.Contains(body.content, "body") {
		t.Fatalf("unexpected split: %+v", body)
	}
}
