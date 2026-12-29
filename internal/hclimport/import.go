// Package hclimport reads Terraform configuration into a graph document.
//
// The rule is that nothing is lost quietly. Every imported block is generated
// again and compared with the original; one that would come out different is
// kept as raw HCL, and blocks the document has no model for are kept verbatim.
// Whatever cannot be kept, such as a comment inside a block, is reported.
package hclimport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// Note is something about the import the user should know.
type Note struct {
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

func (n Note) String() string {
	if n.Line == 0 {
		return n.File + ": " + n.Message
	}
	return fmt.Sprintf("%s:%d: %s", n.File, n.Line, n.Message)
}

// Result is an imported project.
type Result struct {
	Project *graph.Project `json:"project"`
	Notes   []Note         `json:"notes"`
	// Contents holds the files that were read, by name.
	Contents map[string][]byte `json:"-"`
}

// OptionsFunc supplies codegen options once the project's providers are known,
// along with the type, source and meta-arguments of its nodes.
type OptionsFunc func(*graph.Project) codegen.Options

// Dir imports every .tf file directly inside dir.
func Dir(dir string, options OptionsFunc) (*Result, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	contents := map[string][]byte{}
	var skipped []Note
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".tf.json"):
			skipped = append(skipped, Note{File: name, Message: "JSON configuration is not imported; the file is left as it is"})
		case strings.HasPrefix(name, "."), !strings.HasSuffix(name, ".tf"):
		case name == "override.tf", strings.HasSuffix(name, "_override.tf"):
			skipped = append(skipped, Note{File: name, Message: "override files are not imported; the file is left as it is"})
		default:
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			contents[name] = data
		}
	}
	if len(contents) == 0 {
		return nil, fmt.Errorf("there are no .tf files in %s", dir)
	}
	res, err := Files(contents, options)
	if err != nil {
		return nil, err
	}
	res.Notes = append(skipped, res.Notes...)
	return res, nil
}

// Files imports configuration held in memory.
func Files(contents map[string][]byte, options OptionsFunc) (*Result, error) {
	im := &importer{project: &graph.Project{Version: graph.SchemaVersion}, nodes: map[string]*pending{}}
	names := make([]string, 0, len(contents))
	for name := range contents {
		names = append(names, name)
	}
	sort.Strings(names)

	var problems hcl.Diagnostics
	for _, name := range names {
		f, diags := newSource(name, contents[name])
		problems = append(problems, diags...)
		if f != nil {
			im.files = append(im.files, f)
		}
	}
	if problems.HasErrors() {
		return nil, fmt.Errorf("the configuration has syntax errors:\n%s", describe(problems))
	}

	for _, f := range im.files {
		for _, b := range f.body.Blocks {
			if err := im.topLevel(f, b); err != nil {
				return nil, err
			}
		}
		for name, a := range f.body.Attributes {
			return nil, fmt.Errorf("%s:%d: %q is not allowed at the top level of a file", f.name, a.SrcRange.Start.Line, name)
		}
	}
	im.addPinnedProviders()

	// Which schemas to load depends on the nodes.
	for _, p := range im.order {
		im.project.Nodes = append(im.project.Nodes, p.node)
	}
	opts := codegen.Options{}
	if options != nil {
		opts = options(im.project)
	}
	if err := im.convertNodes(opts); err != nil {
		return nil, err
	}
	im.reportComments()
	layout(im.project)
	sort.SliceStable(im.notes, func(i, j int) bool {
		if im.notes[i].File != im.notes[j].File {
			return im.notes[i].File < im.notes[j].File
		}
		return im.notes[i].Line < im.notes[j].Line
	})
	if im.notes == nil {
		im.notes = []Note{}
	}
	return &Result{Project: im.project, Notes: im.notes, Contents: contents}, nil
}

func describe(diags hcl.Diagnostics) string {
	var lines []string
	for _, d := range diags {
		if d.Severity == hcl.DiagError {
			lines = append(lines, "  "+d.Error())
		}
	}
	return strings.Join(lines, "\n")
}

type importer struct {
	project *graph.Project
	files   []*source
	notes   []Note
	// nodes maps addresses to nodes still being converted, listed in order.
	nodes map[string]*pending
	order []*pending
	// pinned holds required_providers entries until all files are read.
	pinned []graph.ProviderConfig
}

