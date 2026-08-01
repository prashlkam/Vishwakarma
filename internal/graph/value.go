package graph

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// ValueKind discriminates the Value union. It decides how codegen emits the
// attribute, which is the difference between `vpc_id = aws_vpc.main.id` and
// `vpc_id = "aws_vpc.main.id"` — the latter is valid HCL but completely wrong.
type ValueKind string

const (
	// ValueUnset omits the attribute entirely. Distinct from a null literal.
	ValueUnset ValueKind = "unset"
	// ValueLiteral is a constant: string, number, bool, list, object, null.
	ValueLiteral ValueKind = "literal"
	// ValueReference is a traversal onto another address, e.g. aws_vpc.main.id.
	ValueReference ValueKind = "reference"
	// ValueVariable is shorthand for a reference rooted at var.
	ValueVariable ValueKind = "variable"
	// ValueExpression is arbitrary HCL emitted verbatim (functions, conditionals,
	// for-expressions). The escape hatch at attribute granularity.
	ValueExpression ValueKind = "expression"
)

// Value is a tagged union describing a single attribute's right-hand side.
//
// The zero Value is unset, so a missing attribute in JSON naturally means
// "don't emit this".
type Value struct {
	Kind ValueKind

	// Literal holds the raw JSON for ValueLiteral. Keeping it as RawMessage
	// rather than `any` lets cty infer the type directly from the JSON encoding
	// instead of us re-deriving it from Go's float64/map[string]any soup.
	Literal json.RawMessage

	// Traversal holds the address parts for ValueReference, e.g.
	// ["aws_vpc", "main", "id"].
	Traversal []string

	// Variable holds the variable name for ValueVariable.
	Variable string

	// Expression holds verbatim HCL source for ValueExpression.
	Expression string
}

// valueJSON is the wire form. The union is encoded as a tagged object so that
// adding a kind later doesn't change how existing kinds serialize.
type valueJSON struct {
	Kind      ValueKind       `json:"kind"`
	Value     json.RawMessage `json:"value,omitempty"`
	Traversal []string        `json:"traversal,omitempty"`
	Name      string          `json:"name,omitempty"`
	Expr      string          `json:"expr,omitempty"`
}

func (v Value) MarshalJSON() ([]byte, error) {
	out := valueJSON{Kind: v.Kind}
	switch v.Kind {
	case "", ValueUnset:
		out.Kind = ValueUnset
	case ValueLiteral:
		out.Value = v.Literal
	case ValueReference:
		out.Traversal = v.Traversal
	case ValueVariable:
		out.Name = v.Variable
	case ValueExpression:
		out.Expr = v.Expression
	default:
		return nil, fmt.Errorf("graph: unknown value kind %q", v.Kind)
	}
	return json.Marshal(out)
}

func (v *Value) UnmarshalJSON(data []byte) error {
	var in valueJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*v = Value{Kind: in.Kind}
	switch in.Kind {
	case "", ValueUnset:
		v.Kind = ValueUnset
	case ValueLiteral:
		if len(in.Value) == 0 {
			return fmt.Errorf("graph: literal value missing %q field", "value")
		}
		v.Literal = in.Value
	case ValueReference:
		if len(in.Traversal) == 0 {
			return fmt.Errorf("graph: reference value has empty traversal")
		}
		v.Traversal = in.Traversal
	case ValueVariable:
		if in.Name == "" {
			return fmt.Errorf("graph: variable value has empty name")
		}
		v.Variable = in.Name
	case ValueExpression:
		if in.Expr == "" {
			return fmt.Errorf("graph: expression value has empty expr")
		}
		v.Expression = in.Expr
	default:
		return fmt.Errorf("graph: unknown value kind %q", in.Kind)
	}
	return nil
}

// IsSet reports whether the value should be emitted at all.
func (v Value) IsSet() bool {
	return v.Kind != "" && v.Kind != ValueUnset
}

// CtyValue decodes a literal into a cty.Value, inferring the type from the JSON
// encoding. Only valid for ValueLiteral.
func (v Value) CtyValue() (cty.Value, error) {
	if v.Kind != ValueLiteral {
		return cty.NilVal, fmt.Errorf("graph: CtyValue on %s value", v.Kind)
	}
	ty, err := ctyjson.ImpliedType(v.Literal)
	if err != nil {
		return cty.NilVal, fmt.Errorf("graph: inferring type of literal: %w", err)
	}
	cv, err := ctyjson.Unmarshal(v.Literal, ty)
	if err != nil {
		return cty.NilVal, fmt.Errorf("graph: decoding literal: %w", err)
	}
	return cv, nil
}

// Constructors. These exist mainly so fixtures and tests read cleanly.

// Str builds a string literal.
func Str(s string) Value { return mustLiteral(s) }

// Num builds a number literal.
func Num[T ~int | ~int64 | ~float64](n T) Value { return mustLiteral(n) }

// Bool builds a boolean literal.
func Bool(b bool) Value { return mustLiteral(b) }

// Literal builds a literal from any JSON-encodable Go value, including slices
// and maps for list/object attributes.
func Literal(v any) Value { return mustLiteral(v) }

func mustLiteral(v any) Value {
	raw, err := json.Marshal(v)
	if err != nil {
		// Only reachable with non-encodable types (channels, funcs), which is a
		// programming error at the call site rather than bad user input.
		panic(fmt.Sprintf("graph: literal not JSON-encodable: %v", err))
	}
	return Value{Kind: ValueLiteral, Literal: raw}
}

// Ref builds a reference to an address, e.g. Ref("aws_vpc", "main", "id").
func Ref(parts ...string) Value {
	return Value{Kind: ValueReference, Traversal: parts}
}

// RefAddr builds a reference from a dotted address, e.g. "aws_vpc.main.id".
func RefAddr(addr string) Value {
	return Value{Kind: ValueReference, Traversal: strings.Split(addr, ".")}
}

// Var builds a var.<name> reference.
func Var(name string) Value { return Value{Kind: ValueVariable, Variable: name} }

// Expr builds a verbatim HCL expression.
func Expr(src string) Value { return Value{Kind: ValueExpression, Expression: src} }

// Unset is the explicit empty value.
func Unset() Value { return Value{Kind: ValueUnset} }
