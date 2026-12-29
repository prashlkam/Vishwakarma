package hclimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

func generate(t *testing.T, p *graph.Project) map[string][]byte {
	t.Helper()
	result, err := codegen.Generate(p, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range result.Files {
		out[f.Name] = f.Content
	}
	return out
}

func importFiles(t *testing.T, files map[string]string) *Result {
	t.Helper()
	contents := map[string][]byte{}
	for name, s := range files {
		contents[name] = []byte(s)
	}
	res, err := Files(contents, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func node(t *testing.T, p *graph.Project, addr string) graph.Node {
	t.Helper()
	for _, n := range p.Nodes {
		if n.Address() == addr {
			return n
		}
	}
	t.Fatalf("%s was not imported", addr)
	return graph.Node{}
}

// Exporting, importing, and exporting again must not change a byte.
func TestExamplesRoundTrip(t *testing.T) {
	examples, err := filepath.Glob(filepath.Join("..", "..", "examples", "*.json"))
	if err != nil || len(examples) == 0 {
		t.Fatalf("no examples found: %v", err)
	}
	for _, path := range examples {
		t.Run(filepath.Base(path), func(t *testing.T) {
			p, err := graph.LoadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			first := generate(t, p)
			res, err := Files(first, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Notes) != 0 {
				t.Errorf("unexpected notes: %v", res.Notes)
			}
			second := generate(t, res.Project)
			if len(first) != len(second) {
				t.Errorf("%d files became %d", len(first), len(second))
			}
			for file, want := range first {
				if string(second[file]) != string(want) {
					t.Errorf("%s changed\n--- first ---\n%s\n--- second ---\n%s", file, want, second[file])
				}
			}
		})
	}
}

const handwritten = `# About the project.

terraform {
  required_version = ">= 1.5"
  required_providers {
    aws    = { source = "hashicorp/aws", version = "~> 6.0" }
    random = "~> 3.0"
  }
  cloud {
    organization = "acme"
  }
}

provider "aws" {
  region = var.region # where we live
  assume_role {
    role_arn = "arn:x"
  }
}

provider "aws" {
  alias  = "west"
  region = "us-west-2"
}

variable "region" { type = string }

variable "size" {
  type = object({
    min = number # at least one
  })
  validation {
    condition     = var.size.min > 0
    error_message = "Too small."
  }
}

locals { b = 1 + 2 }
locals {
  a = "x"
}

# The network.
# Everything lives here.
resource "aws_vpc" "main" {
  tags       = { Name = "main", Env = "prod" }
  cidr_block = "10.0.0.0/16"
}

resource "aws_subnet" "many" {
  count      = 2
  vpc_id     = aws_vpc.main.id
  cidr_block = cidrsubnet(aws_vpc.main.cidr_block, 8, count.index)
}

resource "aws_subnet" "keyed" {
  for_each = toset(["a"])
  provider = aws.west
  vpc_id   = aws_vpc.main.id
}

resource "aws_subnet" "one" { vpc_id = aws_vpc.main.id }

resource "aws_lb" "list" {
  subnets = [
    aws_subnet.one.id,
    aws_subnet.many[0].id,
  ]
  security_groups = [module.sg.id]
}

resource "aws_lb" "splat" {
  subnets = aws_subnet.many[*].id
  name    = aws_subnet.keyed["a"].id
}

resource "aws_iam_policy" "p" {
  policy = <<-EOT
    {
      "a": "${var.region}"
    }
  EOT
  depends_on = [aws_vpc.main, module.sg]
}

resource "aws_instance" "web" {
  subnet_id = aws_subnet.many[count.index].id
  count     = 2
  ami       = "x"
  # inner comment
  root_block_device {
    volume_size = 10
  }
  provisioner "local-exec" {
    command = "echo hi"
  }
  lifecycle {
    ignore_changes = [ami, tags["x"]]
  }
}

resource "aws_instance" "checked" {
  lifecycle {
    precondition {
      condition     = true
      error_message = "no"
    }
  }
}

resource "aws_security_group" "dyn" {
  name = "x"
  # one rule per port
  dynamic "ingress" {
    for_each = [1]
    content {
      from_port = ingress.value
    }
  }
}

module "sg" {
  source  = "acme/sg/aws"
  version = "1.0"
  vpc     = aws_vpc.main.id
}

output "id" {
  value = aws_vpc.main.id
}

output "guarded" {
  value = 1
  precondition {
    condition     = true
    error_message = "no"
  }
}

moved {
  from = aws_vpc.old
  to   = aws_vpc.main
}
`

func TestHandwrittenConfiguration(t *testing.T) {
	res := importFiles(t, map[string]string{"main.tf": handwritten})
	p := res.Project

	edges := map[string]string{}
	for _, e := range p.Edges {
		s, _ := p.NodeByID(e.Source)
		g, _ := p.NodeByID(e.Target)
		edges[s.Address()+"."+e.SourceAttr] += "(" + g.Address() + "|" + e.TargetInstance + "|" + e.TargetAttr + ")"
	}
	for from, want := range map[string]string{
		"aws_subnet.many.vpc_id":     "(aws_vpc.main||id)",
		"aws_subnet.one.vpc_id":      "(aws_vpc.main||id)",
		"aws_lb.list.subnets":        "(aws_subnet.one||id)(aws_subnet.many|0|id)",
		"aws_lb.splat.subnets":       "(aws_subnet.many|*|id)",
		"aws_lb.splat.name":          `(aws_subnet.keyed|"a"|id)`,
		"aws_instance.web.subnet_id": "(aws_subnet.many|count.index|id)",
		"module.sg.vpc":              "(aws_vpc.main||id)",
		"aws_iam_policy.p.":          "(aws_vpc.main||)(module.sg||)",
	} {
		if edges[from] != want {
			t.Errorf("edges for %s = %s, want %s", from, edges[from], want)
		}
	}

	vpc := node(t, p, "aws_vpc.main")
	if vpc.Comment != "The network.\nEverything lives here." {
		t.Errorf("comment = %q", vpc.Comment)
	}
	if vpc.Attributes["tags"].Kind != graph.ValueLiteral {
		t.Errorf("tags should be a literal, got %+v", vpc.Attributes["tags"])
	}
	if n := node(t, p, "aws_subnet.keyed"); n.Meta.Provider != "aws.west" || n.Meta.ForEach == nil {
		t.Errorf("meta-arguments lost: %+v", n.Meta)
	}
	if n := node(t, p, "aws_instance.web"); n.Mode != graph.ModeForm || n.Meta.Lifecycle == nil || len(n.Blocks["provisioner"]) != 1 {
		t.Errorf("aws_instance.web: %+v", n)
	}
	if n := node(t, p, "aws_instance.checked"); len(n.Blocks["lifecycle"]) != 1 {
		t.Errorf("precondition lost: %+v", n)
	}
	if n := node(t, p, "aws_security_group.dyn"); n.Mode != graph.ModeRaw || !strings.Contains(n.Raw, "# one rule per port") {
		t.Errorf("a dynamic block should stay raw, comments included: %+v", n)
	}
	if len(p.Providers) != 3 || p.Providers[0].Version != "~> 6.0" || len(p.Providers[0].Blocks["assume_role"]) != 1 || p.Providers[2].Source != "hashicorp/random" {
		t.Errorf("providers = %+v", p.Providers)
	}

	// What has no model is kept word for word.
	var extras strings.Builder
	for _, x := range p.Extras {
		extras.WriteString(x.HCL)
	}
	for _, want := range []string{"moved {", `organization = "acme"`, `variable "size"`, "# at least one", `output "guarded"`} {
		if !strings.Contains(extras.String(), want) {
			t.Errorf("%q was not kept", want)
		}
	}

	// And what is lost is reported.
	var notes []string
	for _, n := range res.Notes {
		notes = append(notes, n.String())
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{"# About the project.", "# where we live", "# inner comment"} {
		if !strings.Contains(all, want) {
			t.Errorf("no note about %q in:\n%s", want, all)
		}
	}
	if len(notes) != 3 {
		t.Errorf("want 3 notes, got:\n%s", all)
	}

	// Going around again changes nothing further.
	once := generate(t, p)
	again, err := Files(once, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range once {
		if got := generate(t, again.Project)[name]; string(got) != string(want) {
			t.Errorf("%s is not stable:\n%s\n---\n%s", name, want, got)
		}
	}
}

func TestFilesBecomeGroups(t *testing.T) {
	res := importFiles(t, map[string]string{
		"network.tf": "resource \"a_b\" \"x\" {}\n",
		"outputs.tf": "resource \"a_b\" \"y\" {}\n",
		"main.tf":    "resource \"a_b\" \"z\" {}\n",
	})
	p := res.Project
	if len(p.Groups) != 1 || p.Groups[0].File != "network.tf" || node(t, p, "a_b.x").GroupID != p.Groups[0].ID {
		t.Errorf("groups = %+v", p.Groups)
	}
	if node(t, p, "a_b.x").Position.Y <= node(t, p, "a_b.y").Position.Y {
		t.Error("files should not share a band on the canvas")
	}
	if node(t, p, "a_b.y").GroupID != "" || len(res.Notes) != 1 || res.Notes[0].File != "outputs.tf" {
		t.Errorf("a resource in a reserved file should move to main.tf with a note: %v", res.Notes)
	}
}

func TestImportErrors(t *testing.T) {
	for name, src := range map[string]string{
		"syntax":    "resource \"a_b\" \"x\" {",
		"duplicate": "resource \"a_b\" \"x\" {}\nresource \"a_b\" \"x\" {}\n",
		"attribute": "x = 1\n",
	} {
		if _, err := Files(map[string][]byte{"main.tf": []byte(src)}, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dir := t.TempDir()
	if _, err := Dir(dir, nil); err == nil {
		t.Error("an empty directory was accepted")
	}
	for name, s := range map[string]string{"main.tf": "locals {}\n", "x_override.tf": "bad {", "y.tf.json": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Dir(dir, nil)
	if err != nil || len(res.Notes) != 2 || len(res.Contents) != 1 {
		t.Errorf("skipped files should be noted: %v, %+v", err, res)
	}
}

func TestConversion(t *testing.T) {
	res := importFiles(t, map[string]string{"main.tf": `
resource "aws_vpc" "v" {}
resource "aws_subnet" "s" {
  count      = 1
  vpc_id     = aws_vpc.v.id
  cidr_block = "10.0.0.0/24"
  timeouts {
    create = "1m"
  }
  depends_on = [aws_vpc.v]
}
`})
	p := res.Project
	id := node(t, p, "aws_subnet.s").ID
	before := generate(t, p)["main.tf"]

	raw, err := ToRaw(p, id, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if n := node(t, raw, "aws_subnet.s"); n.Mode != graph.ModeRaw || !strings.Contains(n.Raw, "vpc_id     = aws_vpc.v.id") || strings.Contains(n.Raw, "count") {
		t.Errorf("raw body:\n%s", n.Raw)
	}
	if len(raw.Edges) != 1 || raw.Edges[0].Kind != graph.EdgeDependsOn {
		t.Errorf("only the depends_on edge should remain: %+v", raw.Edges)
	}

	form, err := ToForm(raw, id, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(form.Edges) != 2 {
		t.Errorf("the reference should be an edge again: %+v", form.Edges)
	}
	if after := generate(t, form)["main.tf"]; string(after) != string(before) {
		t.Errorf("raw and back changed the output:\n%s\n---\n%s", before, after)
	}

	for reason, body := range map[string]string{
		"comment":       "a = 1 # why",
		"dynamic block": "dynamic \"x\" {\n  for_each = []\n  content {}\n}",
		"syntax error":  "a = ",
	} {
		bad := clone(raw)
		n, _ := bad.NodeByID(id)
		n.Raw = body
		if _, err := ToForm(bad, id, codegen.Options{}); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("want a refusal mentioning %q, got %v", reason, err)
		}
	}
}

func TestCheckRaw(t *testing.T) {
	if got := CheckRaw("a = 1\n"); len(got) != 0 {
		t.Errorf("valid body reported: %v", got)
	}
	if got := CheckRaw("a = 1\nb = = 2\n"); len(got) == 0 || got[0].Line != 2 {
		t.Errorf("want an error on line 2, got %v", got)
	}
}

// With schemas at hand, an import has to come out the same as without: what an
// edge would change, or could not express, stays an expression.
func TestImportWithSchemas(t *testing.T) {
	list := &schema.Type{Kind: schema.TypeList, ElementType: &schema.Type{Kind: schema.TypeString}}
	str := &schema.Type{Kind: schema.TypeString}
	schemas := schema.ProjectSchemas{Providers: map[string]*schema.ProviderSchema{"x": {Resources: map[string]*schema.ResourceSchema{
		"x_a": {Block: &schema.Block{Attributes: []schema.Attribute{
			{Name: "one", Type: str, Optional: true}, {Name: "many", Type: list, Optional: true}, {Name: "ids", Type: list, Computed: true}}}},
	}}}}
	src := `module "m" {
  source  = "acme/m/x"
  version = "~> 1.0"
}
resource "x_a" "a" {
  many = module.m.unknown
}
resource "x_a" "b" {
  many = x_a.a.ids
}
resource "x_a" "wrong" {
  one = x_a.a.ids
}
`
	var seen []string
	res, err := Files(map[string][]byte{"main.tf": []byte(src)}, func(p *graph.Project) codegen.Options {
		for _, n := range p.Nodes {
			seen = append(seen, n.Address()+n.Source+n.Version)
		}
		return codegen.Options{Ordering: schemas, Typing: schemas}
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, " ") != "module.macme/m/x~> 1.0 x_a.a x_a.b x_a.wrong" {
		t.Errorf("the nodes should be known when schemas are loaded, got %v", seen)
	}
	if n := node(t, res.Project, "module.m"); n.Version != "~> 1.0" || len(n.Attributes) != 0 {
		t.Errorf("version not read: %+v", n)
	}
	if len(res.Project.Edges) != 1 || res.Project.Edges[0].SourceAttr != "many" {
		t.Errorf("only b's reference is safe as an edge: %+v", res.Project.Edges)
	}
	for addr, want := range map[string]string{"x_a.a": "many", "x_a.wrong": "one"} {
		if !node(t, res.Project, addr).Attributes[want].IsSet() {
			t.Errorf("%s lost %q", addr, want)
		}
	}
}