// pending is a node and the block it came from.
type pending struct {
	node  graph.Node
	file  *source
	block *hclsyntax.Block
	edges []graph.Edge
	// keep records what the current conversion preserves verbatim.
	keep []span
}

func (im *importer) note(f *source, line int, format string, args ...any) {
	im.notes = append(im.notes, Note{File: f.name, Line: line, Message: fmt.Sprintf(format, args...)})
}

func (im *importer) topLevel(f *source, b *hclsyntax.Block) error {
	switch b.Type {
	case "resource", "data", "module":
		return im.addNode(f, b)
	case "variable":
		if v, ok := f.variable(b); ok {
			im.project.Variables = append(im.project.Variables, v)
			return nil
		}
	case "output":
		if o, ok := f.output(b); ok {
			im.project.Outputs = append(im.project.Outputs, o)
			return nil
		}
	case "locals":
		if len(b.Body.Blocks) == 0 {
			for _, a := range sortedAttributes(b.Body) {
				im.project.Locals = append(im.project.Locals, graph.Local{Name: a.Name, Value: f.keptValue(a.Expr)})
			}
			return nil
		}
	case "provider":
		if len(b.Labels) == 1 {
			im.project.Providers = append(im.project.Providers, f.provider(b))
			return nil
		}
	case "terraform":
		im.terraformBlock(f, b)
		return nil
	}
	im.keepVerbatim(f, b)
	return nil
}

// keepVerbatim stores a block the document has no model for.
func (im *importer) keepVerbatim(f *source, b *hclsyntax.Block) {
	from := f.commentStart(b)
	to := b.CloseBraceRange.End.Byte
	im.addExtra(f, f.text(span{from, to}))
	f.kept = append(f.kept, span{from, to})
}

func (im *importer) addExtra(f *source, text string) {
	file := f.name
	if !graph.ValidFileName(file) {
		file = ""
	}
	im.project.Extras = append(im.project.Extras, graph.Extra{
		ID: fmt.Sprintf("x%d", len(im.project.Extras)+1), File: file, HCL: text,
	})
}

func (im *importer) addNode(f *source, b *hclsyntax.Block) error {
	n := graph.Node{Mode: graph.ModeForm}
	switch {
	case b.Type == "module" && len(b.Labels) == 1:
		n.Kind, n.Name = graph.KindModule, b.Labels[0]
	case b.Type != "module" && len(b.Labels) == 2:
		n.Kind, n.Type, n.Name = graph.NodeKind(b.Type), b.Labels[0], b.Labels[1]
	default:
		return fmt.Errorf("%s:%d: %s block has the wrong number of labels", f.name, b.TypeRange.Start.Line, b.Type)
	}
	addr := n.Address()
	if prev, ok := im.nodes[addr]; ok {
		return fmt.Errorf("%s:%d: %s is already defined at %s:%d", f.name, b.TypeRange.Start.Line, addr,
			prev.file.name, prev.block.TypeRange.Start.Line)
	}
	n.ID = "n-" + strings.ReplaceAll(addr, ".", "-")
	for im.idTaken(n.ID) {
		n.ID += "-"
	}
	n.GroupID = im.groupFor(f)

	var span span
	n.Comment, span = f.comment(b)
	f.kept = append(f.kept, span)

	// Meta-arguments come first for every node: whether a reference can become
	// an edge depends on whether its target repeats.
	p := &pending{node: n, file: f, block: b}
	readMeta(p)
	im.nodes[addr] = p
	im.order = append(im.order, p)
	return nil
}

func (im *importer) idTaken(id string) bool { return im.byID(id) != nil }

func (im *importer) byID(id string) *pending {
	for _, p := range im.order {
		if p.node.ID == id {
			return p
		}
	}
	return nil
}

// groupFor returns the group standing for a file, creating it if needed.
func (im *importer) groupFor(f *source) string {
	if f.name == graph.FileMain {
		return ""
	}
	id := "g-" + strings.TrimSuffix(f.name, ".tf")
	if _, ok := im.project.GroupByID(id); ok {
		return id
	}
	if err := graph.GroupFileError(f.name); err != nil {
		if !f.misplaced {
			f.misplaced = true
			im.note(f, 0, "resources in this file will move to main.tf: %v", err)
		}
		return ""
	}
	im.project.Groups = append(im.project.Groups, graph.Group{ID: id, Name: strings.TrimSuffix(f.name, ".tf"), File: f.name})
	return id
}

