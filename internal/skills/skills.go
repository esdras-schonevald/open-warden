// Package skills discovers and validates SKILL.md files compatible with the
// engine's native progressive-disclosure skills. Warden only resolves paths and
// reports what is available; the engine owns the catalog and loads a skill body
// on demand when the model invokes it.
package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxBodyBytes = 256 << 10

var (
	namePattern = regexp.MustCompile(`^[0-9a-z]+(?:-[0-9a-z]+)*$`)
	envPattern  = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
)

// Skill is one discovered SKILL.md.
type Skill struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Path         string `json:"path"`
	Root         string `json:"root"`
	AutoInvoke   bool   `json:"autoinvoke"`
	ModelVisible bool   `json:"model_visible"`
	BodyBytes    int    `json:"body_bytes"`
}

// Result is a deterministic discovery snapshot.
type Result struct {
	Roots    []string `json:"roots"`
	Skills   []Skill  `json:"skills"`
	Warnings []string `json:"warnings,omitempty"`
}

// Resolve returns the skill roots for a workdir. Warden-managed roots live in
// <workdir>/.warden/skills and the user config directory. Missing defaults are
// skipped; an explicit path that does not exist is an error. Relative explicit
// paths are resolved against the workdir.
func Resolve(workdir string, extra []string) ([]string, error) {
	if strings.TrimSpace(workdir) == "" {
		workdir = "."
	}
	base, err := filepath.Abs(workdir)
	if err != nil {
		base = workdir
	}

	var roots []string
	seen := map[string]bool{}
	add := func(path string, required bool) error {
		path = filepath.Clean(path)
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
		if seen[path] {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) && !required {
				return nil
			}
			return fmt.Errorf("skills path %s: %w", path, err)
		}
		if !info.IsDir() {
			if required {
				return fmt.Errorf("skills path %s is not a directory", path)
			}
			return nil
		}
		seen[path] = true
		roots = append(roots, path)
		return nil
	}

	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			configHome = filepath.Join(home, ".config")
		}
	}
	if configHome != "" {
		if err := add(filepath.Join(configHome, "open-warden", "skills"), false); err != nil {
			return nil, err
		}
	}
	if err := add(filepath.Join(base, ".warden", "skills"), false); err != nil {
		return nil, err
	}

	for _, raw := range extra {
		orig := strings.TrimSpace(raw)
		if orig == "" {
			continue
		}
		raw = strings.TrimSpace(expandHome(expandEnv(orig)))
		if raw == "" {
			return nil, fmt.Errorf("skills path %q expands to empty", orig)
		}
		if !filepath.IsAbs(raw) {
			raw = filepath.Join(base, raw)
		}
		if err := add(raw, true); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

// Discover scans roots for directories containing SKILL.md and for top-level
// *.md files. Invalid skills are reported as warnings and skipped, so one bad
// file does not hide the rest of the catalog.
func Discover(roots []string) Result {
	res := Result{Roots: append([]string(nil), roots...)}
	seen := map[string]string{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", root, err))
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				continue
			}
			path := filepath.Join(root, name)
			defaultName := name
			switch {
			case entry.IsDir():
				path = filepath.Join(path, "SKILL.md")
				if _, err := os.Stat(path); err != nil {
					continue
				}
			case strings.HasSuffix(name, ".md"):
				if name == "SKILL.md" || strings.EqualFold(name, "README.md") {
					continue
				}
				defaultName = strings.TrimSuffix(name, ".md")
			default:
				continue
			}

			skill, warns, err := parse(path, root, defaultName)
			if err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", path, err))
				continue
			}
			res.Warnings = append(res.Warnings, warns...)
			if prev, ok := seen[skill.Name]; ok {
				res.Warnings = append(res.Warnings, fmt.Sprintf("duplicate skill %q at %s (already at %s)", skill.Name, skill.Path, prev))
				continue
			}
			seen[skill.Name] = skill.Path
			res.Skills = append(res.Skills, skill)
		}
	}
	sort.Slice(res.Skills, func(i, j int) bool { return res.Skills[i].Name < res.Skills[j].Name })
	return res
}

func parse(path, root, defaultName string) (Skill, []string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, nil, err
	}
	skill := Skill{
		Name:       defaultName,
		Path:       path,
		Root:       root,
		AutoInvoke: true,
	}
	var warnings []string

	text := strings.TrimPrefix(string(raw), "\ufeff")
	if body, ok, err := splitFrontmatter(text); err != nil {
		return Skill{}, nil, err
	} else if ok {
		var fm struct {
			Name                   string         `yaml:"name"`
			Description            string         `yaml:"description"`
			Metadata               map[string]any `yaml:"metadata"`
			DisableModelInvocation any            `yaml:"disable-model-invocation"`
		}
		if err := yaml.Unmarshal([]byte(body.frontmatter), &fm); err != nil {
			return Skill{}, nil, fmt.Errorf("frontmatter: %w", err)
		}
		if name := strings.TrimSpace(fm.Name); name != "" {
			skill.Name = name
		}
		skill.Description = strings.TrimSpace(fm.Description)
		if v, ok := fm.Metadata["opencode/autoinvoke"]; ok {
			if b, ok := boolValue(v); ok {
				skill.AutoInvoke = b
			}
		}
		if b, ok := boolValue(fm.DisableModelInvocation); ok && b {
			skill.AutoInvoke = false
		}
		skill.BodyBytes = len(body.content)
	} else {
		skill.BodyBytes = len(text)
	}

	if len(skill.Name) > 64 {
		return Skill{}, nil, fmt.Errorf("name is longer than 64 characters")
	}
	if !namePattern.MatchString(skill.Name) {
		return Skill{}, nil, fmt.Errorf("invalid name %q: use lowercase letters, digits and single hyphens", skill.Name)
	}
	skill.ModelVisible = skill.Description != "" && skill.AutoInvoke
	if skill.Description == "" {
		warnings = append(warnings, fmt.Sprintf("%s: missing description; the model will not see this skill in the catalog", path))
	}
	if skill.BodyBytes > maxBodyBytes {
		warnings = append(warnings, fmt.Sprintf("%s: body is %d bytes (limit %d); consider splitting it", path, skill.BodyBytes, maxBodyBytes))
	}
	return skill, warnings, nil
}

type parsedBody struct {
	frontmatter string
	content     string
}

func splitFrontmatter(text string) (parsedBody, bool, error) {
	if !strings.HasPrefix(text, "---") {
		return parsedBody{}, false, nil
	}
	rest := strings.TrimPrefix(text, "---")
	switch {
	case strings.HasPrefix(rest, "\r\n"):
		rest = rest[2:]
	case strings.HasPrefix(rest, "\n"):
		rest = rest[1:]
	default:
		return parsedBody{}, false, nil
	}
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		if strings.TrimSuffix(line, "\r") == "---" {
			return parsedBody{
				frontmatter: strings.Join(lines[:i], "\n"),
				content:     strings.Join(lines[i+1:], "\n"),
			}, true, nil
		}
	}
	return parsedBody{}, false, fmt.Errorf("unterminated frontmatter (missing closing ---)")
}

func boolValue(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case int:
		return x != 0, true
	case int64:
		return x != 0, true
	case float64:
		return x != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "yes", "on", "1":
			return true, true
		case "false", "no", "off", "0":
			return false, true
		}
	}
	return false, false
}

func expandEnv(s string) string {
	return envPattern.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		return os.Getenv(name)
	})
}

func expandHome(s string) string {
	if s == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, s[2:])
		}
	}
	return s
}
