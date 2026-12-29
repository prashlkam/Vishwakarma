package codegen

import (
	"fmt"
	"strings"

	"github.com/prashanth/vishwakarma/internal/graph"
)

// edgeRef is the HCL an attribute edge contributes to its source attribute.
type edgeRef struct {
	src string
	// list is set when the reference already yields a list, so it must not be
	// wrapped in another one.
	list bool
	// uncertain is set when the schema cannot say how deeply the reference
	// nests: module outputs declare no type, and a splat over a list attribute
	// is a list of lists.
	uncertain bool
}

// edgeReference renders the reference an attribute edge stands for, including
// the instance it selects when the target uses count or for_each.
func (g *generator) edgeReference(e graph.Edge, target graph.Node) edgeRef {
	addr := target.Address()
	attrIsList, known := false, false
	if g.opts.Typing != nil {
		attrIsList, known = g.opts.Typing.ReferenceIsList(target, e.TargetAttr)
	}
	switch e.TargetInstance {
	case "":
		return edgeRef{src: addr + "." + e.TargetAttr, list: attrIsList, uncertain: !known}
	case graph.AllInstances:
		// A splat works on the list count produces. for_each produces a map,
		// which has to be turned into a list of its values first.
		if target.Repetition() == graph.RepeatForEach {
			addr = "values(" + addr + ")"
		}
		return edgeRef{src: addr + "[*]." + e.TargetAttr, list: true, uncertain: !known || attrIsList}
	default:
		return edgeRef{
			src:       addr + "[" + e.TargetInstance + "]." + e.TargetAttr,
			list:      attrIsList,
			uncertain: !known,
		}
	}
}

func (g *generator) attributeIsList(n graph.Node, attr string) (isList, known bool) {
	if g.opts.Typing == nil {
		return false, false
	}
	return g.opts.Typing.AttributeIsList(n, attr)
}

// appendRef adds a reference unless an identical one is already there: two
// edges saying the same thing are one reference, not a two-element list.
func appendRef(refs []edgeRef, ref edgeRef) []edgeRef {
	for _, r := range refs {
		if r.src == ref.src {
			return refs
		}
	}
	return append(refs, ref)
}

func anyUncertain(refs []edgeRef) bool {
	for _, r := range refs {
		if r.uncertain {
			return true
		}
	}
	return false
}

// combineRefs turns every edge into one attribute into that attribute's value.
// References keep the order their edges have in the document.
func (g *generator) combineRefs(n graph.Node, attr string, refs []edgeRef) (graph.Value, error) {
	isList, known := g.attributeIsList(n, attr)
	srcs := make([]string, len(refs))
	for i, r := range refs {
		srcs[i] = r.src
	}

	if known && !isList && (len(refs) > 1 || refs[0].list) {
		return graph.Value{}, &NodeError{n.ID, fmt.Errorf("%q takes a single value, but its edges supply several: %s",
			attr, strings.Join(srcs, ", "))}
	}
	if known && isList && anyUncertain(refs) {
		// flatten accepts single values and lists alike, so this is right
		// whichever the reference turns out to be.
		return graph.Expr("flatten([" + strings.Join(srcs, ", ") + "])"), nil
	}
	if len(refs) == 1 && (refs[0].list || !isList) {
		return graph.Expr(refs[0].src), nil
	}

	// Gather neighbouring single references into list literals, leaving
	// references that are lists already to be concatenated alongside them.
	var parts, singles []string
	flush := func() {
		if len(singles) > 0 {
			parts = append(parts, "["+strings.Join(singles, ", ")+"]")
			singles = nil
		}
	}
	for _, r := range refs {
		if r.list {
			flush()
			parts = append(parts, r.src)
		} else {
			singles = append(singles, r.src)
		}
	}
	flush()
	if len(parts) == 1 {
		return graph.Expr(parts[0]), nil
	}
	return graph.Expr("concat(" + strings.Join(parts, ", ") + ")"), nil
}
