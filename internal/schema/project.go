package schema

import (
	"errors"
	"fmt"
	"strings"

	goversion "github.com/hashicorp/go-version"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// ProjectSchemas holds everything known about what a project's nodes accept
// and return. It implements codegen.AttributeOrdering and
// codegen.AttributeTyping by sending each node to its own provider or module.
type ProjectSchemas struct {
	// Providers is keyed by the provider's local name.
	Providers map[string]*ProviderSchema
	// Modules is keyed by source and version; use Module to look one up.
	Modules map[string]*ModuleSchema
}

// Module returns the schema of the module a node uses.
func (s ProjectSchemas) Module(n graph.Node) (*ModuleSchema, bool) {
	if n.Kind != graph.KindModule {
		return nil, false
	}
	m, ok := s.Modules[moduleKey(n)]
	return m, ok
}

// Missing is a provider or module a project uses but whose schema could not be
// loaded.
type Missing struct {
	// Ref identifies a provider as `schema fetch` accepts it.
	Ref string
	// Module and Version are set instead if it is a module.
	Module, Version string
	Err             error
}

// Fetchable reports whether downloading the schema would help.
func (m Missing) Fetchable() bool { return errors.Is(m.Err, ErrNotCached) }

// String names what is missing.
func (m Missing) String() string {
	if m.Module != "" {
		return "module " + displayRef(m.Module, m.Version)
	}
	return m.Ref
}

// LoadProject loads schemas for the providers and modules the project's nodes
// use. Relative module sources start from baseDir. It never touches the
// network. Schemas only refine the output, so one that is not available is
// reported rather than failing the whole project.
func (c *Cache) LoadProject(p *graph.Project, baseDir string) (ProjectSchemas, []Missing) {
	schemas := ProjectSchemas{Providers: map[string]*ProviderSchema{}, Modules: map[string]*ModuleSchema{}}
	used := map[string]bool{}
	modules := map[string]graph.Node{}
	for _, n := range p.Nodes {
		if name := ProviderLocalName(n); name != "" {
			used[name] = true
		}
		if n.Kind == graph.KindModule && n.Source != "" {
			modules[moduleKey(n)] = n
		}
	}

	var missing []Missing
	for _, name := range sortedNames(used) {
		source, constraint := providerRequirement(p, name)
		ps, err := c.FindMatching(source, constraint)
		if err != nil {
			missing = append(missing, Missing{Ref: displayRef(source, constraint), Err: err})
			continue
		}
		schemas.Providers[name] = ps
	}
	for _, key := range sortedNames(modules) {
		n := modules[key]
		m, err := c.Module(n.Source, n.Version, baseDir)
		if err != nil {
			missing = append(missing, Missing{Module: n.Source, Version: n.Version, Err: err})
			continue
		}
		schemas.Modules[key] = m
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
	_, address := NormalizeSource(source)
	cached, err := c.Versions(address)
	if err != nil {
		return nil, err
	}
	version, err := newestMatching(cached, constraint)
	if err != nil {
		return nil, err
	}
	if version == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotCached, displayRef(source, constraint))
	}
	return c.Get(address, version)
}

// newestMatching picks the highest version satisfying a constraint, or "" if
// there is none.
func newestMatching(versions []string, constraint string) (string, error) {
	var constraints goversion.Constraints
	if strings.TrimSpace(constraint) != "" {
		var err error
		if constraints, err = goversion.NewConstraint(constraint); err != nil {
			return "", fmt.Errorf("version constraint %q: %w", constraint, err)
		}
	}
	var best *goversion.Version
	bestText := ""
	for _, s := range versions {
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
			best, bestText = v, s
		}
	}
	return bestText, nil
}

// AttributeOrder implements codegen.AttributeOrdering.
func (s ProjectSchemas) AttributeOrder(n graph.Node) []string {
	if m, ok := s.Module(n); ok {
		return names(m.Settable())
	}
	ps, ok := s.Providers[ProviderLocalName(n)]
	if !ok {
		return nil
	}
	return ps.AttributeOrder(n.Kind, n.Type)
}

// NestedAttributeOrder implements codegen.AttributeOrdering.
func (s ProjectSchemas) NestedAttributeOrder(n graph.Node, path []string) []string {
	ps, ok := s.Providers[ProviderLocalName(n)]
	if !ok {
		return nil
	}
	return ps.NestedAttributeOrder(n.Kind, n.Type, path)
}

// AttributeIsList implements codegen.AttributeTyping.
func (s ProjectSchemas) AttributeIsList(n graph.Node, attr string) (isList, known bool) {
	if m, ok := s.Module(n); ok {
		a, _ := m.Inputs.AttributeByName(attr)
		return a.isList()
	}
	ps, ok := s.Providers[ProviderLocalName(n)]
	if !ok {
		return false, false
	}
	return ps.AttributeIsList(n.Kind, n.Type, attr)
}

// ReferenceIsList implements codegen.AttributeTyping.
func (s ProjectSchemas) ReferenceIsList(n graph.Node, attr string) (isList, known bool) {
	if n.Kind != graph.KindModule {
		return s.AttributeIsList(n, attr)
	}
	m, ok := s.Module(n)
	if !ok {
		return false, false
	}
	a, _ := m.Output(attr)
	return a.isList()
}
