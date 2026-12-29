// Package infer suggests how two nodes might be connected.
//
// Provider schemas say nothing about which resources belong together, so this
// works from names and types alone: a "vpc_id" argument probably wants the id
// of an aws_vpc. The results are guesses to choose from, never facts to act on.
package infer

import (
	"sort"
	"strings"

	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

// Suggestion is one way to connect two nodes: an attribute edge that sets
// SourceAttr on Source from TargetAttr on Target.
type Suggestion struct {
	Source     string  `json:"source"`
	Target     string  `json:"target"`
	SourceAttr string  `json:"sourceAttr"`
	TargetAttr string  `json:"targetAttr"`
	Required   bool    `json:"required"`
	List       bool    `json:"list"`
	Score      float64 `json:"score"`
}

// Result is every plausible connection, best first.
type Result struct {
	Suggestions []Suggestion `json:"suggestions"`
	// Ambiguous is set when the best suggestion does not clearly stand out.
	Ambiguous bool `json:"ambiguous"`
}

const margin = 0.1

// Between suggests connections between two nodes, in either direction.
func Between(p *graph.Project, schemas schema.ProjectSchemas, a, b string) Result {
	na, okA := p.NodeByID(a)
	nb, okB := p.NodeByID(b)
	out := Result{Suggestions: []Suggestion{}}
	if !okA || !okB || a == b {
		return out
	}
	out.Suggestions = append(out.Suggestions, into(p, schemas, *na, *nb)...)
	out.Suggestions = append(out.Suggestions, into(p, schemas, *nb, *na)...)
	sort.SliceStable(out.Suggestions, func(i, j int) bool {
		x, y := out.Suggestions[i], out.Suggestions[j]
		if x.Score != y.Score {
			return x.Score > y.Score
		}
		if x.SourceAttr != y.SourceAttr {
			return x.SourceAttr < y.SourceAttr
		}
		return x.TargetAttr < y.TargetAttr
	})
	s := out.Suggestions
	out.Ambiguous = len(s) > 1 && s[0].Score-s[1].Score < margin
	return out
}

// into suggests arguments of source that could take a value from target.
func into(p *graph.Project, schemas schema.ProjectSchemas, source, target graph.Node) []Suggestion {
	if source.Mode == graph.ModeRaw {
		return nil // a raw body is written by hand
	}
	arguments, ok := argumentsOf(schemas, source)
	if !ok {
		return nil
	}
	targetModule, isModule := schemas.Module(target)
	targetBlock, ok := blockOf(schemas, target)
	if !ok && !isModule {
		return nil
	}
	taken := map[string]bool{}  // single values that already have an edge
	linked := map[string]bool{} // arguments already connected to this target
	for _, e := range p.Edges {
		if e.Kind == graph.EdgeAttribute && e.Source == source.ID {
			taken[e.SourceAttr] = true
			if e.Target == target.ID {
				linked[e.SourceAttr] = true
			}
		}
	}

	noun := targetNoun(target.Type)
	var out []Suggestion
	for _, a := range arguments {
		list, ok := holdsStrings(a)
		if !ok && source.Kind == graph.KindModule && a.Type.Kind == schema.TypeDynamic {
			// Plenty of modules leave the types of their variables open.
			list, ok = isPlural(a.Name), true
		}
		if !ok || linked[a.Name] || taken[a.Name] && !list || source.Attributes[a.Name].IsSet() {
			continue
		}
		if isModule {
			for _, o := range targetModule.Outputs {
				if score := outputScore(a.Name, list, o, target.Name); score > 0 {
					out = append(out, Suggestion{Source: source.ID, Target: target.ID, SourceAttr: a.Name,
						TargetAttr: o.Name, Required: a.Required, List: list, Score: adjust(score, a)})
				}
			}
			continue
		}
		stem, wants := split(a.Name)
		score := similarity(stem, noun)
		if score == 0 {
			continue
		}
		targetAttr, ok := pick(targetBlock, a.Name, wants)
		if !ok {
			continue
		}
		out = append(out, Suggestion{Source: source.ID, Target: target.ID, SourceAttr: a.Name,
			TargetAttr: targetAttr, Required: a.Required, List: list, Score: adjust(score, a)})
	}
	return out
}

func adjust(score float64, a schema.Attribute) float64 {
	if a.Required {
		score += 0.15
	}
	if a.Deprecated {
		score -= 0.3
	}
	return score
}

// argumentsOf lists what can be set on a node: a resource's arguments or a
// module's inputs.
func argumentsOf(schemas schema.ProjectSchemas, n graph.Node) ([]schema.Attribute, bool) {
	if m, ok := schemas.Module(n); ok {
		return m.Settable(), true
	}
	block, ok := blockOf(schemas, n)
	return block.SettableAttributes(), ok
}

// outputScore rates a module's output as the value of an argument. Unlike a
// resource, a module has no type that says what it is, but its outputs are
// usually named after what they hold: "vpc_id" or "private_subnets".
func outputScore(arg string, list bool, o schema.Attribute, module string) float64 {
	outputIsList := isPlural(o.Name)
	if o.Type != nil {
		outputIsList = o.Type.Kind != schema.TypeString
	}
	if outputIsList && !list {
		return 0
	}
	stem, wants := split(arg)
	if wants == "" && stem == arg && !strings.Contains(arg, "_") {
		return 0 // "name" and "region" mean something else everywhere
	}
	if o.Name == arg {
		return 1
	}
	outStem, gives := split(o.Name)
	if outStem == o.Name && (o.Name == "id" || o.Name == "arn" || o.Name == "name") {
		// The module is the thing itself: "id" of a module called "vpc".
		if wants != o.Name {
			return 0
		}
		return 0.9 * similarity(stem, module)
	}
	if wants != "" && gives != "" && wants != gives {
		return 0 // an id is not an arn
	}
	return 0.95 * similarity(stem, outStem) // "subnet_ids" ~ "private_subnets"
}

// isPlural guesses from its name whether something holds several values.
func isPlural(name string) bool {
	return strings.HasSuffix(name, "s") && !strings.HasSuffix(name, "ss")
}

func blockOf(schemas schema.ProjectSchemas, n graph.Node) (*schema.Block, bool) {
	ps, ok := schemas.Providers[schema.ProviderLocalName(n)]
	if !ok {
		return nil, false
	}
	return ps.BlockFor(n.Kind, n.Type)
}

// holdsStrings reports whether an attribute can hold a reference such as an id,
// and whether it holds several.
func holdsStrings(a schema.Attribute) (list, ok bool) {
	if a.Type == nil {
		return false, false
	}
	switch a.Type.Kind {
	case schema.TypeString:
		return false, true
	case schema.TypeList, schema.TypeSet:
		return true, a.Type.ElementType != nil && a.Type.ElementType.Kind == schema.TypeString
	}
	return false, false
}

// targetNoun is what a type is called without its provider: "vpc" for aws_vpc.
func targetNoun(typeName string) string {
	_, noun, _ := strings.Cut(typeName, "_")
	return noun
}

// split separates what an argument refers to from which attribute of it is
// wanted: "vpc_security_group_ids" is the "id" of a "vpc_security_group".
func split(name string) (stem, wants string) {
	for _, suffix := range []string{"id", "arn", "name"} {
		for _, form := range []string{"_" + suffix, "_" + suffix + "s"} {
			if s, ok := strings.CutSuffix(name, form); ok {
				return s, suffix
			}
		}
	}
	return singular(name), ""
}

func singular(s string) string {
	switch {
	case strings.HasSuffix(s, "ies"):
		return strings.TrimSuffix(s, "ies") + "y"
	case strings.HasSuffix(s, "ss"):
		return s
	default:
		return strings.TrimSuffix(s, "s")
	}
}

// similarity compares what an argument refers to with what the target is.
func similarity(stem, noun string) float64 {
	switch {
	case stem == noun:
		return 1
	case strings.HasSuffix(stem, "_"+noun): // vpc_security_group ~ security_group
		return 0.8
	case strings.HasSuffix(noun, "_"+stem): // role ~ iam_role
		return 0.7
	}
	return 0
}

// pick chooses the target attribute to read.
func pick(target *schema.Block, sourceAttr, wants string) (string, bool) {
	candidates := []string{"id", "arn", "name"}
	if wants != "" {
		candidates = append([]string{wants}, candidates...)
	}
	if wants != "id" {
		// "function_name" on a permission is "function_name" on the function.
		candidates = append([]string{sourceAttr}, candidates...)
	}
	if wants == "" {
		candidates = []string{"id", sourceAttr, "arn", "name"}
	}
	for _, name := range candidates {
		if a, ok := target.AttributeByName(name); ok && !a.Sensitive {
			if list, isString := holdsStrings(a); isString && !list {
				return name, true
			}
		}
	}
	return "", false
}
