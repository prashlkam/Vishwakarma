package codegen

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// exprTokens parses an HCL expression and returns its tokens, ready to splice
// into a body with SetAttributeRaw.
//
// Parsing rather than lexing by hand means a malformed expression is caught
// here, with a real diagnostic, instead of producing a file that only fails
// later under `terraform validate`.
func exprTokens(src string) (hclwrite.Tokens, error) {
	const probe = "__vishwakarma_expr"
	f, diags := hclwrite.ParseConfig([]byte(probe+" = "+src+"\n"), "expression.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("parsing expression %q: %s", src, diags.Error())
	}
	attr := f.Body().GetAttribute(probe)
	if attr == nil {
		return nil, fmt.Errorf("parsing expression %q: not a single expression", src)
	}
	return attr.Expr().BuildTokens(nil), nil
}

// traversalTokens renders an address such as ["aws_vpc", "main", "id"] as
// unquoted HCL. Index steps like "main[0]" are supported because the parts are
// joined and re-parsed rather than assembled as bare identifiers.
func traversalTokens(parts []string) (hclwrite.Tokens, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty traversal")
	}
	return exprTokens(strings.Join(parts, "."))
}

// setAttribute writes one attribute onto a body according to the Value union.
// This function is where the literal/reference distinction becomes real output:
// a literal is quoted, a reference is not.
func setAttribute(body *hclwrite.Body, name string, v graph.Value) error {
	switch v.Kind {
	case "", graph.ValueUnset:
		return nil

	case graph.ValueLiteral:
		cv, err := v.CtyValue()
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		body.SetAttributeValue(name, cv)
		return nil

	case graph.ValueReference:
		toks, err := traversalTokens(v.Traversal)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		body.SetAttributeRaw(name, toks)
		return nil

	case graph.ValueVariable:
		toks, err := traversalTokens([]string{"var", v.Variable})
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		body.SetAttributeRaw(name, toks)
		return nil

	case graph.ValueExpression:
		toks, err := exprTokens(v.Expression)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		body.SetAttributeRaw(name, toks)
		return nil

	default:
		return fmt.Errorf("attribute %q: unknown value kind %q", name, v.Kind)
	}
}

// setAddressList writes an attribute whose value is a list of bare addresses,
// as used by depends_on, ignore_changes, and replace_triggered_by. These are
// unquoted references, not strings.
func setAddressList(body *hclwrite.Body, name string, addrs []string) error {
	if len(addrs) == 0 {
		return nil
	}
	toks, err := exprTokens("[" + strings.Join(addrs, ", ") + "]")
	if err != nil {
		return fmt.Errorf("attribute %q: %w", name, err)
	}
	body.SetAttributeRaw(name, toks)
	return nil
}
