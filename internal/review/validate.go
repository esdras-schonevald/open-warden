package review

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"
)

// The default mapping follows the approved behavioral prototype. Unknown
// extensions fall through to code so changes stay visible in the diff and
// remain subject to the five-file cap.
var codeExts = map[string]bool{
	".php": true, ".js": true, ".mjs": true, ".cjs": true,
	".ts": true, ".tsx": true, ".jsx": true, ".go": true, ".py": true,
	".rb": true, ".java": true, ".kt": true, ".cs": true,
	".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
	".rs": true, ".swift": true, ".scala": true, ".sh": true, ".bash": true,
	".zsh": true, ".sql": true,
}

var nonCodeExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".json": true,
	".yaml": true, ".yml": true, ".toml": true, ".ini": true, ".cfg": true,
	".conf": true, ".xml": true, ".svg": true, ".png": true, ".jpg": true,
	".jpeg": true, ".gif": true, ".webp": true, ".pdf": true, ".lock": true,
	".csv": true,
}

// ClassifyFile implements the contract classification: source-code
// extensions/shebangs and SQL are code, documentation/configuration/assets/
// data are non-code, and unknown files default to code.
func ClassifyFile(name string, content []byte) string {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := strings.ToLower(path.Ext(base))
	if nonCodeExts[ext] {
		return "non_code"
	}
	if codeExts[ext] {
		return "code"
	}
	if ext == "" && bytes.HasPrefix(content, []byte("#!")) {
		return "code"
	}
	return "code"
}

// SafeRelativePath rejects absolute, drive-prefixed, parent-escaping or empty
// path segments.
func SafeRelativePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false
	}
	cleaned := strings.ReplaceAll(p, "\\", "/")
	for _, part := range strings.Split(cleaned, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// NormalizeRelativePath normalizes separators and a leading ./ while keeping
// the safety check strict.
func NormalizeRelativePath(p string) (string, bool) {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimPrefix(p, "./")
	if !SafeRelativePath(p) {
		return "", false
	}
	return p, true
}

// ParseInput validates the structural input rules and returns the typed input.
func ParseInput(raw []byte) (*Input, *Error) {
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, NewError(CodeValidationError, "input must be an object", map[string]any{"field": "input"})
	}
	var trailing any
	if err := dec.Decode(&trailing); err == nil {
		return nil, NewError(CodeValidationError, "input must be a single object", map[string]any{"field": "input"})
	}
	msgRaw, ok := obj["commit_message"]
	if !ok {
		return nil, NewError(CodeValidationError, "commit_message is required", map[string]any{"field": "commit_message"})
	}
	var commitMessage string
	if err := json.Unmarshal(msgRaw, &commitMessage); err != nil {
		return nil, NewError(CodeValidationError, "commit_message must be a string", map[string]any{"field": "commit_message"})
	}
	commitMessage = strings.TrimSpace(commitMessage)
	if n := utf8.RuneCountInString(commitMessage); n < 1 || n > 500 {
		return nil, NewError(CodeValidationError, "commit_message must be 1..500 characters after trimming", map[string]any{"field": "commit_message"})
	}
	out := &Input{CommitMessage: commitMessage}
	if commentRaw, ok := obj["comment"]; ok {
		var comment string
		if err := json.Unmarshal(commentRaw, &comment); err != nil {
			return nil, NewError(CodeValidationError, "comment must be a string", map[string]any{"field": "comment"})
		}
		comment = strings.TrimSpace(comment)
		if utf8.RuneCountInString(comment) > 1000 {
			return nil, NewError(CodeValidationError, "comment must be at most 1000 characters after trimming", map[string]any{"field": "comment"})
		}
		out.Comment = comment
	}
	if diagRaw, ok := obj["diagram"]; ok {
		diag, derr := parseDiagram(diagRaw)
		if derr != nil {
			return nil, derr
		}
		out.Diagram = diag
	}
	return out, nil
}

