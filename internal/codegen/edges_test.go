package codegen

import (
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

var (
	_ AttributeOrdering = schema.ProjectSchemas{}
	_ AttributeTyping   = schema.ProjectSchemas{}
)

// fakeTyping maps "type.attr" to whether it is a list. Anything absent is
// unknown, as it is for a type missing from the schema.
type fakeTyping map[string]bool

func (f fakeTyping) AttributeIsList(n graph.Node, attr string) (isList, known bool) {
	isList, known = f[n.Type+"."+attr]
	return isList, known
}

func (f fakeTyping) ReferenceIsList(n graph.Node, attr string) (isList, known bool) {
	return f.AttributeIsList(n, attr)
}

// Each edge used to replace the one before it, so wiring two subnets to a load
// balancer silently kept only the last.
func TestEdgesIntoOneAttribute(t *testing.T) {
	two := graph.Num(2)
	names := graph.Var("names")
	typing := fakeTyping{
		"aws_lb.subnets": true, "aws_lb.name": false,
		"aws_subnet.id": false, "aws_subnet.cidrs": true,
	}
	edge := func(target, sourceAttr, targetAttr, instance string) graph.Edge {
		return graph.Edge{ID: target + instance, Source: "lb", Target: target, Kind: graph.EdgeAttribute,
			SourceAttr: sourceAttr, TargetAttr: targetAttr, TargetInstance: instance}
	}

	cases := []struct {
		name    string
		typing  AttributeTyping
		edges   []graph.Edge
		want    string
		wantErr string
	}{
		{"one, no schema", nil,
			[]graph.Edge{edge("a", "subnets", "id", "")}, "subnets = aws_subnet.a.id", ""},
		{"one into a list", typing,
			[]graph.Edge{edge("a", "subnets", "id", "")}, "subnets = [aws_subnet.a.id]", ""},
		{"one list into a list", typing,
			[]graph.Edge{edge("a", "subnets", "cidrs", "")}, "subnets = aws_subnet.a.cidrs", ""},
		{"several, no schema, document order", nil,
			[]graph.Edge{edge("b", "subnets", "id", ""), edge("a", "subnets", "id", "")}, "subnets = [aws_subnet.b.id, aws_subnet.a.id]", ""},
		{"several into a list", typing,
			[]graph.Edge{edge("a", "subnets", "id", ""), edge("b", "subnets", "id", "")}, "subnets = [aws_subnet.a.id, aws_subnet.b.id]", ""},
		{"several into a single value", typing,
			[]graph.Edge{edge("a", "name", "id", ""), edge("b", "name", "id", "")}, "", "takes a single value"},
		{"duplicates collapse", typing,
			[]graph.Edge{edge("a", "name", "id", ""), edge("a", "name", "id", "")}, "name = aws_subnet.a.id", ""},
		{"count index", nil,
			[]graph.Edge{edge("counted", "subnets", "id", "0")}, "subnets = aws_subnet.counted[0].id", ""},
		{"count, all", typing,
			[]graph.Edge{edge("counted", "subnets", "id", "*")}, "subnets = aws_subnet.counted[*].id", ""},
		{"for_each key", nil,
			[]graph.Edge{edge("each", "subnets", "id", `"x"`)}, `subnets = aws_subnet.each["x"].id`, ""},
		{"for_each, all", typing,
			[]graph.Edge{edge("each", "subnets", "id", "*")}, "subnets = values(aws_subnet.each)[*].id", ""},
		{"all into a single value", typing,
			[]graph.Edge{edge("counted", "name", "id", "*")}, "", "takes a single value"},
		{"module output into a list", typing,
			[]graph.Edge{edge("mod", "subnets", "ids", "")}, "subnets = flatten([module.mod.ids])", ""},
		{"module output into a single value", typing,
			[]graph.Edge{edge("mod", "name", "id", "")}, "name = module.mod.id", ""},
		{"module output, no schema", nil,
			[]graph.Edge{edge("mod", "subnets", "ids", "")}, "subnets = module.mod.ids", ""},
		{"module output beside a single value", typing,
			[]graph.Edge{edge("a", "subnets", "id", ""), edge("mod", "subnets", "ids", "")},
			"subnets = flatten([aws_subnet.a.id, module.mod.ids])", ""},
		{"all of a list attribute", typing,
			[]graph.Edge{edge("counted", "subnets", "cidrs", "*")}, "subnets = flatten([aws_subnet.counted[*].cidrs])", ""},
		{"mixed", typing,
			[]graph.Edge{edge("a", "subnets", "id", ""), edge("counted", "subnets", "id", "*")},
			"subnets = concat([aws_subnet.a.id], aws_subnet.counted[*].id)", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subnet := func(id string, meta graph.MetaArgs) graph.Node {
				return graph.Node{ID: id, Kind: graph.KindResource, Type: "aws_subnet", Name: id, Meta: meta}
			}
			p := &graph.Project{
				Nodes: []graph.Node{
					{ID: "lb", Kind: graph.KindResource, Type: "aws_lb", Name: "lb"},
					{ID: "mod", Kind: graph.KindModule, Name: "mod", Source: "./mod"},
					subnet("a", graph.MetaArgs{}), subnet("b", graph.MetaArgs{}),
					subnet("counted", graph.MetaArgs{Count: &two}), subnet("each", graph.MetaArgs{ForEach: &names}),
				},
				Edges: tc.edges,
			}
			result, err := Generate(p, Options{Typing: tc.typing})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			f, _ := result.FileByName(FileMain)
			if got := collapseSpaces(string(f.Content)); !strings.Contains(got, tc.want+"\n") {
				t.Errorf("missing %q in:\n%s", tc.want, got)
			}
		})
	}
}