// terraformBlock splits a terraform block into the settings the document
// models and whatever is left.
func (im *importer) terraformBlock(f *source, b *hclsyntax.Block) {
	tf := &im.project.Terraform
	rest := []span{}
	for _, a := range sortedAttributes(b.Body) {
		if v, ok := stringLiteral(a.Expr); ok && a.Name == "required_version" && tf.RequiredVersion == "" {
			tf.RequiredVersion = v
			continue
		}
		rest = append(rest, attributeSpan(a))
	}
	for _, nb := range b.Body.Blocks {
		switch nb.Type {
		case "required_providers":
			if pins, ok := f.requiredProviders(nb); ok {
				im.pinned = append(im.pinned, pins...)
				continue
			}
		case "backend":
			if len(nb.Labels) == 1 && len(nb.Body.Blocks) == 0 && tf.Backend == nil {
				tf.Backend = &graph.Backend{Type: nb.Labels[0], Config: f.attributes(nb.Body)}
				continue
			}
		}
		rest = append(rest, blockSpan(nb))
	}
	if len(rest) == 0 {
		return
	}
	var parts []string
	for _, s := range rest {
		parts = append(parts, f.text(s))
		f.kept = append(f.kept, s)
	}
	im.addExtra(f, "terraform {\n"+strings.Join(parts, "\n\n")+"\n}")
}

// addPinnedProviders joins required_providers entries with provider blocks.
func (im *importer) addPinnedProviders() {
	sort.SliceStable(im.pinned, func(i, j int) bool { return im.pinned[i].Name < im.pinned[j].Name })
	for _, pin := range im.pinned {
		found := false
		for i := range im.project.Providers {
			if im.project.Providers[i].Name == pin.Name {
				im.project.Providers[i].Source, im.project.Providers[i].Version = pin.Source, pin.Version
				found = true
				break
			}
		}
		if !found {
			im.project.Providers = append(im.project.Providers, pin)
		}
	}
}

// How faithfully-but-usefully a node is converted, best first.
const (
	withEdges = iota
	withoutEdges
	asRaw
)

func (im *importer) convertNodes(opts codegen.Options) error {
	level := map[*pending]int{}
	for {
		im.project.Nodes, im.project.Edges = nil, nil
		for _, p := range im.order {
			im.convert(p, level[p])
			im.project.Nodes = append(im.project.Nodes, p.node)
			im.project.Edges = append(im.project.Edges, p.edges...)
		}
		result, err := codegen.Generate(im.project, opts)
		var broken *codegen.NodeError
		if errors.As(err, &broken) {
			// Edges that contradict the schema cannot be generated, but the
			// original text always can.
			if p := im.byID(broken.NodeID); p != nil && level[p] < asRaw {
				level[p]++
				continue
			}
		}
		if err != nil {
			return fmt.Errorf("the configuration was read, but cannot be generated again: %w", err)
		}
		again, err := indexBlocks(result)
		if err != nil {
			return err
		}
		retry := false
		for _, p := range im.order {
			if canonicalBlock(p.block, p.file.src) == again[p.node.Address()] {
				continue
			}
			if level[p] == asRaw {
				im.note(p.file, p.block.TypeRange.Start.Line, "%s could not be reproduced exactly; compare it before exporting", p.node.Address())
				continue
			}
			level[p]++
			retry = true
		}
		if !retry {
			break
		}
	}
	for _, p := range im.order {
		p.file.kept = append(p.file.kept, p.keep...)
	}
	return nil
}

