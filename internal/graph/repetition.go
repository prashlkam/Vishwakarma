package graph

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// AllInstances is the Edge.TargetInstance value selecting every instance of a
// repeated node.
const AllInstances = "*"

// Repetition says which meta-argument, if any, gives a node several instances.
type Repetition string

const (
	RepeatNone    Repetition = ""
	RepeatCount   Repetition = "count"
	RepeatForEach Repetition = "for_each"
)

// Repetition reports how the node repeats. Raw nodes can declare count or
// for_each in their hand-written body, so that is inspected too.
func (n Node) Repetition() Repetition {
	switch {
	case n.Meta.Count != nil && n.Meta.Count.IsSet():
		return RepeatCount
	case n.Meta.ForEach != nil && n.Meta.ForEach.IsSet():
		return RepeatForEach
	}
	if n.Mode != ModeRaw {
		return RepeatNone
	}
	f, diags := hclsyntax.ParseConfig([]byte(n.Raw), "raw.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return RepeatNone // codegen reports the syntax error
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return RepeatNone
	}
	if _, ok := body.Attributes["count"]; ok {
		return RepeatCount
	}
	if _, ok := body.Attributes["for_each"]; ok {
		return RepeatForEach
	}
	return RepeatNone
}

// validInstance reports whether s can be used as an instance selector: "*", or
// one self-contained HCL expression such as 0, "web", or each.key.
func validInstance(s string) bool {
	if s == AllInstances {
		return true
	}
	_, diags := hclsyntax.ParseExpression([]byte(s), "instance.hcl", hcl.InitialPos)
	return !diags.HasErrors()
}