func parseDiagram(raw json.RawMessage) (*DiagramInput, *Error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, NewError(CodeValidationError, "diagram must be an object", map[string]any{"field": "diagram"})
	}
	langsRaw, lok := obj["languages"]
	classesRaw, cok := obj["classes"]
	relsRaw, rok := obj["relationships"]
	if !lok || !cok || !rok {
		return nil, NewError(CodeValidationError, "diagram must include languages, classes and relationships arrays", map[string]any{"field": "diagram"})
	}
	var langs []string
	if err := json.Unmarshal(langsRaw, &langs); err != nil || langs == nil {
		return nil, NewError(CodeValidationError, "diagram.languages must be an array of strings", map[string]any{"field": "diagram"})
	}
	var classObjs []map[string]json.RawMessage
	if err := json.Unmarshal(classesRaw, &classObjs); err != nil || classObjs == nil {
		return nil, NewError(CodeValidationError, "diagram.classes must be an array of objects", map[string]any{"field": "diagram"})
	}
	out := &DiagramInput{Languages: append([]string(nil), langs...)}
	for _, co := range classObjs {
		if co == nil {
			return nil, NewError(CodeValidationError, "diagram class must be an object", map[string]any{"field": "diagram"})
		}
		var name string
		if rawName, ok := co["name"]; !ok || json.Unmarshal(rawName, &name) != nil || strings.TrimSpace(name) == "" {
			return nil, NewError(CodeValidationError, "diagram class name is required", map[string]any{"field": "diagram"})
		}
		var kind string
		if rawKind, ok := co["kind"]; !ok || json.Unmarshal(rawKind, &kind) != nil || (kind != "new" && kind != "existing") {
			return nil, NewError(CodeValidationError, "diagram class kind must be new or existing", map[string]any{"field": "diagram"})
		}
		cls := ClassInput{Name: strings.TrimSpace(name), Kind: kind}
		if rawFile, ok := co["file"]; ok {
			if json.Unmarshal(rawFile, &cls.File) != nil {
				return nil, NewError(CodeValidationError, "diagram class file must be a string", map[string]any{"field": "diagram"})
			}
		}
		if rawDetails, ok := co["details"]; ok {
			var details []string
			if err := json.Unmarshal(rawDetails, &details); err != nil || details == nil {
				return nil, NewError(CodeValidationError, "diagram class details must be an array of strings", map[string]any{"field": "diagram"})
			}
			cls.Details = append([]string(nil), details...)
			cls.DetailsSet = true
		}
		out.Classes = append(out.Classes, cls)
	}
	var relObjs []map[string]json.RawMessage
	if err := json.Unmarshal(relsRaw, &relObjs); err != nil || relObjs == nil {
		return nil, NewError(CodeValidationError, "diagram.relationships must be an array of objects", map[string]any{"field": "diagram"})
	}
	for _, ro := range relObjs {
		if ro == nil {
			return nil, NewError(CodeValidationError, "diagram relationship must be an object", map[string]any{"field": "diagram"})
		}
		var from, to string
		if raw := ro["from"]; raw == nil || json.Unmarshal(raw, &from) != nil || from == "" {
			return nil, NewError(CodeValidationError, "diagram relationship endpoints are required", map[string]any{"field": "diagram"})
		}
		if raw := ro["to"]; raw == nil || json.Unmarshal(raw, &to) != nil || to == "" {
			return nil, NewError(CodeValidationError, "diagram relationship endpoints are required", map[string]any{"field": "diagram"})
		}
		rel := RelationshipInput{From: from, To: to}
		if raw, ok := ro["kind"]; ok {
			if json.Unmarshal(raw, &rel.Kind) != nil {
				return nil, NewError(CodeValidationError, "diagram relationship kind must be a string", map[string]any{"field": "diagram"})
			}
		}
		if raw, ok := ro["label"]; ok {
			if json.Unmarshal(raw, &rel.Label) != nil {
				return nil, NewError(CodeValidationError, "diagram relationship label must be a string", map[string]any{"field": "diagram"})
			}
		}
		out.Relationships = append(out.Relationships, rel)
	}
	return out, nil
}

func diagramSemanticErrors(d *DiagramInput, implementationCodePaths map[string]bool) []string {
	var errs []string
	names := map[string]bool{}
	for _, cls := range d.Classes {
		if names[cls.Name] {
			errs = append(errs, "duplicate class name "+cls.Name)
		}
		names[cls.Name] = true
		if cls.Kind == "new" {
			file, ok := NormalizeRelativePath(cls.File)
			if !ok || !implementationCodePaths[file] {
				errs = append(errs, "new class "+cls.Name+" must reference a code file in the current implementation")
			}
		} else if cls.DetailsSet {
			errs = append(errs, "existing class "+cls.Name+" must not carry details")
		}
	}
	for _, rel := range d.Relationships {
		if !names[rel.From] || !names[rel.To] {
			errs = append(errs, "relationship references unknown class: "+rel.From+" -> "+rel.To)
		}
	}
	return errs
}
