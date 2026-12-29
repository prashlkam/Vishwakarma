package schema

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/zclconf/go-cty/cty"
)

// ModuleSchema is what a module accepts and returns, read from its source. An
// input and an output often share a name, such as vpc_id, so they are kept
// apart.
type ModuleSchema struct {
	Source string `json:"source"`
	// Version is the exact version for a module from a registry, and empty for
	// any other source.
	Version string `json:"version,omitempty"`
	// Inputs are the module's variables.
	Inputs *Block `json:"inputs"`
	// Outputs are what edges can refer to. Terraform does not declare their
	// types, so Type is only set where the module's source makes it plain.
	Outputs []Attribute `json:"outputs,omitempty"`
}

// ProvidersArgument is the meta-argument handing provider configurations to a
// module. It is offered along with the inputs; no variable can have its name.
const ProvidersArgument = "providers"

// String names the module in messages.
func (m *ModuleSchema) String() string { return strings.TrimSpace(m.Source + " " + m.Version) }

// Settable returns the module's arguments in the order they are written.
func (m *ModuleSchema) Settable() []Attribute {
	// Nothing is reserved: a variable called id is an ordinary argument.
	inputs := m.Inputs.settable(func(a Attribute) bool { return a.Name == ProvidersArgument })
	if a, ok := m.Inputs.AttributeByName(ProvidersArgument); ok {
		return append([]Attribute{a}, inputs...)
	}
	return inputs
}

// Output looks up an output.
func (m *ModuleSchema) Output(name string) (Attribute, bool) {
	return (&Block{Attributes: m.Outputs}).AttributeByName(name)
}

// IsLocalModule reports whether a module source is a path relative to the
// configuration using it.
func IsLocalModule(source string) bool {
	return strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
}

var (
	moduleHostRE   = regexp.MustCompile(`^(?:[0-9A-Za-z-]+\.)+[0-9A-Za-z-]+(?::\d+)?$|^localhost(?::\d+)?$`)
	moduleNameRE   = regexp.MustCompile(`^[0-9A-Za-z](?:[0-9A-Za-z_-]{0,62}[0-9A-Za-z])?$`)
	moduleSystemRE = regexp.MustCompile(`^[0-9a-z]{1,64}$`)
)

// IsRegistryModule reports whether a module source is a registry address,
// [host/]namespace/name/system. Only those have versions.
func IsRegistryModule(source string) bool {
	address, _, _ := strings.Cut(source, "//")
	parts := strings.Split(address, "/")
	if len(parts) == 4 {
		// Terraform reads these two as repositories.
		if h := parts[0]; !moduleHostRE.MatchString(h) || h == "github.com" || h == "bitbucket.org" {
			return false
		}
		parts = parts[1:]
	}
	return len(parts) == 3 && moduleNameRE.MatchString(parts[0]) && moduleNameRE.MatchString(parts[1]) && moduleSystemRE.MatchString(parts[2])
}

// ReadModule reads the variables and outputs a directory of Terraform files
// declares. It needs neither terraform nor the module's providers.
func ReadModule(dir string) (*ModuleSchema, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m := &ModuleSchema{Inputs: &Block{Attributes: []Attribute{{
		Name: ProvidersArgument, Optional: true, Type: &Type{Kind: TypeDynamic},
		Description: "Provider configurations for the module to use, such as { aws = aws.west }.",
	}}}}
	parser := hclparse.NewParser()
	found := false
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		var file *hcl.File
		var diags hcl.Diagnostics
		switch {
		case strings.HasSuffix(name, ".tf"):
			file, diags = parser.ParseHCLFile(filepath.Join(dir, name))
		case strings.HasSuffix(name, ".tf.json"):
			file, diags = parser.ParseJSONFile(filepath.Join(dir, name))
		default:
			continue
		}
		found = true
		if diags.HasErrors() {
			return nil, fmt.Errorf("reading module: %w", diags)
		}
		m.readFile(file)
	}
	if !found {
		return nil, fmt.Errorf("there are no Terraform files in %s", dir)
	}
	sort.Slice(m.Outputs, func(i, j int) bool { return m.Outputs[i].Name < m.Outputs[j].Name })
	sort.Slice(m.Inputs.Attributes, func(i, j int) bool { return m.Inputs.Attributes[i].Name < m.Inputs.Attributes[j].Name })
	return m, nil
}

