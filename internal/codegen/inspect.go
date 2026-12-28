package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// Dependency says that Source refers to Target.
type Dependency struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// References lists dependencies that no edge stands for: references written by
// hand in expressions, nested blocks, and raw bodies.
func References(p *graph.Project) []Dependency {
	ids := map[string]string{}
	seen := map[Dependency]bool{}
	for _, n := range p.Nodes {
		ids[n.Address()] = n.ID
	}
	for _, e := range p.Edges {
		seen[Dependency{e.Source, e.Target}] = true
	}
	out := []Dependency{}
	for _, n := range p.Nodes {
		addrs := nodeReferences(n, n.Attributes)
		sort.Strings(addrs)
		for _, addr := range addrs {
			d := Dependency{Source: n.ID, Target: ids[addr]}
			if d.Target == "" || d.Target == n.ID || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// RenderBody renders what a node's raw body would have to be to produce its
// current output: arguments, including those set by edges, and nested blocks.
// Meta-arguments, depends_on and lifecycle stay with the graph in raw mode.
func RenderBody(p *graph.Project, id string, opts Options) (string, error) {
	if err := p.Validate(); err != nil {
		return "", fmt.Errorf("codegen: invalid project: %w", err)
	}
	g := &generator{opts: opts}
	nodes, err := g.resolve(p)
	if err != nil {
		return "", err
	}
	r, ok := nodes[id]
	if !ok {
		return "", fmt.Errorf("codegen: unknown node %q", id)
	}
	if r.node.Mode == graph.ModeRaw {
		return r.node.Raw, nil
	}
	f := hclwrite.NewEmptyFile()
	names := orderAttributes(r.attrs, g.canonicalOrder(r.node))
	for _, name := range names {
		if err := setAttribute(f.Body(), name, r.attrs[name]); err != nil {
			return "", fmt.Errorf("node %s: %w", id, err)
		}
	}
	if err := emitNestedBlocks(f.Body(), r.node.Blocks, len(names) > 0, g.nestedOrder(r.node)); err != nil {
		return "", fmt.Errorf("node %s: %w", id, err)
	}
	return strings.TrimRight(string(hclwrite.Format(f.Bytes())), "\n"), nil
}
