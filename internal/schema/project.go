package schema

import (
	"fmt"
	"sort"
	"strings"

	goversion "github.com/hashicorp/go-version"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// ProjectSchemas holds the provider schemas a project uses, keyed by the
// provider's local name. It implements codegen.AttributeOrdering and
// codegen.AttributeTyping by sending each node to its own provider's schema.
type ProjectSchemas map[string]*ProviderSchema

// Missing is a provider a project uses but whose schema could not be loaded.
type Missing struct {
	// Ref identifies the provider as `schema fetch` accepts it.
	Ref string
	Err error
}

// LoadProject loads cached schemas for the providers the project's nodes use.
// It never touches the network. Schemas only refine the output, so a provider
// without a usable one is reported rather than failing the whole project.
func (c *Cache) LoadProject(p *graph.Project) (ProjectSchemas, []Missing) {
	used := map[string]bool{}
	for _, n := range p.Nodes {
		if name := ProviderLocalName(n); name != "" {
			used[name] = true
		}
	}
	names := make([]string, 0, len(used))
	for name := range used {
		names = append(names, name)
	}
	sort.Strings(names)

	schemas := ProjectSchemas{}
	var missing []Missing
	for _, name := range names {
		source, constraint := providerRequirement(p, name)
		ps, err := c.FindMatching(source, constraint)
		if err != nil {
			missing = append(missing, Missing{Ref: displayRef(source, constraint), Err: err})
			continue
		}
		schemas[name] = ps
	}
	return schemas, missing
}

// ProviderLocalName is the local name of the provider a node belongs to, by
// terraform's own rule: the provider meta-argument if set, otherwise the type's
// first word. It is empty for nodes no provider schema describes.
func ProviderLocalName(n graph.Node) string {
	if n.Kind != graph.KindResource && n.Kind != graph.KindData {
		return ""
	}
	name, _, _ := strings.Cut(n.Type, "_")
	if n.Meta.Provider != "" {
		name, _, _ = strings.Cut(n.Meta.Provider, ".")
	}
	if name == "terraform" {
		return "" // built into terraform, so there is no schema to fetch
	}
	return name
}

// providerRequirement finds the source and version constraint for a local name.
// It follows what codegen writes to required_providers: the first entry with a
// source wins, and without one terraform assumes hashicorp/<name>.
func providerRequirement(p *graph.Project, name string) (source, constraint string) {
	for _, pc := range p.Providers {
		if pc.Name == name && pc.Source != "" {
			return pc.Source, pc.Version
		}
	}
	return "hashicorp/" + name, ""
}

// FindMatching returns the highest cached version of a provider that satisfies
// a constraint, which is the version terraform init would choose among them.
//
// A schema outside the constraint is never used: attributes change between
// major versions, so it could describe a different resource.
func (c *Cache) FindMatching(source, constraint string) (*ProviderSchema, error) {
	var constraints goversion.Constraints
	if strings.TrimSpace(constraint) != "" {
		var err error
		if constraints, err = goversion.NewConstraint(constraint); err != nil {
			return nil, fmt.Errorf("version constraint %q: %w", constraint, err)
		}
	}

	_, address := NormalizeSource(source)
	cached, err := c.Versions(address)
	if err != nil {
		return nil, err
	}
	var best *goversion.Version
	bestDir := ""
	for _, s := range cached {
		v, err := goversion.NewVersion(s)
		if err != nil {
			continue
		}
		if constraints == nil {
			// Terraform only selects a prerelease that is asked for by name.
			if v.Prerelease() != "" {
				continue
			}
		} else if !constraints.Check(v) {
			continue
		}
		if best == nil || v.GreaterThan(best) {
			best, bestDir = v, s
		}
	}
	if best == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotCached, displayRef(source, constraint))
	}
	return c.Get(address, bestDir)
}

// AttributeOrder implements codegen.AttributeOrdering.
func (s ProjectSchemas) AttributeOrder(n graph.Node) []string {
	ps, ok := s[ProviderLocalName(n)]
	if !ok {
		return nil
	}
	return ps.AttributeOrder(n.Kind, n.Type)
}

// NestedAttributeOrder implements codegen.AttributeOrdering.
func (s ProjectSchemas) NestedAttributeOrder(n graph.Node, path []string) []string {
	ps, ok := s[ProviderLocalName(n)]
	if !ok {
		return nil
	}
	return ps.NestedAttributeOrder(n.Kind, n.Type, path)
}

// AttributeIsList implements codegen.AttributeTyping.
func (s ProjectSchemas) AttributeIsList(n graph.Node, attr string) (isList, known bool) {
	ps, ok := s[ProviderLocalName(n)]
	if !ok {
		return false, false
	}
	return ps.AttributeIsList(n.Kind, n.Type, attr)
}