// A reference must order the output wherever it appears in a node. The
// referring node sorts first by address, so only a detected dependency can put
// the target above it.
func TestReferencesOrderFromAnywhere(t *testing.T) {
	ref := graph.Ref("aws_z", "z", "id")
	cases := map[string]graph.Node{
		"nested block": {Blocks: map[string][]graph.Block{"o": {{Attributes: map[string]graph.Value{"x": ref}}}}},
		"deeply nested block": {Blocks: map[string][]graph.Block{"o": {{Blocks: map[string][]graph.Block{
			"i": {{Attributes: map[string]graph.Value{"x": ref}}}}}}}},
		"count":                {Meta: graph.MetaArgs{Count: &ref}},
		"for_each":             {Meta: graph.MetaArgs{ForEach: &ref}},
		"replace_triggered_by": {Meta: graph.MetaArgs{Lifecycle: &graph.Lifecycle{ReplaceTriggeredBy: []string{"aws_z.z.id"}}}},
		"indexed reference":    {Attributes: map[string]graph.Value{"x": graph.Ref("aws_z", "z[0]", "id")}},
		"raw body":             {Mode: graph.ModeRaw, Raw: `x = "${aws_z.z.id}-suffix"`},
		"raw nested block":     {Mode: graph.ModeRaw, Raw: "o {\n  i {\n    x = aws_z.z.id\n  }\n}"},
	}
	for name, n := range cases {
		t.Run(name, func(t *testing.T) {
			n.ID, n.Kind, n.Type, n.Name = "a", graph.KindResource, "aws_a", "a"
			got := generateMain(t, &graph.Project{Nodes: []graph.Node{
				n, {ID: "z", Kind: graph.KindResource, Type: "aws_z", Name: "z"},
			}})
			if strings.Index(got, `resource "aws_z"`) > strings.Index(got, `resource "aws_a"`) {
				t.Errorf("aws_z.z must come before the node that refers to it:\n%s", got)
			}
		})
	}
}

// A provider chosen on a version 1 node was accepted and then dropped.
func TestNodeProviderReachesOutput(t *testing.T) {
	p, err := graph.Load(strings.NewReader(`{"version":1,"terraform":{},"nodes":[
		{"id":"n","kind":"resource","type":"aws_vpc","name":"n","provider":"aws.west","position":{"x":0,"y":0}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := collapseSpaces(generateMain(t, p)); !strings.Contains(got, "provider = aws.west") {
		t.Errorf("provider missing from:\n%s", got)
	}
}

// Nested blocks follow schema order too, including inside a dynamic block.
func TestNestedBlockOrder(t *testing.T) {
	str := &schema.Type{Kind: schema.TypeString}
	schemas := schema.ProjectSchemas{Providers: map[string]*schema.ProviderSchema{"x": {Resources: map[string]*schema.ResourceSchema{"x_y": {Block: &schema.Block{
		BlockTypes: []schema.BlockType{{Name: "rule", NestingMode: schema.NestingList, Block: &schema.Block{Attributes: []schema.Attribute{
			{Name: "alpha", Type: str, Optional: true}, {Name: "zulu", Type: str, Required: true},
		}}}},
	}}}}}}
	rule := graph.Block{Attributes: map[string]graph.Value{"alpha": graph.Str("a"), "zulu": graph.Str("z")}}
	for name, blocks := range map[string]map[string][]graph.Block{
		"plain": {"rule": {rule}},
		"dynamic": {"dynamic": {{Labels: []string{"rule"}, Attributes: map[string]graph.Value{"for_each": graph.Var("r")},
			Blocks: map[string][]graph.Block{"content": {rule}}}}},
	} {
		p := &graph.Project{Nodes: []graph.Node{{ID: "n", Kind: graph.KindResource, Type: "x_y", Name: "n", Blocks: blocks}}}
		result, err := Generate(p, Options{Ordering: schemas})
		if err != nil {
			t.Fatal(err)
		}
		got := string(result.Files[0].Content)
		if strings.Index(got, "zulu") > strings.Index(got, "alpha") {
			t.Errorf("%s: required argument should come first:\n%s", name, got)
		}
	}
}

func TestExtrasCommentsAndProviderBlocks(t *testing.T) {
	p := &graph.Project{
		Providers: []graph.ProviderConfig{{Name: "azurerm", Blocks: map[string][]graph.Block{"features": {{}}}}},
		Nodes:     []graph.Node{{ID: "n", Kind: graph.KindResource, Type: "x_y", Name: "n", Comment: "why\n\nmore"}},
		Extras:    []graph.Extra{{ID: "m", File: "moves.tf", HCL: "moved {\n  from = x_y.old\n  to = x_y.n\n}"}},
	}
	result, err := Generate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	main, _ := result.FileByName(FileMain)
	if !strings.Contains(string(main.Content), "# why\n#\n# more\nresource \"x_y\" \"n\" {") {
		t.Errorf("comment not written above the block:\n%s", main.Content)
	}
	span := result.SourceMap.Nodes["n"]
	if line := strings.Split(string(main.Content), "\n")[span.StartLine-1]; !strings.HasPrefix(line, "resource") {
		t.Errorf("span starts at %q, want the block header", line)
	}
	if f, ok := result.FileByName("moves.tf"); !ok || !strings.Contains(string(f.Content), "to   = x_y.n") {
		t.Errorf("extra block missing or unformatted: %s", f.Content)
	}
	if f, _ := result.FileByName(FileProviders); !strings.Contains(string(f.Content), "features {\n  }") {
		t.Errorf("provider block missing: %s", f.Content)
	}

	p.Extras[0].HCL = "stray = 1"
	if _, err := Generate(p, Options{}); err == nil {
		t.Error("an attribute at the top level of a file was accepted")
	}
}
