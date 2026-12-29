// Package codegen turns a Vishwakarma graph document into idiomatic Terraform
// configuration using hclwrite — the same library terraform fmt uses — so the
// output is formatted correctly by construction rather than by post-processing.
package codegen

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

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
	FileMain      = graph.FileMain
	FileProviders = graph.FileProviders
	FileVariables = graph.FileVariables
	FileOutputs   = graph.FileOutputs
	FileLocals    = graph.FileLocals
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

// AttributeOrdering supplies the canonical attribute order for a node. It takes
// the whole node because the type alone does not identify the provider: google
// and google-beta, for one, define the same types.
//
// A provider schema implements this so that required arguments come first in
// their documented order; until one is wired in, ordering falls back to
// alphabetical, which is still deterministic.
type AttributeOrdering interface {
	AttributeOrder(n graph.Node) []string
	// NestedAttributeOrder is the same for a nested block, given the names of
	// the blocks leading to it.
	NestedAttributeOrder(n graph.Node, path []string) []string
}

// AttributeTyping says whether an attribute holds a list. A provider schema
// implements this so that edges into a list attribute are written as a list and
// several edges into a single-valued one are rejected.
type AttributeTyping interface {
	// AttributeIsList reports whether the attribute is a list or set. known is
	// false when the type or attribute is not in the schema.
	AttributeIsList(n graph.Node, attr string) (isList, known bool)
	// ReferenceIsList is the same for reading an attribute of the node. It only
	// differs for a module, whose inputs and outputs can share a name.
	ReferenceIsList(n graph.Node, attr string) (isList, known bool)
}

// Options controls generation.
type Options struct {
	// Ordering is optional; nil means alphabetical attribute order.
	Ordering AttributeOrdering
	// Typing is optional; nil means a lone edge is written as a single value
	// and several edges into one attribute are written as a list.
	Typing AttributeTyping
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
	return g.opts.Ordering.AttributeOrder(n)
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

	incoming := map[string]map[string][]edgeRef{} // node -> attribute -> refs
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
					e.ID, e.SourceAttr, e.SourceAttr, g.edgeReference(e, tgt.node).src)
				continue
			}
			if incoming[e.Source] == nil {
				incoming[e.Source] = map[string][]edgeRef{}
			}
			incoming[e.Source][e.SourceAttr] = appendRef(incoming[e.Source][e.SourceAttr], g.edgeReference(e, tgt.node))
		case graph.EdgeDependsOn:
			addDep(e.Source, tgt.node.Address())
		}
	}

	// Walk nodes and attributes in a fixed order so that, with several problems
	// present, the same one is reported every time.
	for _, n := range p.Nodes {
		attrs := make([]string, 0, len(incoming[n.ID]))
		for attr := range incoming[n.ID] {
			attrs = append(attrs, attr)
		}
		sort.Strings(attrs)
		for _, attr := range attrs {
			v, err := g.combineRefs(n, attr, incoming[n.ID][attr])
			if err != nil {
				return nil, err
			}
			out[n.ID].attrs[attr] = v
		}
	}

	for _, n := range p.Nodes {
		for _, depID := range n.Meta.DependsOn {
			dep, ok := out[depID]
			if !ok {
				return nil, &NodeError{n.ID, fmt.Errorf("depends_on references unknown node %q", depID)}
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
// any reference pointing at another node, wherever in the node it appears.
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
		for _, addr := range nodeReferences(n, nodes[n.ID].attrs) {
			link(n.ID, addrToID[addr])
		}
	}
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
	comment string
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
		add(g.fileForNode(p, r.node), chunk{nodeID: id, comment: r.node.Comment, content: b})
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

	for _, x := range p.Extras {
		b, err := render(func(body *hclwrite.Body) error { return appendExtra(body, x) })
		if err != nil {
			return nil, err
		}
		file := x.File
		if file == "" || g.opts.SingleFile {
			file = FileMain
		}
		add(file, chunk{content: b})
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
		if c.comment != "" {
			for _, l := range strings.Split(strings.TrimRight(c.comment, "\n"), "\n") {
				buf.WriteString(strings.TrimRight("# "+strings.TrimRight(l, "\r"), " ") + "\n")
				line++
			}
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
	return grp.FileName()
}

func cvString(s string) cty.Value { return cty.StringVal(s) }
func cvBool(b bool) cty.Value     { return cty.BoolVal(b) }