func (m *ModuleSchema) readFile(f *hcl.File) {
	// Anything else in the file is terraform's business.
	content, _, _ := f.Body.PartialContent(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "variable", LabelNames: []string{"name"}}, {Type: "output", LabelNames: []string{"name"}},
	}})
	for _, b := range content.Blocks {
		inner, _, _ := b.Body.PartialContent(&hcl.BodySchema{Attributes: []hcl.AttributeSchema{
			{Name: "type"}, {Name: "default"}, {Name: "description"}, {Name: "sensitive"}, {Name: "deprecated"}, {Name: "value"},
		}})
		a := Attribute{Name: b.Labels[0]}
		if x, ok := inner.Attributes["description"]; ok {
			a.Description = constantString(x.Expr)
		}
		if x, ok := inner.Attributes["sensitive"]; ok {
			v, diags := x.Expr.Value(nil)
			a.Sensitive = !diags.HasErrors() && v.RawEquals(cty.True)
		}
		_, a.Deprecated = inner.Attributes["deprecated"]
		if b.Type == "output" {
			a.Computed = true
			if x, ok := inner.Attributes["value"]; ok {
				a.Type = shapeOf(x.Expr)
			}
			m.Outputs = append(m.Outputs, a)
			continue
		}
		_, a.Optional = inner.Attributes["default"]
		a.Required = !a.Optional
		a.Type = &Type{Kind: TypeDynamic}
		if x, ok := inner.Attributes["type"]; ok {
			if t, _, diags := typeexpr.TypeConstraintWithDefaults(x.Expr); !diags.HasErrors() {
				a.Type = fromCty(t)
			}
		}
		m.Inputs.Attributes = append(m.Inputs.Attributes, a)
	}
}

func constantString(e hcl.Expression) string {
	v, diags := e.Value(nil)
	if diags.HasErrors() || v.IsNull() || !v.IsKnown() || v.Type() != cty.String {
		return ""
	}
	return v.AsString()
}

// fromCty converts terraform's own type representation.
func fromCty(t cty.Type) *Type {
	switch {
	case t == cty.String:
		return &Type{Kind: TypeString}
	case t == cty.Number:
		return &Type{Kind: TypeNumber}
	case t == cty.Bool:
		return &Type{Kind: TypeBool}
	case t.IsListType():
		return &Type{Kind: TypeList, ElementType: fromCty(t.ElementType())}
	case t.IsSetType():
		return &Type{Kind: TypeSet, ElementType: fromCty(t.ElementType())}
	case t.IsMapType():
		return &Type{Kind: TypeMap, ElementType: fromCty(t.ElementType())}
	case t.IsObjectType():
		out := &Type{Kind: TypeObject, AttributeTypes: map[string]*Type{}}
		for name, at := range t.AttributeTypes() {
			out.AttributeTypes[name] = fromCty(at)
		}
		for name := range t.OptionalAttributes() {
			out.OptionalAttributes = append(out.OptionalAttributes, name)
		}
		sort.Strings(out.OptionalAttributes)
		return out
	case t.IsTupleType():
		out := &Type{Kind: TypeTuple}
		for _, et := range t.TupleElementTypes() {
			out.TupleTypes = append(out.TupleTypes, fromCty(et))
		}
		return out
	default:
		return &Type{Kind: TypeDynamic}
	}
}

// listFunctions are terraform functions that can only return a list or set.
var listFunctions = map[string]bool{
	"chunklist": true, "compact": true, "concat": true, "distinct": true, "flatten": true, "formatlist": true,
	"keys": true, "matchkeys": true, "range": true, "setintersection": true, "setproduct": true, "setsubtract": true,
	"setunion": true, "sort": true, "split": true, "tolist": true, "toset": true, "values": true,
}

// shapeOf says what an output's value has to be, or nil if only evaluating it
// would tell. Being wrong would turn away a valid connection, so it only
// answers where the syntax alone decides.
func shapeOf(e hcl.Expression) *Type {
	list := &Type{Kind: TypeList, ElementType: &Type{Kind: TypeDynamic}}
	switch e := e.(type) {
	case *hclsyntax.SplatExpr, *hclsyntax.TupleConsExpr:
		return list
	case *hclsyntax.ForExpr:
		if e.KeyExpr == nil {
			return list
		}
	case *hclsyntax.FunctionCallExpr:
		if listFunctions[e.Name] {
			return list
		}
	case *hclsyntax.ParenthesesExpr:
		return shapeOf(e.Expression)
	case *hclsyntax.ConditionalExpr:
		if a, b := shapeOf(e.TrueResult), shapeOf(e.FalseResult); a != nil && b != nil && a.Kind == b.Kind {
			return a
		}
	case *hclsyntax.TemplateExpr:
		return &Type{Kind: TypeString}
	case *hclsyntax.ScopeTraversalExpr:
		// The id of a resource is a string in every provider.
		if last, ok := e.Traversal[len(e.Traversal)-1].(hcl.TraverseAttr); ok && last.Name == "id" && isResource(e.Traversal) {
			return &Type{Kind: TypeString}
		}
	}
	return nil
}

// isResource reports whether a traversal is exactly one attribute of a
// resource or data source, optionally of one instance.
func isResource(t hcl.Traversal) bool {
	switch t.RootName() {
	case "var", "local", "module", "each", "count", "path", "terraform", "self":
		return false
	}
	names := 0
	for _, step := range t {
		if _, ok := step.(hcl.TraverseIndex); !ok {
			names++
		}
	}
	if t.RootName() == "data" {
		return names == 4
	}
	return names == 3
}

// moduleKey identifies the module a node uses.
func moduleKey(n graph.Node) string { return n.Source + "\n" + n.Version }
