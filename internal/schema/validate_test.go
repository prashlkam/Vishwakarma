package schema

import (
	"fmt"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
)

type values = map[string]graph.Value
type blocks = map[string][]graph.Block

func TestValidateNode(t *testing.T) {
	ps := loadFixture(t)
	ps.Source, ps.Version = "hashicorp/fake", "1.0.0"
	// Limits and an argument that also accepts block syntax are not in the
	// fixture, so add them.
	port := Attribute{Name: "port", Type: &Type{Kind: TypeNumber}, Required: true}
	net := ps.Resources["fake_network"].Block
	net.BlockTypes = append(net.BlockTypes,
		BlockType{Name: "limited", NestingMode: NestingList, MaxItems: 1, Block: &Block{Attributes: []Attribute{port}}})
	ps.Resources["fake_strict"] = &ResourceSchema{Block: &Block{
		Attributes: []Attribute{{Name: "id", Type: &Type{Kind: TypeString}, Required: true}},
		BlockTypes: []BlockType{{Name: "rule", NestingMode: NestingSet, MinItems: 1, Block: &Block{}}},
	}}
	schemas := ProjectSchemas{Providers: map[string]*ProviderSchema{"fake": ps}}

	cases := []struct {
		name   string
		typ    string // default fake_network, with its required arguments set
		attrs  values
		blocks blocks
		mode   graph.NodeMode
		want   []string // "field: part of message", in any order
	}{
		{name: "valid"},
		{name: "unknown type", typ: "fake_nope", want: []string{"type: no resource"}},
		{name: "unknown argument", attrs: values{"cidr": graph.Str("x")}, want: []string{"cidr: no argument"}},
		{name: "missing", attrs: values{"name": graph.Unset()}, want: []string{"name: needs a value"}},
		{name: "null counts as missing", attrs: values{"name": graph.Literal(nil)}, want: []string{"name: needs a value"}},
		{name: "null is fine if optional", attrs: values{"enable_dns": graph.Literal(nil)}},
		{name: "computed", attrs: values{"arn": graph.Str("x")}, want: []string{"arn: set by the provider"}},
		{name: "every problem at once",
			attrs: values{"name": graph.Unset(), "bogus": graph.Num(1), "enable_dns": graph.Str("maybe")},
			want:  []string{"name: needs", "bogus: no argument", "enable_dns: wrong type"}},

		{name: "terraform's conversions", attrs: values{
			"name": graph.Num(3), "enable_dns": graph.Str("true"), "subnet_cidrs": graph.Literal([]any{"a", 1}),
			"tags": graph.Literal(map[string]any{"a": "x", "b": 2}), "metadata": graph.Literal([]any{1, "x"})}},
		{name: "scalar for a list", attrs: values{"subnet_cidrs": graph.Str("a")}, want: []string{"subnet_cidrs: wrong type"}},
		{name: "list for a scalar", attrs: values{"name": graph.Literal([]string{"a"})}, want: []string{"name: wrong type"}},
		{name: "object, optional attribute left out", attrs: values{"policy": graph.Literal(map[string]any{"name": "p"})}},
		{name: "object, required attribute left out", attrs: values{"policy": graph.Literal(map[string]any{"weight": 1})}, want: []string{"policy: \"name\""}},
		{name: "nested attributes", attrs: values{"filters": graph.Literal([]any{map[string]any{"field": "f"}})}, want: []string{"filters: \"values\""}},
		{name: "only literals are judged", attrs: values{"enable_dns": graph.Var("x"), "subnet_cidrs": graph.Expr("f()")}},

		{name: "block", blocks: blocks{"ingress": {{Attributes: values{"from_port": graph.Num(1)}}}}},
		{name: "unknown block", blocks: blocks{"nope": {{}}}, want: []string{"nope: no block"}},
		{name: "inside a block", blocks: blocks{"ingress": {
			{Attributes: values{"from_port": graph.Num(1)}},
			{Attributes: values{"from_port": graph.Str("http"), "bogus": graph.Num(1)}}}},
			want: []string{"ingress[1].from_port: wrong type", "ingress[1].bogus: no argument"}},
		{name: "missing in a block", blocks: blocks{"ingress": {{}}}, want: []string{"ingress[0].from_port: needs"}},
		{name: "too many", blocks: blocks{"limited": {{Attributes: values{"port": graph.Num(1)}}, {Attributes: values{"port": graph.Num(2)}}}},
			want: []string{"limited: at most 1"}},
		{name: "single repeated", blocks: blocks{"timeouts": {{}, {}}}, want: []string{"timeouts: at most 1"}},
		{name: "block given as an argument", attrs: values{"ingress": graph.Literal([]any{})}, want: []string{"ingress: is a block"}},
		{name: "argument given as a block", blocks: blocks{"tags": {{}}}, want: []string{"tags: is an argument"}},
		{name: "list of objects as blocks", blocks: blocks{"routes": {{Attributes: values{"hop": graph.Str("h")}}}}},
		{name: "unknown inside list of objects", blocks: blocks{"routes": {{Attributes: values{"hopp": graph.Str("h")}}}}, want: []string{"routes[0].hopp: no argument"}},

		{name: "terraform's own arguments", attrs: values{"depends_on": graph.Expr("[]")}, blocks: blocks{"provisioner": {{Labels: []string{"local-exec"}}}}},
		{name: "dynamic", blocks: blocks{"dynamic": {{Labels: []string{"ingress"}, Blocks: blocks{"content": {{Attributes: values{"from_prt": graph.Num(1)}}}}}}},
			want: []string{"dynamic.ingress.from_prt: no argument", "dynamic.ingress.from_port: needs"}},
		{name: "dynamic of unknown block", blocks: blocks{"dynamic": {{Labels: []string{"nope"}}}}, want: []string{"nope: no block"}},

		// Some types really do take an id, unlike those of the legacy SDK.
		{name: "required id and block", typ: "fake_strict", want: []string{"id: needs", "rule: at least 1"}},
		{name: "required id set", typ: "fake_strict", attrs: values{"id": graph.Str("x")}, blocks: blocks{"rule": {{}}}},
		{name: "dynamic may satisfy a minimum", typ: "fake_strict", attrs: values{"id": graph.Str("x")}, blocks: blocks{"dynamic": {{Labels: []string{"rule"}}}}},

		{name: "raw bodies are left to terraform", mode: graph.ModeRaw, attrs: values{"bogus": graph.Num(1)}},
		{name: "raw nodes still need a real type", mode: graph.ModeRaw, typ: "fake_nope", want: []string{"type: no resource"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := graph.Node{ID: "n", Kind: graph.KindResource, Type: tc.typ, Name: "n", Mode: tc.mode, Attributes: values{}, Blocks: tc.blocks}
			if n.Type == "" {
				n.Type = "fake_network"
				n.Attributes["cidr_block"], n.Attributes["name"] = graph.Str("10.0.0.0/16"), graph.Str("n")
			}
			for k, v := range tc.attrs {
				n.Attributes[k] = v
			}
			expect(t, schemas.Validate(&graph.Project{Nodes: []graph.Node{n}}), tc.want)
		})
	}
}

