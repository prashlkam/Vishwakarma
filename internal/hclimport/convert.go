package hclimport

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// SyntaxError is a problem in a hand-written body, by line.
type SyntaxError struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
}

// CheckRaw returns the syntax errors in a raw body.
func CheckRaw(raw string) []SyntaxError {
	out := []SyntaxError{}
	_, diags := hclsyntax.ParseConfig([]byte(raw), "raw.hcl", hcl.InitialPos)
	for _, d := range diags {
		if d.Severity != hcl.DiagError {
			continue
		}
		e := SyntaxError{Line: 1, Column: 1, Message: d.Summary + ": " + d.Detail}
		if d.Subject != nil {
			e.Line, e.Column = d.Subject.Start.Line, d.Subject.Start.Column
		}
		out = append(out, e)
	}
	return out
}

// ToRaw returns a copy of the project with a node switched to raw mode. The
// output stays the same; edges that set its arguments become references in the
// body.
func ToRaw(p *graph.Project, id string, opts codegen.Options) (*graph.Project, error) {
	body, err := codegen.RenderBody(p, id, opts)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("the node has nothing in it to edit as HCL yet; add an argument first")
	}
	out := clone(p)
	n, _ := out.NodeByID(id)
	n.Mode, n.Raw, n.Attributes, n.Blocks = graph.ModeRaw, body, nil, nil
	out.Edges = withoutAttributeEdges(out.Edges, id)
	return out, nil
}

// ToForm returns a copy of the project with a raw node switched to form mode.
// It fails, saying why, if that would lose or change anything.
func ToForm(p *graph.Project, id string, opts codegen.Options) (*graph.Project, error) {
	n, ok := p.NodeByID(id)
	if !ok {
		return nil, fmt.Errorf("unknown node %q", id)
	}
	if n.Mode != graph.ModeRaw {
		return p, nil
	}

	src := "resource \"r\" \"r\" {\n" + n.Raw + "\n}\n"
	f, diags := newSource("raw.hcl", []byte(src))
	if diags.HasErrors() {
		return nil, fmt.Errorf("the HCL has a syntax error")
	}
	block := f.body.Blocks[0]
	if hasDynamic(block.Body) {
		return nil, fmt.Errorf("it uses a dynamic block, which the form cannot show")
	}

	before, err := nodeOutput(p, *n, opts)
	if err != nil {
		return nil, err
	}

	// Set up an importer that knows every node, then convert just this one.
	im := &importer{project: p, nodes: map[string]*pending{}}
	var self *pending
	for _, other := range p.Nodes {
		entry := &pending{node: other}
		if other.ID == id {
			self = entry
		}
		im.nodes[other.Address()] = entry
	}
	self.file, self.block = f, block
	inBody := &pending{node: graph.Node{Kind: n.Kind, Source: ""}, file: f, block: block}
	readMeta(inBody)
	mergeMeta(&self.node, inBody.node)

	for level := withEdges; level < asRaw; level++ {
		im.convert(self, level)
		out := clone(p)
		target, _ := out.NodeByID(id)
		*target = self.node
		out.Edges = append(withoutAttributeEdges(out.Edges, id), fresh(out.Edges, self.edges)...)

		for _, c := range f.comments {
			lost := true
			for _, k := range self.keep {
				lost = lost && !(k.from <= c.from && c.to <= k.to)
			}
			if lost {
				return nil, fmt.Errorf("it has a comment the form cannot keep: %s", shorten(c.text))
			}
		}
		if after, err := nodeOutput(out, self.node, opts); err == nil && after == before {
			return out, nil
		}
	}
	return nil, fmt.Errorf("the form would not produce the same configuration")
}

// mergeMeta takes over meta-arguments written in a raw body.
func mergeMeta(n *graph.Node, body graph.Node) {
	if n.Meta.Count == nil {
		n.Meta.Count = body.Meta.Count
	}
	if n.Meta.ForEach == nil {
		n.Meta.ForEach = body.Meta.ForEach
	}
	if n.Meta.Provider == "" {
		n.Meta.Provider = body.Meta.Provider
	}
	if n.Kind == graph.KindModule && n.Version == "" {
		n.Version = body.Version
	}
	if n.Meta.Lifecycle == nil {
		n.Meta.Lifecycle = body.Meta.Lifecycle
	}
}

// fresh drops new depends_on edges that exist already and keeps IDs unique.
func fresh(existing, added []graph.Edge) []graph.Edge {
	ids, deps := map[string]bool{}, map[[2]string]bool{}
	for _, e := range existing {
		ids[e.ID] = true
		if e.Kind == graph.EdgeDependsOn {
			deps[[2]string{e.Source, e.Target}] = true
		}
	}
	var out []graph.Edge
	for _, e := range added {
		if e.Kind == graph.EdgeDependsOn && deps[[2]string{e.Source, e.Target}] {
			continue
		}
		for ids[e.ID] {
			e.ID += "x"
		}
		ids[e.ID] = true
		out = append(out, e)
	}
	return out
}

func nodeOutput(p *graph.Project, n graph.Node, opts codegen.Options) (string, error) {
	result, err := codegen.Generate(p, opts)
	if err != nil {
		return "", err
	}
	blocks, err := indexBlocks(result)
	if err != nil {
		return "", err
	}
	return blocks[n.Address()], nil
}

func clone(p *graph.Project) *graph.Project {
	out := *p
	out.Nodes = append([]graph.Node(nil), p.Nodes...)
	out.Edges = append([]graph.Edge(nil), p.Edges...)
	return &out
}

func withoutAttributeEdges(edges []graph.Edge, source string) []graph.Edge {
	var out []graph.Edge
	for _, e := range edges {
		if e.Kind != graph.EdgeAttribute || e.Source != source {
			out = append(out, e)
		}
	}
	return out
}