func (im *importer) convert(p *pending, level int) {
	n := &p.node
	n.Mode, n.Raw, n.Attributes, n.Blocks = graph.ModeForm, "", nil, nil
	p.edges, p.keep = nil, nil
	if level < asRaw && hasDynamic(p.block.Body) {
		level = asRaw // the form has no way to edit a dynamic block
	}
	im.dependsOn(p, level)

	if level == asRaw {
		n.Mode = graph.ModeRaw
		n.Raw = p.rawBody()
		if strings.TrimSpace(n.Raw) == "" {
			n.Mode, n.Raw = graph.ModeForm, ""
		}
		return
	}
	for _, a := range sortedAttributes(p.block.Body) {
		if p.isMeta(a.Name) {
			continue
		}
		if level == withEdges {
			if edges := im.edgesFor(p, a); len(edges) > 0 {
				p.edges = append(p.edges, edges...)
				continue
			}
		}
		if n.Attributes == nil {
			n.Attributes = map[string]graph.Value{}
		}
		v := p.file.value(a.Expr)
		n.Attributes[a.Name] = v
		if v.Kind == graph.ValueExpression {
			p.keep = append(p.keep, exprSpan(a.Expr))
		}
	}
	n.Blocks = p.file.blocks(p.block.Body, func(b *hclsyntax.Block) bool { return b.Type == "lifecycle" && n.Meta.Lifecycle != nil }, &p.keep)
}

// dependsOn turns depends_on into edges if every entry is a node here.
func (im *importer) dependsOn(p *pending, level int) {
	a, ok := p.block.Body.Attributes["depends_on"]
	if !ok {
		return
	}
	list, ok := a.Expr.(*hclsyntax.TupleConsExpr)
	if !ok {
		return
	}
	var edges []graph.Edge
	for _, item := range list.Exprs {
		target, ok := im.nodes[p.file.exprText(item)]
		if !ok || target == p {
			return
		}
		edges = append(edges, graph.Edge{Source: p.node.ID, Target: target.node.ID, Kind: graph.EdgeDependsOn})
	}
	p.edges = append(p.edges, number(edges, p.node.ID+"-dep-")...)
}

func number(edges []graph.Edge, prefix string) []graph.Edge {
	for i := range edges {
		edges[i].ID = fmt.Sprintf("e-%s%d", prefix, i+1)
	}
	return edges
}

// isMeta reports whether an attribute is held somewhere other than Attributes.
func (p *pending) isMeta(name string) bool {
	switch name {
	case "count":
		return p.node.Meta.Count != nil
	case "for_each":
		return p.node.Meta.ForEach != nil
	case "provider":
		return p.node.Meta.Provider != ""
	case "source":
		return p.node.Kind == graph.KindModule && p.node.Source != ""
	case "version":
		return p.node.Kind == graph.KindModule && p.node.Version != ""
	case "depends_on":
		for _, e := range p.edges {
			if e.Kind == graph.EdgeDependsOn {
				return true
			}
		}
	}
	return false
}

func readMeta(p *pending) {
	n, attrs := &p.node, p.block.Body.Attributes
	if a, ok := attrs["count"]; ok {
		v := p.file.value(a.Expr)
		n.Meta.Count = &v
	}
	if a, ok := attrs["for_each"]; ok {
		v := p.file.value(a.Expr)
		n.Meta.ForEach = &v
	}
	if a, ok := attrs["provider"]; ok && n.Kind != graph.KindModule {
		n.Meta.Provider = p.file.exprText(a.Expr)
	}
	if a, ok := attrs["source"]; ok && n.Kind == graph.KindModule {
		n.Source, _ = stringLiteral(a.Expr)
	}
	if a, ok := attrs["version"]; ok && n.Kind == graph.KindModule {
		n.Version, _ = stringLiteral(a.Expr)
	}
	var found []*hclsyntax.Block
	for _, b := range p.block.Body.Blocks {
		if b.Type == "lifecycle" {
			found = append(found, b)
		}
	}
	if len(found) == 1 {
		n.Meta.Lifecycle = p.file.lifecycle(found[0])
	}
}

// rawBody is the block's body as written, less what the graph holds itself.
func (p *pending) rawBody() string {
	var cut []span
	for _, a := range p.block.Body.Attributes {
		if p.isMeta(a.Name) {
			cut = append(cut, p.file.wholeLines(attributeSpan(a)))
		}
	}
	for _, b := range p.block.Body.Blocks {
		if b.Type == "lifecycle" && p.node.Meta.Lifecycle != nil {
			cut = append(cut, p.file.wholeLines(blockSpan(b)))
		}
	}
	sort.Slice(cut, func(i, j int) bool { return cut[i].from < cut[j].from })

	at, end := p.block.OpenBraceRange.End.Byte, p.block.CloseBraceRange.Start.Byte
	var b strings.Builder
	for _, c := range append(cut, span{end, end}) {
		c.from, c.to = max(c.from, at), min(max(c.to, at), end)
		if c.from > at {
			b.WriteString(p.file.text(span{at, c.from}))
			p.keep = append(p.keep, span{at, c.from})
		}
		at = c.to
	}
	return dedent(b.String())
}

