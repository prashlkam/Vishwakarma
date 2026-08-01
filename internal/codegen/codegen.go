// Package codegen turns a Vishwakarma graph document into idiomatic Terraform
// configuration using hclwrite — the same library terraform fmt uses — so the
// output is formatted correctly by construction rather than by post-processing.
package codegen

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/zclconf/go-cty/cty"
)

// DefaultHeader is prepended to every generated file. It records provenance
// without claiming ownership: these files are the source of truth and editing
// them by hand is expected, not a mistake.
const DefaultHeader = "# Generated with Vishwakarma. This is ordinary Terraform — edit it freely."

// Standard output file names, matching conventional module layout.
const (
	FileMain      = "main.tf"
	FileProviders = "providers.tf"
	FileVariables = "variables.tf"
	FileOutputs   = "outputs.tf"
	FileLocals    = "locals.tf"
)

// File is one generated Terraform file.
type File struct {
	Name    string `json:"name"`
	Content []byte `json:"content"`
}

// Span locates a node's block in the generated output. Terraform diagnostics
// carry file and line, so this is what lets a validation error be shown on the
// canvas node that caused it instead of in an opaque error list.
type Span struct {
	File      string `json:"file"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
}

// SourceMap maps node IDs to their generated location.
type SourceMap struct {
	Nodes map[string]Span `json:"nodes"`
}

// Warning is a non-fatal codegen note, attributed to a node where possible.
type Warning struct {
	NodeID  string `json:"nodeId,omitempty"`
	Message string `json:"message"`
}

// Result is everything a single generation run produces.
type Result struct {
	Files     []File     `json:"files"`
	SourceMap *SourceMap `json:"sourceMap"`
	Warnings  []Warning  `json:"warnings,omitempty"`
}

// FileByName returns a generated file by name.
func (r *Result) FileByName(name string) (File, bool) {
	for _, f := range r.Files {
		if f.Name == name {
			return f, true
		}
	}
	return File{}, false
}

// AttributeOrdering supplies the canonical attribute order for a node type.
// A provider schema implements this so that required arguments come first in
// their documented order; until one is wired in, ordering falls back to
// alphabetical, which is still deterministic.
type AttributeOrdering interface {
	AttributeOrder(kind graph.NodeKind, typeName string) []string
}

// Options controls generation.
type Options struct {
	// Ordering is optional; nil means alphabetical attribute order.
	Ordering AttributeOrdering
	// SingleFile puts everything in main.tf instead of splitting by convention.
	SingleFile bool
	// Header overrides DefaultHeader. Set OmitHeader to suppress it entirely.
	Header     string
	OmitHeader bool
}

type generator struct {
	opts     Options
	warnings []Warning
}

func (g *generator) canonicalOrder(n graph.Node) []string {
	if g.opts.Ordering == nil {
		return nil
	}
	return g.opts.Ordering.AttributeOrder(n.Kind, n.Type)
}

func (g *generator) warn(nodeID, format string, args ...any) {
	g.warnings = append(g.warnings, Warning{NodeID: nodeID, Message: fmt.Sprintf(format, args...)})
}

// Generate renders the project to Terraform files.
func Generate(p *graph.Project, opts Options) (*Result, error) {
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("codegen: invalid project: %w", err)
	}
	g := &generator{opts: opts}

	resolvedNodes, err := g.resolve(p)
	if err != nil {
		return nil, err
	}
	order, err := topoSort(p, resolvedNodes)
	if err != nil {
		return nil, err
	}

	files, err := g.assemble(p, resolvedNodes, order)
	if err != nil {
		return nil, err
	}
	return &Result{Files: files.files, SourceMap: files.sourceMap, Warnings: g.warnings}, nil
}

// resolve merges edge-derived attributes and dependencies into each node, so
// that edges — not duplicated attribute state — remain the single source of
// truth for how nodes reference each other.
func (g *generator) resolve(p *graph.Project) (map[string]*resolved, error) {
	out := make(map[string]*resolved, len(p.Nodes))
	for _, n := range p.Nodes {
		attrs := make(map[string]graph.Value, len(n.Attributes))
		for k, v := range n.Attributes {
			attrs[k] = v
		}
		out[n.ID] = &resolved{node: n, attrs: attrs}
	}

	dependsOn := map[string]map[string]bool{}
	addDep := func(sourceID, addr string) {
		if dependsOn[sourceID] == nil {
			dependsOn[sourceID] = map[string]bool{}
		}
		dependsOn[sourceID][addr] = true
	}

	for _, e := range p.Edges {
		src := out[e.Source]
		tgt := out[e.Target]
		if src == nil || tgt == nil {
			continue // already reported by Validate
		}
		switch e.Kind {
		case graph.EdgeAttribute:
			if src.node.Mode == graph.ModeRaw {
				// A raw body is verbatim by definition; injecting an attribute
				// would fight the user's own HCL. Say so rather than silently
				// dropping the edge.
				g.warn(src.node.ID, "edge %s sets %q, but this node is in raw mode — write the reference by hand: %s = %s",
					e.ID, e.SourceAttr, e.SourceAttr, tgt.node.Address()+"."+e.TargetAttr)
				continue
			}
			parts := append(append([]string{}, tgt.node.AddressParts()...), e.TargetAttr)
			src.attrs[e.SourceAttr] = graph.Value{Kind: graph.ValueReference, Traversal: parts}
		case graph.EdgeDependsOn:
			addDep(e.Source, tgt.node.Address())
		}
	}

	for _, n := range p.Nodes {
		for _, depID := range n.Meta.DependsOn {
			dep, ok := out[depID]
			if !ok {
				return nil, fmt.Errorf("codegen: node %s: depends_on references unknown node %q", n.ID, depID)
			}
			addDep(n.ID, dep.node.Address())
		}
	}

	for id, addrs := range dependsOn {
		list := make([]string, 0, len(addrs))
		for a := range addrs {
			list = append(list, a)
		}
		sort.Strings(list)
		out[id].dependsOn = list
	}
	return out, nil
}

// topoSort orders nodes so dependencies appear before dependents, matching how
// configuration reads when written by hand. Ties break on address to keep
// output stable across runs.
func topoSort(p *graph.Project, nodes map[string]*resolved) ([]string, error) {
	deps := map[string]map[string]bool{} // node -> nodes it depends on
	dependents := map[string][]string{}  // node -> nodes depending on it
	addrToID := map[string]string{}

	for _, n := range p.Nodes {
		deps[n.ID] = map[string]bool{}
		addrToID[n.Address()] = n.ID
	}

	addEdge(deps, dependents, p, nodes, addrToID)

	// Kahn's algorithm with a sorted ready set.
	ready := make([]string, 0, len(p.Nodes))
	for _, n := range p.Nodes {
		if len(deps[n.ID]) == 0 {
			ready = append(ready, n.ID)
		}
	}
	byAddr := func(ids []string) {
		sort.Slice(ids, func(i, j int) bool {
			return nodes[ids[i]].node.Address() < nodes[ids[j]].node.Address()
		})
	}
	byAddr(ready)

	order := make([]string, 0, len(p.Nodes))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)

		var freed []string
		for _, dep := range dependents[id] {
			delete(deps[dep], id)
			if len(deps[dep]) == 0 {
				freed = append(freed, dep)
			}
		}
		byAddr(freed)
		ready = append(ready, freed...)
		byAddr(ready)
	}

	if len(order) != len(p.Nodes) {
		var stuck []string
		for _, n := range p.Nodes {
			if len(deps[n.ID]) > 0 {
				stuck = append(stuck, n.Address())
			}
		}
		sort.Strings(stuck)
		return nil, fmt.Errorf("codegen: dependency cycle among %s", strings.Join(stuck, ", "))
	}
	return order, nil
}

// addEdge records dependencies from explicit edges, resolved depends_on, and
// any reference values pointing at another node — including references the user
// typed by hand inside an expression.
func addEdge(deps map[string]map[string]bool, dependents map[string][]string, p *graph.Project, nodes map[string]*resolved, addrToID map[string]string) {
	link := func(from, to string) {
		if from == to || to == "" {
			return
		}
		if !deps[from][to] {
			deps[from][to] = true
			dependents[to] = append(dependents[to], from)
		}
	}

	for _, e := range p.Edges {
		link(e.Source, e.Target)
	}
	for _, n := range p.Nodes {
		for _, depID := range n.Meta.DependsOn {
			link(n.ID, depID)
		}
		for _, v := range nodes[n.ID].attrs {
			for _, addr := range referencedAddresses(v) {
				link(n.ID, addrToID[addr])
			}
		}
		for _, blocks := range n.Blocks {
			for _, b := range blocks {
				for _, v := range b.Attributes {
					for _, addr := range referencedAddresses(v) {
						link(n.ID, addrToID[addr])
					}
				}
			}
		}
	}
}

// referencedAddresses returns candidate node addresses a value refers to.
//
// Expressions are parsed rather than pattern-matched, so a reference the user
// typed by hand inside `cidrsubnet(...)` or `merge(...)` still orders the
// output correctly. A parse failure here is not fatal — it degrades ordering,
// and the expression's real diagnostic surfaces during emission.
func referencedAddresses(v graph.Value) []string {
	switch v.Kind {
	case graph.ValueReference:
		return addressesFromParts(v.Traversal)
	case graph.ValueExpression:
		expr, diags := hclsyntax.ParseExpression([]byte(v.Expression), "expression.hcl", hcl.InitialPos)
		if diags.HasErrors() {
			return nil
		}
		var out []string
		for _, t := range expr.Variables() {
			out = append(out, addressesFromParts(traversalParts(t))...)
		}
		return out
	default:
		return nil
	}
}

// traversalParts flattens an hcl.Traversal into its leading identifier parts,
// stopping at the first index step since addresses never contain one.
func traversalParts(t hcl.Traversal) []string {
	var parts []string
	for _, step := range t {
		switch s := step.(type) {
		case hcl.TraverseRoot:
			parts = append(parts, s.Name)
		case hcl.TraverseAttr:
			parts = append(parts, s.Name)
		default:
			return parts
		}
	}
	return parts
}

// addressesFromParts derives the node address prefixes a traversal could name:
// "aws_vpc.main" for a resource, "data.aws_ami.ubuntu" for a data source.
func addressesFromParts(parts []string) []string {
	var out []string
	if len(parts) >= 2 {
		out = append(out, strings.Join(parts[:2], "."))
	}
	if len(parts) >= 3 && parts[0] == "data" {
		out = append(out, strings.Join(parts[:3], "."))
	}
	if len(parts) >= 2 && parts[0] == "module" {
		out = append(out, strings.Join(parts[:2], "."))
	}
	return out
}

type assembled struct {
	files     []File
	sourceMap *SourceMap
}

// chunk is one rendered top-level block plus the node it came from, if any.
// Rendering blocks individually is what makes exact line spans available for
// the source map.
type chunk struct {
	nodeID  string
	content []byte
}

func (g *generator) assemble(p *graph.Project, nodes map[string]*resolved, order []string) (*assembled, error) {
	chunks := map[string][]chunk{}
	var fileOrder []string
	add := func(file string, c chunk) {
		if _, seen := chunks[file]; !seen {
			fileOrder = append(fileOrder, file)
		}
		chunks[file] = append(chunks[file], c)
	}

	render := func(fn func(*hclwrite.Body) error) ([]byte, error) {
		f := hclwrite.NewEmptyFile()
		if err := fn(f.Body()); err != nil {
			return nil, err
		}
		return f.Bytes(), nil
	}

	settingsFile := FileProviders
	varsFile, outsFile, localsFile := FileVariables, FileOutputs, FileLocals
	if g.opts.SingleFile {
		settingsFile, varsFile, outsFile, localsFile = FileMain, FileMain, FileMain, FileMain
	}

	// terraform block, then providers.
	b, err := render(func(body *hclwrite.Body) error { return g.emitTerraformBlock(body, p) })
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) > 0 {
		add(settingsFile, chunk{content: b})
	}
	for _, pc := range p.Providers {
		b, err := render(func(body *hclwrite.Body) error { return g.emitProvider(body, pc) })
		if err != nil {
			return nil, err
		}
		add(settingsFile, chunk{content: b})
	}

	for _, v := range p.Variables {
		b, err := render(func(body *hclwrite.Body) error { return g.emitVariable(body, v) })
		if err != nil {
			return nil, err
		}
		add(varsFile, chunk{content: b})
	}

	if len(p.Locals) > 0 {
		b, err := render(func(body *hclwrite.Body) error { return g.emitLocals(body, p.Locals) })
		if err != nil {
			return nil, err
		}
		add(localsFile, chunk{content: b})
	}

	for _, id := range order {
		r := nodes[id]
		b, err := render(func(body *hclwrite.Body) error { return g.emitNode(body, *r) })
		if err != nil {
			return nil, err
		}
		add(g.fileForNode(p, r.node), chunk{nodeID: id, content: b})
	}

	for _, o := range p.Outputs {
		resolvedOut := o
		addrs := make([]string, 0, len(o.DependsOn))
		for _, depID := range o.DependsOn {
			n, ok := p.NodeByID(depID)
			if !ok {
				return nil, fmt.Errorf("codegen: output %q: depends_on references unknown node %q", o.Name, depID)
			}
			addrs = append(addrs, n.Address())
		}
		sort.Strings(addrs)
		resolvedOut.DependsOn = addrs

		b, err := render(func(body *hclwrite.Body) error { return g.emitOutput(body, resolvedOut) })
		if err != nil {
			return nil, err
		}
		add(outsFile, chunk{content: b})
	}

	sort.Strings(fileOrder)
	out := &assembled{sourceMap: &SourceMap{Nodes: map[string]Span{}}}
	for _, name := range fileOrder {
		content, spans := g.joinChunks(name, chunks[name])
		out.files = append(out.files, File{Name: name, Content: content})
		for id, s := range spans {
			out.sourceMap.Nodes[id] = s
		}
	}
	return out, nil
}

// joinChunks concatenates rendered blocks with a blank line between them,
// tracking the line span of each node's block as it goes.
func (g *generator) joinChunks(name string, cs []chunk) ([]byte, map[string]Span) {
	var buf bytes.Buffer
	spans := map[string]Span{}
	line := 1

	if !g.opts.OmitHeader {
		header := g.opts.Header
		if header == "" {
			header = DefaultHeader
		}
		buf.WriteString(header)
		buf.WriteString("\n\n")
		line += strings.Count(header, "\n") + 2
	}

	for i, c := range cs {
		if i > 0 {
			buf.WriteString("\n")
			line++
		}
		n := bytes.Count(c.content, []byte("\n"))
		if c.nodeID != "" {
			spans[c.nodeID] = Span{File: name, StartLine: line, EndLine: line + n - 1}
		}
		buf.Write(c.content)
		line += n
	}
	return hclwrite.Format(buf.Bytes()), spans
}

// fileForNode routes a node to its output file: its group's file, or main.tf
// when ungrouped.
func (g *generator) fileForNode(p *graph.Project, n graph.Node) string {
	if g.opts.SingleFile || n.GroupID == "" {
		return FileMain
	}
	grp, ok := p.GroupByID(n.GroupID)
	if !ok {
		return FileMain
	}
	if grp.File != "" {
		return grp.File
	}
	return sanitizeFileName(grp.Name) + ".tf"
}

// sanitizeFileName turns a group name into a safe file stem.
func sanitizeFileName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		case r == ' ', r == '/', r == '.':
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "group"
	}
	return b.String()
}

func cvString(s string) cty.Value { return cty.StringVal(s) }
func cvBool(b bool) cty.Value     { return cty.BoolVal(b) }
