package codegen

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// nodeReferences returns the candidate addresses a node refers to anywhere in
// its configuration. attrs are the node's attributes with edges merged in.
//
// Anything missed here is a dependency the ordering does not know about, which
// puts a block above the one it depends on.
func nodeReferences(n graph.Node, attrs map[string]graph.Value) []string {
	var out []string
	if n.Meta.Count != nil {
		out = append(out, referencedAddresses(*n.Meta.Count)...)
	}
	if n.Meta.ForEach != nil {
		out = append(out, referencedAddresses(*n.Meta.ForEach)...)
	}
	if n.Meta.Lifecycle != nil {
		for _, src := range n.Meta.Lifecycle.ReplaceTriggeredBy {
			out = append(out, expressionAddresses(src)...)
		}
	}
	if n.Mode == graph.ModeRaw {
		// Form attributes and blocks are not emitted for a raw node.
		return append(out, rawAddresses(n.Raw)...)
	}
	for _, v := range attrs {
		out = append(out, referencedAddresses(v)...)
	}
	return append(out, blockAddresses(n.Blocks)...)
}

// blockAddresses collects references from nested blocks at every depth.
func blockAddresses(blocks map[string][]graph.Block) []string {
	var out []string
	for _, bs := range blocks {
		for _, b := range bs {
			for _, v := range b.Attributes {
				out = append(out, referencedAddresses(v)...)
			}
			out = append(out, blockAddresses(b.Blocks)...)
		}
	}
	return out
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
		// Joined and parsed, as emission does, because a part may carry an
		// index: ["aws_subnet", "public[0]", "id"].
		return expressionAddresses(strings.Join(v.Traversal, "."))
	case graph.ValueExpression:
		return expressionAddresses(v.Expression)
	default:
		return nil
	}
}

func expressionAddresses(src string) []string {
	expr, diags := hclsyntax.ParseExpression([]byte(src), "expression.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return nil
	}
	return traversalAddresses(expr.Variables())
}

// rawAddresses collects references from a hand-written body.
func rawAddresses(raw string) []string {
	f, diags := hclsyntax.ParseConfig([]byte(raw), "raw.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return nil
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	return bodyAddresses(body)
}

func bodyAddresses(body *hclsyntax.Body) []string {
	var out []string
	for _, attr := range body.Attributes {
		out = append(out, traversalAddresses(attr.Expr.Variables())...)
	}
	for _, block := range body.Blocks {
		out = append(out, bodyAddresses(block.Body)...)
	}
	return out
}

func traversalAddresses(ts []hcl.Traversal) []string {
	var out []string
	for _, t := range ts {
		out = append(out, addressesFromParts(traversalParts(t))...)
	}
	return out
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
	return out
}
