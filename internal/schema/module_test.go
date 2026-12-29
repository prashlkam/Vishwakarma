package schema

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
)

const networkModule = `
variable "vpc_id" {
  type        = string
  description = "Where to put it."
}
variable "subnet_ids" {
  type    = list(string)
  default = []
}
variable "rules" {
  type = map(object({ port = number, open = optional(bool, true) }))
}
variable "anything" { nullable = true }
variable "secret" {
  type      = string
  sensitive = true
  default   = null
}
variable "id" {
  type    = number
  default = 1
}

output "vpc_id"      { value = aws_vpc.main.id }
output "all_ids"     { value = aws_subnet.all[*].id }
output "joined"      { value = "${var.id}-x" }
output "one"         { value = one(aws_subnet.all[*].id) }
output "map"         { value = { for k, v in var.rules : k => v.port } }
output "names"       { value = [for k, v in var.rules : k] }
output "nested_id"   { value = var.thing.id }
output "maybe"       { value = var.id > 1 ? concat(var.subnet_ids, ["x"]) : [] }
resource "aws_vpc" "main" {}
`

func writeModule(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadModule(t *testing.T) {
	m, err := ReadModule(writeModule(t, t.TempDir(), map[string]string{
		"main.tf":          networkModule,
		"extra.tf.json":    `{"variable": {"from_json": {"type": "set(string)", "default": []}}}`,
		".hidden.tf":       `variable "hidden" {}`,
		"README.md":        "not terraform {",
		"terraform.tfvars": "x = 1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range m.Settable() {
		s := a.Name + " " + a.Type.String()
		if a.Required {
			s += " required"
		}
		got = append(got, s)
	}
	want := []string{"providers dynamic", "anything dynamic required",
		"rules map(object({ open = optional(bool), port = number })) required", "vpc_id string required",
		"from_json set(string)", "id number", "secret string", "subnet_ids list(string)"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("inputs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if a, _ := m.Inputs.AttributeByName("vpc_id"); a.Description != "Where to put it." {
		t.Errorf("description = %q", a.Description)
	}
	if a, _ := m.Inputs.AttributeByName("secret"); !a.Sensitive {
		t.Error("secret should be sensitive")
	}

	// Only shapes the syntax settles are claimed.
	for name, want := range map[string]string{"vpc_id": "string", "all_ids": "list(dynamic)", "joined": "string", "one": "dynamic",
		"map": "dynamic", "names": "list(dynamic)", "nested_id": "dynamic", "maybe": "list(dynamic)"} {
		if o, ok := m.Output(name); !ok || o.Type.String() != want {
			t.Errorf("output %s: %v %s, want %s", name, ok, o.Type, want)
		}
	}
}

func TestReadModuleErrors(t *testing.T) {
	if _, err := ReadModule(writeModule(t, t.TempDir(), map[string]string{"main.tf": "variable {"})); err == nil {
		t.Error("a syntax error was accepted")
	}
	if _, err := ReadModule(t.TempDir()); err == nil {
		t.Error("an empty directory was accepted")
	}
}

func TestModuleSources(t *testing.T) {
	for source, registry := range map[string]bool{
		"terraform-aws-modules/vpc/aws":                   true,
		"terraform-aws-modules/iam/aws//modules/iam-user": true,
		"app.terraform.io/acme/net/aws":                   true,
		"localhost:8080/acme/net/aws":                     true,
		"github.com/hashicorp/example":                    false,
		"github.com/hashicorp/example/aws":                false,
		"git::https://example.com/vpc.git?ref=v1.2.0":     false,
		"./modules/net":                                   false,
		"../net/a/b":                                      false,
		"https://example.com/vpc.zip":                     false,
		"/abs/path/module":                                false,
	} {
		if got := IsRegistryModule(source); got != registry {
			t.Errorf("IsRegistryModule(%q) = %v", source, got)
		}
	}
}

func TestCachedModules(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(source, version string) {
		if err := cache.putModule(&ModuleSchema{Source: source, Version: version, Inputs: &Block{}}); err != nil {
			t.Fatal(err)
		}
	}
	put("acme/net/aws", "1.9.0")
	put("acme/net/aws", "1.10.0")
	put("acme/net/aws", "2.0.0-beta1")
	put("git::https://example.com/n.git?ref=a", "")

	for _, tc := range []struct {
		source, constraint, want string
		missing                  bool
	}{
		{"acme/net/aws", "", "1.10.0", false},
		{"acme/net/aws", "~> 1.9.0", "1.9.0", false},
		{"acme/net/aws", "2.0.0-beta1", "2.0.0-beta1", false},
		{"acme/net/aws", "~> 3.0", "", true},
		{"acme/other/aws", "", "", true},
		{"git::https://example.com/n.git?ref=a", "", "", false},
		{"git::https://example.com/n.git?ref=b", "", "", true},
	} {
		m, err := cache.Module(tc.source, tc.constraint, "")
		if errors.Is(err, ErrNotCached) != tc.missing || err == nil && m.Version != tc.want {
			t.Errorf("%s %s: got %+v, %v", tc.source, tc.constraint, m, err)
		}
	}
	if _, err := cache.Module("acme/net/aws", "nonsense", ""); err == nil || errors.Is(err, ErrNotCached) {
		t.Errorf("a bad constraint should be its own error, got %v", err)
	}
	// Modules must not turn up among the providers.
	if list, err := cache.List(); err != nil || len(list) != 0 {
		t.Errorf("List = %v, %v", list, err)
	}
}

func TestValidateModules(t *testing.T) {
	base := t.TempDir()
	writeModule(t, filepath.Join(base, "net"), map[string]string{"main.tf": networkModule})
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	full := func(extra values) values {
		out := values{"vpc_id": graph.Str("v"), "rules": graph.Literal(map[string]any{"a": map[string]any{"port": 1}}), "anything": graph.Str("x")}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	mod := func(change func(*graph.Node)) graph.Node {
		n := graph.Node{ID: "n", Kind: graph.KindModule, Name: "net", Source: "./net", Attributes: full(nil)}
		change(&n)
		return n
	}
	set := func(extra values) graph.Node { return mod(func(n *graph.Node) { n.Attributes = full(extra) }) }
	for name, tc := range map[string]struct {
		node graph.Node
		want []string
	}{
		"valid":               {set(values{"id": graph.Num(3), "providers": graph.Expr("{ aws = aws.west }")}), nil},
		"null for a variable": {set(values{"anything": graph.Literal(nil)}), nil},
		"missing":             {set(values{"vpc_id": graph.Unset()}), []string{"vpc_id: needs a value"}},
		"unknown":             {set(values{"bogus": graph.Num(1)}), []string{`bogus: module.net has no argument "bogus"`}},
		"wrong type":          {set(values{"subnet_ids": graph.Str("x")}), []string{"subnet_ids: wrong type"}},
		"inside an object":    {set(values{"rules": graph.Literal(map[string]any{"a": map[string]any{"open": true}})}), []string{`rules: "port"`}},
		"not a block":         {mod(func(n *graph.Node) { n.Blocks = blocks{"subnet_ids": {{}}} }), []string{"subnet_ids: not a block"}},
		"version of a folder": {mod(func(n *graph.Node) { n.Version = "1.0.0" }), []string{"version: only modules from a registry"}},
		"bad version":         {mod(func(n *graph.Node) { n.Source, n.Version = "a/b/c", "latest" }), []string{"version: not a version constraint"}},
		"provider":            {mod(func(n *graph.Node) { n.Meta.Provider = "aws.west" }), []string{`provider: from "providers"`}},
		"raw":                 {mod(func(n *graph.Node) { n.Mode, n.Raw = graph.ModeRaw, "x = 1" }), nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := &graph.Project{Nodes: []graph.Node{tc.node}}
			schemas, _ := cache.LoadProject(p, base)
			expect(t, schemas.Validate(p), tc.want)
		})
	}

	t.Run("edges", func(t *testing.T) {
		other := set(nil)
		other.ID, other.Name = "other", "other"
		n := set(values{"vpc_id": graph.Unset()})
		for output, want := range map[string][]string{"vpc_id": nil, "all_ids[0]": nil, "subnet_ids": {`vpc_id: no output "subnet_ids"`}} {
			p := &graph.Project{Nodes: []graph.Node{n, other}, Edges: []graph.Edge{
				{ID: "e", Source: "n", Target: "other", Kind: graph.EdgeAttribute, SourceAttr: "vpc_id", TargetAttr: output}}}
			schemas, missing := cache.LoadProject(p, base)
			if len(missing) != 0 {
				t.Fatal(missing)
			}
			expect(t, schemas.Validate(p), want)
		}
	})
}

// An input and an output called the same can differ in type.
func TestModuleListsByDirection(t *testing.T) {
	list := &Type{Kind: TypeList, ElementType: &Type{Kind: TypeString}}
	n := graph.Node{Kind: graph.KindModule, Name: "m", Source: "./m"}
	s := ProjectSchemas{Modules: map[string]*ModuleSchema{moduleKey(n): {
		Inputs:  &Block{Attributes: []Attribute{{Name: "x", Type: &Type{Kind: TypeString}, Required: true}}},
		Outputs: []Attribute{{Name: "x", Type: list}, {Name: "open"}},
	}}}
	if isList, known := s.AttributeIsList(n, "x"); isList || !known {
		t.Error("the input is a string")
	}
	if isList, known := s.ReferenceIsList(n, "x"); !isList || !known {
		t.Error("the output is a list")
	}
	if _, known := s.ReferenceIsList(n, "open"); known {
		t.Error("nothing is known about an output without a type")
	}
}

func TestMissingProviderAlias(t *testing.T) {
	node := func(provider string) []graph.Node {
		return []graph.Node{{ID: "n", Kind: graph.KindResource, Type: "aws_vpc", Name: "n", Meta: graph.MetaArgs{Provider: provider}}}
	}
	providers := []graph.ProviderConfig{{Name: "aws"}, {Name: "aws", Alias: "west"}}
	expect(t, ProjectSchemas{}.Validate(&graph.Project{Providers: providers, Nodes: node("aws.west")}), nil)
	expect(t, ProjectSchemas{}.Validate(&graph.Project{Nodes: node("google-beta")}), nil)
	expect(t, ProjectSchemas{}.Validate(&graph.Project{Providers: providers, Nodes: node("aws.east")}), []string{`provider: alias "east"`})
	// A module can be handed configurations it does not define.
	expect(t, ProjectSchemas{}.Validate(&graph.Project{Nodes: node("aws.east"), Extras: []graph.Extra{
		{ID: "x", HCL: "terraform {\n required_providers {\n aws = { source = \"hashicorp/aws\", configuration_aliases = [aws.east] }\n }\n}"}}}), nil)
}

func TestFetchModule(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform is not installed")
	}
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &Fetcher{Cache: cache}
	// An absolute path is installed like any remote source, without a network.
	source := filepath.ToSlash(writeModule(t, filepath.Join(t.TempDir(), "net"), map[string]string{"main.tf": networkModule}))
	if _, err := cache.Module(source, "", ""); !errors.Is(err, ErrNotCached) {
		t.Fatalf("want ErrNotCached, got %v", err)
	}
	if _, err := f.FetchModule(context.Background(), source, ""); err != nil {
		t.Fatal(err)
	}
	m, err := cache.Module(source, "", "")
	if err != nil || len(m.Outputs) != 8 {
		t.Errorf("got %+v, %v", m, err)
	}

	for _, bad := range [][2]string{{"", ""}, {"./net", ""}, {source, "1.0.0"}} {
		if _, err := f.FetchModule(context.Background(), bad[0], bad[1]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}
