package infer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

func testSchemas() schema.ProjectSchemas {
	str := &schema.Type{Kind: schema.TypeString}
	in := func(name string, required bool) schema.Attribute {
		return schema.Attribute{Name: name, Type: str, Required: required, Optional: !required}
	}
	many := func(name string) schema.Attribute {
		return schema.Attribute{Name: name, Type: &schema.Type{Kind: schema.TypeSet, ElementType: str}, Optional: true}
	}
	out := func(name string) schema.Attribute { return schema.Attribute{Name: name, Type: str, Computed: true} }
	res := func(attrs ...schema.Attribute) *schema.ResourceSchema {
		return &schema.ResourceSchema{Block: &schema.Block{Attributes: append(attrs, out("id"), out("arn"))}}
	}
	return schema.ProjectSchemas{Providers: map[string]*schema.ProviderSchema{"aws": {Source: "hashicorp/aws", Version: "1.0.0", Resources: map[string]*schema.ResourceSchema{
		"aws_vpc":               res(in("cidr_block", false)),
		"aws_subnet":            res(in("vpc_id", true), in("cidr_block", false)),
		"aws_lb":                res(many("subnets"), many("security_groups"), in("name", false)),
		"aws_security_group":    res(in("vpc_id", false), in("name", false)),
		"aws_instance":          res(in("subnet_id", false), many("vpc_security_group_ids"), many("security_groups")),
		"aws_iam_role":          res(in("name", false)),
		"aws_lambda_function":   res(in("role", true), in("function_name", true)),
		"aws_lambda_permission": res(in("function_name", true)),
		"aws_route":             res(in("vpc_peering_connection_id", false)),
		"aws_peer":              res(in("vpc_id", true), in("peer_vpc_id", true)),
	}}}}
}

func TestBetween(t *testing.T) {
	cases := []struct {
		a, b      string
		want      string // "source.attr <- attr"; empty for no suggestion
		ambiguous bool
	}{
		{"aws_subnet", "aws_vpc", "aws_subnet.vpc_id <- id", false},
		{"aws_vpc", "aws_subnet", "aws_subnet.vpc_id <- id", false}, // direction does not matter
		{"aws_lb", "aws_subnet", "aws_lb.subnets <- id", false},
		{"aws_lambda_function", "aws_iam_role", "aws_lambda_function.role <- id", false},
		{"aws_lambda_permission", "aws_lambda_function", "aws_lambda_permission.function_name <- function_name", false},
		{"aws_instance", "aws_security_group", "aws_instance.security_groups <- id", false},
		{"aws_peer", "aws_vpc", "aws_peer.vpc_id <- id", false},
		{"aws_route", "aws_vpc", "", false}, // a peering connection is not a VPC
		{"aws_iam_role", "aws_vpc", "", false},
	}
	for _, tc := range cases {
		p := &graph.Project{Nodes: []graph.Node{
			{ID: tc.a, Kind: graph.KindResource, Type: tc.a, Name: "x"},
			{ID: tc.b, Kind: graph.KindResource, Type: tc.b, Name: "y"},
		}}
		got := Between(p, testSchemas(), tc.a, tc.b)
		best := ""
		if len(got.Suggestions) > 0 {
			s := got.Suggestions[0]
			best = s.Source + "." + s.SourceAttr + " <- " + s.TargetAttr
		}
		if best != tc.want || got.Ambiguous != tc.ambiguous {
			t.Errorf("%s, %s: got %q (ambiguous %v), want %q (%v)\nall: %+v", tc.a, tc.b, best, got.Ambiguous, tc.want, tc.ambiguous, got.Suggestions)
		}
	}
}

// A single-valued argument that is already set is not free, but a list can take
// more — just not the same thing twice.
func TestBetweenSkipsWhatIsTaken(t *testing.T) {
	node := func(id, typ string) graph.Node {
		return graph.Node{ID: id, Kind: graph.KindResource, Type: typ, Name: id}
	}
	p := &graph.Project{
		Nodes: []graph.Node{node("s", "aws_subnet"), node("s2", "aws_subnet"), node("v", "aws_vpc"), node("v2", "aws_vpc"), node("lb", "aws_lb")},
		Edges: []graph.Edge{
			{ID: "1", Source: "s", Target: "v", Kind: graph.EdgeAttribute, SourceAttr: "vpc_id", TargetAttr: "id"},
			{ID: "2", Source: "lb", Target: "s", Kind: graph.EdgeAttribute, SourceAttr: "subnets", TargetAttr: "id"},
		},
	}
	for _, tc := range []struct {
		a, b string
		want int
	}{{"s", "v2", 0}, {"lb", "s", 0}, {"lb", "s2", 1}} {
		if got := Between(p, testSchemas(), tc.a, tc.b); len(got.Suggestions) != tc.want {
			t.Errorf("%s, %s: got %+v, want %d", tc.a, tc.b, got.Suggestions, tc.want)
		}
	}
}

// Modules are matched by the names of their inputs and outputs.
func TestBetweenModules(t *testing.T) {
	p := &graph.Project{Nodes: []graph.Node{
		{ID: "net", Kind: graph.KindModule, Name: "net", Source: "./net"},
		{ID: "app", Kind: graph.KindModule, Name: "app", Source: "./app"},
		{ID: "vpc", Kind: graph.KindResource, Type: "aws_vpc", Name: "x"},
		{ID: "lb", Kind: graph.KindResource, Type: "aws_lb", Name: "x"},
		{ID: "subnet", Kind: graph.KindResource, Type: "aws_subnet", Name: "x"},
	}}
	dir := t.TempDir()
	for name, src := range map[string]string{
		"net": `
output "vpc_id" { value = aws_vpc.v.id }
output "private_subnets" { value = aws_subnet.p[*].id }
output "public_subnets" { value = aws_subnet.q[*].id }
output "name" { value = "x" }`,
		"app": `
variable "vpc_id" {}
variable "subnet_ids" { type = list(string) }
variable "name" { type = string }`,
	} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "main.tf"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cache, err := schema.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	loaded, _ := cache.LoadProject(p, dir)
	schemas := testSchemas()
	schemas.Modules = loaded.Modules
	if len(schemas.Modules) != 2 {
		t.Fatal("the modules were not read")
	}

	for _, tc := range []struct{ a, b, want string }{
		{"app", "net", "app.vpc_id=vpc_id app.subnet_ids=private_subnets app.subnet_ids=public_subnets"},
		{"vpc", "app", "app.vpc_id=id"},
		{"subnet", "net", "subnet.vpc_id=vpc_id"}, // never a list for a single value
		{"lb", "net", "lb.subnets=private_subnets lb.subnets=public_subnets"},
		{"vpc", "net", ""},
	} {
		var got []string
		for _, s := range Between(p, schemas, tc.a, tc.b).Suggestions {
			got = append(got, s.Source+"."+s.SourceAttr+"="+s.TargetAttr)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s, %s: got %v, want %s", tc.a, tc.b, got, tc.want)
		}
	}
	if !Between(p, schemas, "lb", "net").Ambiguous {
		t.Error("public or private is for the user to decide")
	}
}
