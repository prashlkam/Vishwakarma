package schema

import (
	"fmt"
	"sort"
	"strings"

	goversion "github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// Validate checks every node against its provider's schema: that its type and
// arguments exist, that required ones are set, that literals have the right
// type, and that blocks appear as often as allowed. It reports every problem it
// finds rather than stopping at the first.
//
// It only reports what terraform would certainly reject. Values that are not
// literals are not evaluated, raw nodes are checked for their type alone, and
// nodes whose provider schema is not loaded are skipped.
func (s ProjectSchemas) Validate(p *graph.Project) graph.ValidationErrors {
	c := &checker{}
	byEdge := map[string]map[string]bool{} // node -> attributes set by edges
	for _, e := range p.Edges {
		if e.Kind != graph.EdgeAttribute {
			continue
		}
		if byEdge[e.Source] == nil {
			byEdge[e.Source] = map[string]bool{}
		}
		byEdge[e.Source][e.SourceAttr] = true
	}

	// These belong to no node, so the message has to say what is meant.
	for _, o := range p.Outputs {
		if !o.Value.IsSet() {
			c.report("", "output %q has no value", o.Name)
		}
	}
	for _, l := range p.Locals {
		if !l.Value.IsSet() {
			c.report("", "local %q has no value", l.Name)
		}
	}

	for _, n := range p.Nodes {
		c.node = n.ID
		c.providerConfig(p, n)
		if n.Kind == graph.KindModule {
			c.module(s, n, byEdge[n.ID])
			continue
		}
		ps, ok := s.Providers[ProviderLocalName(n)]
		if !ok {
			continue
		}
		c.provider = ps.Source + " " + ps.Version
		block, ok := ps.BlockFor(n.Kind, n.Type)
		if !ok {
			what := "resource"
			if n.Kind == graph.KindData {
				what = "data source"
			}
			c.report("type", "there is no %s %q in %s", what, n.Type, c.provider)
			continue
		}
		if n.Mode == graph.ModeRaw {
			continue
		}
		c.body(scope{owner: n.Type, topLevel: true}, block, n.Attributes, n.Blocks, byEdge[n.ID])
	}

	for _, e := range p.Edges {
		if e.Kind == graph.EdgeAttribute {
			c.edgeTarget(s, p, e)
		}
	}
	return c.errs
}

type checker struct {
	errs graph.ValidationErrors
	node string
	// provider names the provider or module whose schema is applied.
	provider string
}

func (c *checker) report(field, format string, args ...any) {
	c.errs = append(c.errs, graph.ValidationError{NodeID: c.node, Field: field, Message: fmt.Sprintf(format, args...)})
}

// scope is where in a node a body sits.
type scope struct {
	path     string // field prefix, e.g. "ingress[0]."
	owner    string // how messages name it, e.g. "aws_vpc" or "ingress[0]"
	topLevel bool
	// module is set for a module's arguments, which are its variables: they
	// can be null, and are never written as blocks.
	module bool
}

// Terraform defines these itself on every resource and data source, so they are
// not in any provider's schema.
var (
	metaArguments = map[string]bool{"count": true, "for_each": true, "provider": true, "depends_on": true}
	metaBlocks    = map[string]bool{"lifecycle": true, "connection": true, "provisioner": true}
)

// providerConfig checks that the provider configuration a node picks exists.
func (c *checker) providerConfig(p *graph.Project, n graph.Node) {
	if n.Meta.Provider == "" {
		return
	}
	if n.Kind == graph.KindModule {
		c.report("provider", "a module takes its provider configurations from %q, such as { aws = %s }", ProvidersArgument, n.Meta.Provider)
		return
	}
	name, alias, ok := strings.Cut(n.Meta.Provider, ".")
	if !ok {
		return // terraform supplies an empty configuration if there is none
	}
	for _, pc := range p.Providers {
		if pc.Name == name && pc.Alias == alias {
			return
		}
	}
	for _, x := range p.Extras {
		if strings.Contains(x.HCL, "configuration_aliases") {
			return // this project is itself a module, and is handed some
		}
	}
	c.report("provider", "there is no configuration of provider %q with the alias %q", name, alias)
}

// module checks a module's version and its arguments.
func (c *checker) module(s ProjectSchemas, n graph.Node, fromEdges map[string]bool) {
	if n.Version != "" {
		if !IsRegistryModule(n.Source) {
			c.report("version", "only modules from a registry have versions, and %q is not a registry address", n.Source)
		} else if _, err := goversion.NewConstraint(n.Version); err != nil {
			c.report("version", "%q is not a version constraint", n.Version)
		}
		if n.Attributes["version"].IsSet() {
			c.report("version", "the version is set twice")
		}
	}
	m, ok := s.Module(n)
	if !ok || n.Mode == graph.ModeRaw {
		return
	}
	c.provider = m.String()
	c.body(scope{owner: n.Address(), topLevel: true, module: true}, m.Inputs, n.Attributes, n.Blocks, fromEdges)
}

func (c *checker) body(at scope, schema *Block, attrs map[string]graph.Value, blocks map[string][]graph.Block, fromEdges map[string]bool) {
	if schema == nil {
		return
	}
	for _, name := range sortedNames(attrs) {
		v := attrs[name]
		if !v.IsSet() {
			continue
		}
		a, ok := schema.AttributeByName(name)
		if !ok {
			c.unknownArgument(at, schema, name)
			continue
		}
		c.attribute(at, a, v)
	}
	for _, name := range sortedNames(fromEdges) {
		a, ok := schema.AttributeByName(name)
		if !ok {
			c.unknownArgument(at, schema, name)
		} else if a.ReadOnly() {
			c.readOnly(at, name)
		}
	}

	dynamic := map[string]bool{}
	for _, name := range sortedNames(blocks) {
		if name == "dynamic" {
			for _, b := range blocks[name] {
				if len(b.Labels) == 1 {
					dynamic[b.Labels[0]] = true
					c.dynamic(at, schema, b)
				}
			}
			continue
		}
		c.blocks(at, schema, name, blocks[name])
	}

	for _, a := range schema.Attributes {
		if !a.Required || fromEdges[a.Name] || len(blocks[a.Name]) > 0 || dynamic[a.Name] {
			continue
		}
		if v := attrs[a.Name]; !v.IsSet() || isNull(v) && !at.module {
			c.report(at.path+a.Name, "%s needs a value for %q", at.owner, a.Name)
		}
	}
	for _, bt := range schema.BlockTypes {
		// How many blocks a dynamic one produces is not known here.
		if n := len(blocks[bt.Name]); n < bt.MinItems && !dynamic[bt.Name] {
			c.report(at.path+bt.Name, "%s needs at least %d %q block(s), but has %d", at.owner, bt.MinItems, bt.Name, n)
		}
	}
}

func (c *checker) attribute(at scope, a Attribute, v graph.Value) {
	if a.ReadOnly() {
		c.readOnly(at, a.Name)
		return
	}
	c.literal(at.path+a.Name, v, attributeType(a))
}

// literal checks that a literal converts to the type wanted, by the same rules
// terraform applies: the string "3" is accepted for a number, for example.
func (c *checker) literal(field string, v graph.Value, want cty.Type) {
	if v.Kind != graph.ValueLiteral {
		return
	}
	got, err := v.CtyValue()
	if err == nil {
		_, err = convert.Convert(got, want)
	}
	if err != nil {
		c.report(field, "wrong type of value for %q: %v", field, err)
	}
}

func (c *checker) readOnly(at scope, name string) {
	c.report(at.path+name, "%q is set by the provider and cannot be assigned", at.path+name)
}

func (c *checker) unknownArgument(at scope, schema *Block, name string) {
	if at.topLevel && (metaArguments[name] || at.module && (name == "source" || name == "version")) {
		return
	}
	if _, ok := schema.BlockTypeByName(name); ok {
		c.report(at.path+name, "%q is a block in %s, not an argument", name, at.owner)
		return
	}
	c.report(at.path+name, "%s has no argument %q (%s)", at.owner, name, c.provider)
}

func (c *checker) blocks(at scope, schema *Block, name string, blocks []graph.Block) {
	if len(blocks) == 0 || at.topLevel && metaBlocks[name] {
		return
	}
	inner, max, ok := c.blockSchema(at, schema, name)
	if !ok {
		return
	}
	if max > 0 && len(blocks) > max {
		c.report(at.path+name, "%s allows at most %d %q block(s), but has %d", at.owner, max, name, len(blocks))
	}
	for i, b := range blocks {
		path := fmt.Sprintf("%s%s[%d]", at.path, name, i)
		c.body(scope{path: path + ".", owner: path}, inner, b.Attributes, b.Blocks, nil)
	}
}

// dynamic checks a `dynamic "name" { content { ... } }` block as the block it
// generates.
func (c *checker) dynamic(at scope, schema *Block, b graph.Block) {
	name := b.Labels[0]
	inner, _, ok := c.blockSchema(at, schema, name)
	if !ok {
		return
	}
	for _, content := range b.Blocks["content"] {
		path := at.path + "dynamic." + name
		c.body(scope{path: path + ".", owner: path}, inner, content.Attributes, content.Blocks, nil)
	}
}

// blockSchema finds what a block may contain and how often it may appear, zero
// meaning any number of times. It reports the block if it does not exist.
func (c *checker) blockSchema(at scope, schema *Block, name string) (inner *Block, max int, ok bool) {
	if bt, ok := schema.BlockTypeByName(name); ok {
		max = bt.MaxItems
		if bt.NestingMode == NestingSingle || bt.NestingMode == NestingGroup {
			max = 1
		}
		return bt.Block, max, true
	}
	a, ok := schema.AttributeByName(name)
	if !ok {
		c.report(at.path+name, "%s has no block %q (%s)", at.owner, name, c.provider)
		return nil, 0, false
	}
	if a.ReadOnly() {
		c.readOnly(at, name)
		return nil, 0, false
	}
	if at.module {
		c.report(at.path+name, "%q is an argument of %s, not a block", name, at.owner)
		return nil, 0, false
	}
	// Terraform accepts block syntax for arguments that are lists of objects,
	// such as a security group's ingress. Anything left out becomes null.
	if t := a.Type; t != nil && (t.Kind == TypeList || t.Kind == TypeSet) && t.ElementType != nil && t.ElementType.Kind == TypeObject {
		return objectAsBlock(t.ElementType), 0, true
	}
	c.report(at.path+name, "%q is an argument of %s, not a block", name, at.owner)
	return nil, 0, false
}

func objectAsBlock(t *Type) *Block {
	b := &Block{}
	for name, at := range t.AttributeTypes {
		b.Attributes = append(b.Attributes, Attribute{Name: name, Type: at, Optional: true})
	}
	return b
}

// edgeTarget checks that the attribute an edge reads exists. The problem is
// reported on the node that ends up with the bad reference.
func (c *checker) edgeTarget(s ProjectSchemas, p *graph.Project, e graph.Edge) {
	target, ok := p.NodeByID(e.Target)
	if !ok {
		return
	}
	ps, isProvider := s.Providers[ProviderLocalName(*target)]
	module, isModule := s.Module(*target)
	if !isProvider && !isModule {
		return
	}
	var block *Block
	if isProvider {
		if block, ok = ps.BlockFor(target.Kind, target.Type); !ok || block == nil {
			return // the target itself has been reported
		}
	}
	name := e.TargetAttr
	if i := strings.IndexAny(name, ".["); i >= 0 {
		name = name[:i]
	}
	if !hclsyntax.ValidIdentifier(name) {
		return // codegen reports the syntax error
	}
	if isModule {
		if _, ok := module.Output(name); !ok {
			c.errs = append(c.errs, graph.ValidationError{NodeID: e.Source, EdgeID: e.ID, Field: e.SourceAttr,
				Message: fmt.Sprintf("%q refers to %s.%s, but the module has no output %q (%s)", e.SourceAttr, target.Address(), e.TargetAttr, name, module)})
		}
		return
	}
	_, isAttr := block.AttributeByName(name)
	_, isBlock := block.BlockTypeByName(name)
	if !isAttr && !isBlock {
		c.errs = append(c.errs, graph.ValidationError{NodeID: e.Source, EdgeID: e.ID, Field: e.SourceAttr,
			Message: fmt.Sprintf("%q refers to %s.%s, but %s has no attribute %q (%s %s)",
				e.SourceAttr, target.Address(), e.TargetAttr, target.Type, name, ps.Source, ps.Version)})
	}
}

func isNull(v graph.Value) bool {
	return v.Kind == graph.ValueLiteral && strings.TrimSpace(string(v.Literal)) == "null"
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func attributeType(a Attribute) cty.Type {
	if a.NestedType == nil {
		return ctyType(a.Type)
	}
	attrs := map[string]cty.Type{}
	var optional []string
	for _, na := range a.NestedType.Attributes {
		attrs[na.Name] = attributeType(na)
		if !na.Required {
			optional = append(optional, na.Name)
		}
	}
	object := cty.ObjectWithOptionalAttrs(attrs, optional)
	switch a.NestedType.NestingMode {
	case NestingList:
		return cty.List(object)
	case NestingSet:
		return cty.Set(object)
	case NestingMap:
		return cty.Map(object)
	default:
		return object
	}
}

// ctyType converts to terraform's own type representation. Anything the schema
// leaves open accepts any value.
func ctyType(t *Type) cty.Type {
	if t == nil {
		return cty.DynamicPseudoType
	}
	switch t.Kind {
	case TypeString:
		return cty.String
	case TypeNumber:
		return cty.Number
	case TypeBool:
		return cty.Bool
	case TypeList:
		return cty.List(ctyType(t.ElementType))
	case TypeSet:
		return cty.Set(ctyType(t.ElementType))
	case TypeMap:
		return cty.Map(ctyType(t.ElementType))
	case TypeObject:
		attrs := map[string]cty.Type{}
		for name, at := range t.AttributeTypes {
			attrs[name] = ctyType(at)
		}
		return cty.ObjectWithOptionalAttrs(attrs, t.OptionalAttributes)
	case TypeTuple:
		elems := make([]cty.Type, len(t.TupleTypes))
		for i, et := range t.TupleTypes {
			elems[i] = ctyType(et)
		}
		return cty.Tuple(elems)
	default:
		return cty.DynamicPseudoType
	}
}