var (
	ident = `[A-Za-z_][A-Za-z0-9_-]*`
	// A reference to one attribute of a node, with an optional instance.
	edgeRE = regexp.MustCompile(`^((?:data\.)?` + ident + `\.` + ident + `)(?:\[([^\[\]]+)\])?\.(` + ident + `)$`)
	// Every instance of a node that uses for_each.
	valuesRE = regexp.MustCompile(`^values\(((?:data\.)?` + ident + `\.` + ident + `)\)\[\*\]\.(` + ident + `)$`)
)

// edgesFor returns the edges an argument amounts to, or none if it has to stay
// a value.
func (im *importer) edgesFor(p *pending, a *hclsyntax.Attribute) []graph.Edge {
	items := []hclsyntax.Expression{a.Expr}
	if list, ok := a.Expr.(*hclsyntax.TupleConsExpr); ok {
		if len(list.Exprs) < 2 {
			return nil // one edge would be written without the brackets
		}
		items = list.Exprs
	}
	var out []graph.Edge
	seen := map[string]bool{}
	for _, item := range items {
		text := p.file.exprText(item)
		var addr, instance, attr string
		if m := edgeRE.FindStringSubmatch(text); m != nil {
			addr, instance, attr = m[1], m[2], m[3]
		} else if m := valuesRE.FindStringSubmatch(text); m != nil {
			addr, instance, attr = m[1], graph.AllInstances, m[2]
		} else {
			return nil
		}
		target, ok := im.nodes[addr]
		if !ok || target == p || seen[text] {
			return nil
		}
		if (target.node.Repetition() != graph.RepeatNone) != (instance != "") {
			return nil
		}
		seen[text] = true
		out = append(out, graph.Edge{Source: p.node.ID, Target: target.node.ID, Kind: graph.EdgeAttribute,
			SourceAttr: a.Name, TargetAttr: attr, TargetInstance: instance})
	}
	return number(out, p.node.ID+"-"+a.Name+"-")
}

// reportComments mentions every comment that did not end up in the project.
func (im *importer) reportComments() {
	for _, f := range im.files {
		for _, c := range f.comments {
			if c.text == codegen.DefaultHeader || f.isKept(c.span) {
				continue
			}
			im.note(f, c.line, "comment not kept: %s", shorten(c.text))
		}
	}
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

// layout places nodes in columns, dependencies to the left of what uses them.
func layout(p *graph.Project) {
	deps := map[string][]string{}
	for _, e := range p.Edges {
		deps[e.Source] = append(deps[e.Source], e.Target)
	}
	for _, d := range codegen.References(p) {
		deps[d.Source] = append(deps[d.Source], d.Target)
	}
	depth := map[string]int{}
	var measure func(id string) int
	measure = func(id string) int {
		if d, ok := depth[id]; ok {
			return d
		}
		depth[id] = 0 // stops here if there is a cycle
		d := 0
		for _, dep := range deps[id] {
			d = max(d, measure(dep)+1)
		}
		depth[id] = d
		return d
	}
	// Each file gets a band of its own, as with Tidy on the canvas.
	bands := []string{""}
	for _, g := range p.Groups {
		bands = append(bands, g.ID)
	}
	top := 0
	for _, band := range bands {
		rows, deepest := map[int]int{}, 0
		for i := range p.Nodes {
			if p.Nodes[i].GroupID != band {
				continue
			}
			column := measure(p.Nodes[i].ID)
			p.Nodes[i].Position = graph.Position{X: float64(column * 320), Y: float64(top + rows[column]*100)}
			rows[column]++
			deepest = max(deepest, rows[column])
		}
		if deepest > 0 {
			top += deepest*100 + 60
		}
	}
}