func TestValidateEdges(t *testing.T) {
	ps := loadFixture(t)
	node := func(id string, attrs values) graph.Node {
		return graph.Node{ID: id, Kind: graph.KindResource, Type: "fake_network", Name: id, Attributes: attrs}
	}
	full := values{"cidr_block": graph.Str("x"), "name": graph.Str("x")}
	cases := []struct {
		sourceAttr, targetAttr string
		want                   []string
	}{
		{"name", "id", nil}, // an edge satisfies a required argument
		{"name", "routes[0].hop", nil},
		{"name", "idd", []string{"name: no attribute \"idd\""}},
		{"arn", "id", []string{"arn: set by the provider", "name: needs"}},
		{"bogus", "id", []string{"bogus: no argument", "name: needs"}},
	}
	for _, tc := range cases {
		p := &graph.Project{
			Nodes: []graph.Node{node("n", values{"cidr_block": graph.Str("x")}), node("t", full)},
			Edges: []graph.Edge{{ID: "e", Source: "n", Target: "t", Kind: graph.EdgeAttribute, SourceAttr: tc.sourceAttr, TargetAttr: tc.targetAttr}},
		}
		expect(t, ProjectSchemas{Providers: map[string]*ProviderSchema{"fake": ps}}.Validate(p), tc.want)
	}
}

func TestValidateSkipsNodesWithoutASchema(t *testing.T) {
	p := &graph.Project{Nodes: []graph.Node{
		{ID: "a", Kind: graph.KindResource, Type: "aws_vpc", Name: "a", Attributes: values{"bogus": graph.Num(1)}},
		{ID: "m", Kind: graph.KindModule, Name: "m", Source: "./m"},
	}}
	expect(t, ProjectSchemas{}.Validate(p), nil)
}

// expect matches each "field: text" to exactly one error on node n.
func expect(t *testing.T, got graph.ValidationErrors, want []string) {
	t.Helper()
	ok := len(got) == len(want)
	for _, w := range want {
		field, text, _ := strings.Cut(w, ": ")
		found := false
		for _, e := range got {
			found = found || e.NodeID == "n" && e.Field == field && strings.Contains(e.Message, text)
		}
		ok = ok && found
	}
	if !ok {
		var lines []string
		for _, e := range got {
			lines = append(lines, fmt.Sprintf("%s %s: %s", e.NodeID, e.Field, e.Message))
		}
		t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(lines, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestOutputsAndLocalsNeedValues(t *testing.T) {
	p := &graph.Project{Version: graph.SchemaVersion,
		Outputs: []graph.Output{{Name: "empty"}, {Name: "fine", Value: graph.Str("x")}},
		Locals:  []graph.Local{{Name: "blank"}},
	}
	errs := ProjectSchemas{}.Validate(p)
	if len(errs) != 2 || errs[0].Message != `output "empty" has no value` || errs[1].Message != `local "blank" has no value` {
		t.Errorf("got %v", errs)
	}
}
