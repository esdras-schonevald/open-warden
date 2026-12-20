package review

import (
	"context"
	"errors"
	"strings"
)

// DiagramProvider is the internal round-scoped deterministic diagram hook.
// The future tree-sitter-backed mapper plugs in here; UI and commit code never
// depend on a concrete provider. When unavailable or failing, the review uses
// the agent diagram fallback and otherwise shows a non-blocking failure notice.
type DiagramProvider interface {
	Name() string
	Generate(ctx context.Context, input ProviderInput) (*DiagramInput, error)
}

type ProviderInput struct {
	Workdir      string
	BaselineTree string
	CurrentTree  string
	Files        []string
}

// ErrProviderUnavailable marks a deterministic provider that is not available.
var ErrProviderUnavailable = errors.New("No deterministic diagram provider available")

type UnavailableProvider struct{}

func (UnavailableProvider) Name() string { return "unavailable" }
func (UnavailableProvider) Generate(context.Context, ProviderInput) (*DiagramInput, error) {
	return nil, ErrProviderUnavailable
}

type resolvedDiagram struct {
	ok      bool
	source  string
	diagram *DiagramInput
	message string
}

func resolveDiagram(ctx context.Context, provider DiagramProvider, workdir, baselineTree, currentTree string, roundFiles []string, input *Input, implementationCodePaths map[string]bool) resolvedDiagram {
	failureMessage := "No deterministic diagram provider available"
	if provider != nil {
		diagram, err := provider.Generate(ctx, ProviderInput{
			Workdir:      workdir,
			BaselineTree: baselineTree,
			CurrentTree:  currentTree,
			Files:        append([]string(nil), roundFiles...),
		})
		if err != nil {
			failureMessage = err.Error()
			if strings.TrimSpace(failureMessage) == "" {
				failureMessage = "Deterministic diagram provider failed"
			}
		} else if diagram == nil {
			failureMessage = "Deterministic diagram provider returned no diagram"
		} else {
			shape := diagramShapeError(diagram)
			if shape != "" {
				failureMessage = "Deterministic diagram provider returned an invalid diagram: " + shape
			} else if semantic := diagramSemanticErrors(diagram, implementationCodePaths); len(semantic) > 0 {
				failureMessage = "Deterministic diagram was semantically invalid: " + semantic[0]
			} else {
				return resolvedDiagram{ok: true, source: "deterministic", diagram: diagram}
			}
		}
	}
	if input != nil && input.Diagram != nil {
		if semantic := diagramSemanticErrors(input.Diagram, implementationCodePaths); len(semantic) == 0 {
			return resolvedDiagram{ok: true, source: "agent", diagram: input.Diagram}
		} else {
			return resolvedDiagram{ok: false, source: "agent", message: "Agent diagram was semantically invalid: " + semantic[0]}
		}
	}
	return resolvedDiagram{ok: false, source: "none", message: failureMessage}
}

func diagramShapeError(d *DiagramInput) string {
	if d == nil {
		return "diagram must be an object"
	}
	if d.Languages == nil || d.Classes == nil || d.Relationships == nil {
		return "diagram must include languages, classes and relationships arrays"
	}
	for _, cls := range d.Classes {
		if strings.TrimSpace(cls.Name) == "" {
			return "diagram class name is required"
		}
		if cls.Kind != "new" && cls.Kind != "existing" {
			return "diagram class kind must be new or existing"
		}
	}
	for _, rel := range d.Relationships {
		if rel.From == "" || rel.To == "" {
			return "diagram relationship endpoints are required"
		}
	}
	return ""
}

type normalizedDiagram struct {
	view          DiagramView
	newClassFiles map[string]bool
}

func normalizeRoundDiagram(resolved resolvedDiagram, roundCodePaths map[string]bool) normalizedDiagram {
	if !resolved.ok {
		return normalizedDiagram{
			view: DiagramView{
				Status:        "failed",
				Languages:     []string{},
				Nodes:         []DiagramNode{},
				Relationships: []DiagramRelationship{},
				Message:       resolved.message,
			},
			newClassFiles: map[string]bool{},
		}
	}
	diagram := resolved.diagram
	newClasses := make([]ClassInput, 0)
	for _, cls := range diagram.Classes {
		if cls.Kind != "new" {
			continue
		}
		normalized, ok := NormalizeRelativePath(cls.File)
		if !ok || !roundCodePaths[normalized] {
			continue
		}
		cls.File = normalized
		newClasses = append(newClasses, cls)
	}
	if len(newClasses) == 0 {
		return normalizedDiagram{
			view: DiagramView{
				Status:        "empty",
				Languages:     append([]string{}, diagram.Languages...),
				Nodes:         []DiagramNode{},
				Relationships: []DiagramRelationship{},
			},
			newClassFiles: map[string]bool{},
		}
	}
	newNames := map[string]bool{}
	for _, cls := range newClasses {
		newNames[cls.Name] = true
	}
	var relevant []RelationshipInput
	for _, rel := range diagram.Relationships {
		if newNames[rel.From] || newNames[rel.To] {
			relevant = append(relevant, rel)
		}
	}
	existingNames := map[string]bool{}
	for _, rel := range relevant {
		if !newNames[rel.From] {
			existingNames[rel.From] = true
		}
		if !newNames[rel.To] {
			existingNames[rel.To] = true
		}
	}
	nodes := make([]DiagramNode, 0, len(newClasses)+len(existingNames))
	for _, cls := range newClasses {
		node := DiagramNode{Name: cls.Name, Kind: "new", Muted: false}
		if cls.DetailsSet {
			node.Details = append([]string{}, cls.Details...)
		}
		nodes = append(nodes, node)
	}
	for _, cls := range diagram.Classes {
		if cls.Kind == "existing" && existingNames[cls.Name] {
			nodes = append(nodes, DiagramNode{Name: cls.Name, Kind: "existing", Muted: true})
		}
	}
	rels := make([]DiagramRelationship, 0, len(relevant))
	for _, rel := range relevant {
		rels = append(rels, DiagramRelationship{From: rel.From, To: rel.To, Kind: rel.Kind, Label: rel.Label})
	}
	newClassFiles := map[string]bool{}
	for _, cls := range newClasses {
		newClassFiles[cls.File] = true
	}
	return normalizedDiagram{
		view: DiagramView{
			Status:        "ok",
			Languages:     append([]string{}, diagram.Languages...),
			Nodes:         nodes,
			Relationships: rels,
		},
		newClassFiles: newClassFiles,
	}
}
