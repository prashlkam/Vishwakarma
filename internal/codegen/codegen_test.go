package codegen

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
)

var update = flag.Bool("update", false, "rewrite golden files")

// TestGolden pins the full output of the example projects. This is the
// regression net for output quality: any change that makes generated HCL uglier
// shows up here as a diff a human has to look at and approve.
//
// The examples are also verified against real Terraform, by
// scripts/conformance.sh.
func TestGolden(t *testing.T) {
	// Every example, so that one cannot be added without its golden files.
	examples, err := filepath.Glob(filepath.Join("..", "..", "examples", "*.json"))
	if err != nil || len(examples) == 0 {
		t.Fatalf("no examples found: %v", err)
	}

	for _, path := range examples {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		t.Run(name, func(t *testing.T) {
			p, err := graph.LoadFile(path)
			if err != nil {
				t.Fatalf("loading example: %v", err)
			}

			result, err := Generate(p, Options{})
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if len(result.Warnings) != 0 {
				t.Errorf("unexpected warnings: %+v", result.Warnings)
			}

			goldenDir := filepath.Join("testdata", name)
			if *update {
				if err := os.RemoveAll(goldenDir); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(goldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			for _, f := range result.Files {
				golden := filepath.Join(goldenDir, f.Name)
				if *update {
					if err := os.WriteFile(golden, f.Content, 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("reading golden %s (run: go test ./internal/codegen -update): %v", golden, err)
				}
				if !bytes.Equal(want, f.Content) {
					t.Errorf("%s differs from golden\n--- want ---\n%s\n--- got ---\n%s", f.Name, want, f.Content)
				}
			}

			if !*update {
				entries, err := os.ReadDir(goldenDir)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != len(result.Files) {
					t.Errorf("generated %d files, golden dir has %d", len(result.Files), len(entries))
				}
			}
		})
	}
}

// Generation must be deterministic: the same document renders byte-identically
// every time, or the tool is useless in code review.
func TestGenerateIsDeterministic(t *testing.T) {
	p, err := graph.LoadFile(filepath.Join("..", "..", "examples", "three-tier-vpc.json"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := Generate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		next, err := Generate(p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(next.Files) != len(first.Files) {
			t.Fatalf("run %d produced %d files, first produced %d", i, len(next.Files), len(first.Files))
		}
		for j := range next.Files {
			if next.Files[j].Name != first.Files[j].Name {
				t.Fatalf("run %d: file %d is %s, want %s", i, j, next.Files[j].Name, first.Files[j].Name)
			}
			if !bytes.Equal(next.Files[j].Content, first.Files[j].Content) {
				t.Fatalf("run %d: %s is not byte-identical to the first run", i, next.Files[j].Name)
			}
		}
	}
}

// The failure this guards against is the defining bug of naive HCL generators:
// emitting a reference as a quoted string. It passes terraform validate and is
// completely wrong, so it must be caught here.
func TestReferencesAreNotQuoted(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "vpc", Kind: graph.KindResource, Type: "aws_vpc", Name: "main",
				Attributes: map[string]graph.Value{"cidr_block": graph.Str("10.0.0.0/16")}},
			{ID: "subnet", Kind: graph.KindResource, Type: "aws_subnet", Name: "public",
				Attributes: map[string]graph.Value{"cidr_block": graph.Str("10.0.1.0/24")}},
		},
		Edges: []graph.Edge{
			{ID: "e1", Source: "subnet", Target: "vpc", Kind: graph.EdgeAttribute, SourceAttr: "vpc_id", TargetAttr: "id"},
		},
	}

	got := generateMain(t, p)
	flat := collapseSpaces(got)
	if !strings.Contains(flat, "vpc_id = aws_vpc.main.id") {
		t.Errorf("missing unquoted reference in:\n%s", got)
	}
	if strings.Contains(got, `"aws_vpc.main.id"`) {
		t.Errorf("reference was emitted as a quoted string in:\n%s", got)
	}
	// Literals, by contrast, must stay quoted.
	if !strings.Contains(flat, `cidr_block = "10.0.0.0/16"`) {
		t.Errorf("string literal lost its quotes in:\n%s", got)
	}
}

func TestValueKindsRenderCorrectly(t *testing.T) {
	nullable := false
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{{
			ID: "n", Kind: graph.KindResource, Type: "aws_instance", Name: "web",
			Attributes: map[string]graph.Value{
				"ami":           graph.Var("ami_id"),
				"count_probe":   graph.Num(3),
				"monitoring":    graph.Bool(true),
				"tags":          graph.Literal(map[string]string{"Name": "web"}),
				"subnet_id":     graph.Ref("aws_subnet", "public", "id"),
				"user_data":     graph.Expr("file(\"${path.module}/init.sh\")"),
				"never_emitted": graph.Unset(),
			},
		}},
		Variables: []graph.Variable{{Name: "ami_id", Type: "string", Nullable: &nullable}},
	}

	got := generateMain(t, p)
	// Compare with alignment padding collapsed: column alignment is hclwrite's
	// business and is already pinned by the golden test.
	flat := collapseSpaces(got)
	for _, want := range []string{
		"ami = var.ami_id",
		"count_probe = 3",
		"monitoring = true",
		"subnet_id = aws_subnet.public.id",
		`user_data = file("${path.module}/init.sh")`,
		`Name = "web"`,
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "never_emitted") {
		t.Errorf("unset attribute was emitted in:\n%s", got)
	}
}

// collapseSpaces squeezes runs of spaces so assertions can ignore the column
// alignment hclwrite applies.
func collapseSpaces(s string) string {
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	return s
}

// Dependencies must precede dependents, so generated files read the way a
// person would write them.
func TestTopologicalOrdering(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "c", Kind: graph.KindResource, Type: "aws_instance", Name: "web"},
			{ID: "b", Kind: graph.KindResource, Type: "aws_subnet", Name: "public"},
			{ID: "a", Kind: graph.KindResource, Type: "aws_vpc", Name: "main"},
		},
		Edges: []graph.Edge{
			{ID: "e1", Source: "b", Target: "a", Kind: graph.EdgeAttribute, SourceAttr: "vpc_id", TargetAttr: "id"},
			{ID: "e2", Source: "c", Target: "b", Kind: graph.EdgeAttribute, SourceAttr: "subnet_id", TargetAttr: "id"},
		},
	}

	got := generateMain(t, p)
	vpc := strings.Index(got, `resource "aws_vpc"`)
	subnet := strings.Index(got, `resource "aws_subnet"`)
	instance := strings.Index(got, `resource "aws_instance"`)
	if !(vpc < subnet && subnet < instance) {
		t.Errorf("wrong order (vpc=%d subnet=%d instance=%d):\n%s", vpc, subnet, instance, got)
	}
}

// A reference typed inside an expression still has to order the output, which
// is why expressions are parsed rather than treated as opaque text.
func TestExpressionReferencesAffectOrdering(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "sub", Kind: graph.KindResource, Type: "aws_subnet", Name: "public",
				Attributes: map[string]graph.Value{
					"availability_zone": graph.Expr("data.aws_availability_zones.available.names[0]"),
				}},
			{ID: "azs", Kind: graph.KindData, Type: "aws_availability_zones", Name: "available"},
		},
	}

	got := generateMain(t, p)
	if data, subnet := strings.Index(got, "data "), strings.Index(got, `resource "aws_subnet"`); data > subnet {
		t.Errorf("data source should precede the subnet referencing it:\n%s", got)
	}
}

func TestCycleIsRejected(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "a", Kind: graph.KindResource, Type: "aws_vpc", Name: "a"},
			{ID: "b", Kind: graph.KindResource, Type: "aws_vpc", Name: "b"},
		},
		Edges: []graph.Edge{
			{ID: "e1", Source: "a", Target: "b", Kind: graph.EdgeAttribute, SourceAttr: "x", TargetAttr: "id"},
			{ID: "e2", Source: "b", Target: "a", Kind: graph.EdgeAttribute, SourceAttr: "y", TargetAttr: "id"},
		},
	}
	if _, err := Generate(p, Options{}); err == nil {
		t.Error("want cycle error, got nil")
	} else if !strings.Contains(err.Error(), "cycle") {
		t.Errorf("want cycle error, got %v", err)
	}
}

// Raw mode must pass the user's HCL through untouched apart from indentation,
// including constructs the form model cannot represent.
func TestRawModePreservesBody(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "vpc", Kind: graph.KindResource, Type: "aws_vpc", Name: "main",
				Attributes: map[string]graph.Value{"cidr_block": graph.Str("10.0.0.0/16")}},
			{ID: "sg", Kind: graph.KindResource, Type: "aws_security_group", Name: "web",
				Mode: graph.ModeRaw,
				Raw: `name   = "web"
vpc_id = aws_vpc.main.id

dynamic "ingress" {
  for_each = var.ports
  content {
    from_port = ingress.value
    to_port   = ingress.value
    protocol  = "tcp"
  }
}`,
				Meta: graph.MetaArgs{DependsOn: []string{"vpc"}},
			},
		},
	}

	got := generateMain(t, p)
	for _, want := range []string{`dynamic "ingress"`, "for_each = var.ports", "depends_on = [aws_vpc.main]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in raw-mode output:\n%s", want, got)
		}
	}
}

// An attribute edge out of a raw node cannot be honoured without fighting the
// user's own HCL, so it must warn rather than silently vanish.
func TestRawModeAttributeEdgeWarns(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{
			{ID: "vpc", Kind: graph.KindResource, Type: "aws_vpc", Name: "main"},
			{ID: "sg", Kind: graph.KindResource, Type: "aws_security_group", Name: "web",
				Mode: graph.ModeRaw, Raw: `name = "web"`},
		},
		Edges: []graph.Edge{
			{ID: "e1", Source: "sg", Target: "vpc", Kind: graph.EdgeAttribute, SourceAttr: "vpc_id", TargetAttr: "id"},
		},
	}

	result, err := Generate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("want 1 warning, got %d: %+v", len(result.Warnings), result.Warnings)
	}
	if result.Warnings[0].NodeID != "sg" {
		t.Errorf("warning attributed to %q, want \"sg\"", result.Warnings[0].NodeID)
	}
}

// The source map is what lets a terraform diagnostic land on the right canvas
// node, so the recorded span must actually bracket the node's block.
func TestSourceMapSpansAreAccurate(t *testing.T) {
	p, err := graph.LoadFile(filepath.Join("..", "..", "examples", "three-tier-vpc.json"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Generate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}

	for _, n := range p.Nodes {
		span, ok := result.SourceMap.Nodes[n.ID]
		if !ok {
			t.Errorf("node %s missing from source map", n.ID)
			continue
		}
		f, ok := result.FileByName(span.File)
		if !ok {
			t.Errorf("node %s maps to unknown file %s", n.ID, span.File)
			continue
		}
		lines := strings.Split(string(f.Content), "\n")
		if span.StartLine < 1 || span.EndLine > len(lines) {
			t.Errorf("node %s span %d-%d out of range for %s (%d lines)", n.ID, span.StartLine, span.EndLine, span.File, len(lines))
			continue
		}
		// Spans are 1-indexed.
		first := lines[span.StartLine-1]
		if !strings.Contains(first, `"`+n.Name+`"`) {
			t.Errorf("node %s: line %d of %s is %q, expected the block header", n.ID, span.StartLine, span.File, first)
		}
		last := strings.TrimSpace(lines[span.EndLine-1])
		if last != "}" {
			t.Errorf("node %s: line %d of %s is %q, expected a closing brace", n.ID, span.EndLine, span.File, last)
		}
	}
}

func TestSingleFileMode(t *testing.T) {
	p, err := graph.LoadFile(filepath.Join("..", "..", "examples", "three-tier-vpc.json"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Generate(p, Options{SingleFile: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || result.Files[0].Name != FileMain {
		names := make([]string, len(result.Files))
		for i, f := range result.Files {
			names[i] = f.Name
		}
		t.Fatalf("SingleFile produced %v, want just %s", names, FileMain)
	}
}

// Grouping is the user's control over file layout, so it must actually route.
func TestGroupsRouteToFiles(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Groups: []graph.Group{
			{ID: "g1", Name: "networking"},
			{ID: "g2", Name: "Data Stores", File: "data-stores.tf"},
		},
		Nodes: []graph.Node{
			{ID: "a", Kind: graph.KindResource, Type: "aws_vpc", Name: "main", GroupID: "g1"},
			{ID: "b", Kind: graph.KindResource, Type: "aws_s3_bucket", Name: "assets", GroupID: "g2"},
			{ID: "c", Kind: graph.KindResource, Type: "aws_iam_role", Name: "app"},
		},
	}
	result, err := Generate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "networking.tf", "b": "data-stores.tf", "c": FileMain}
	for id, file := range want {
		if got := result.SourceMap.Nodes[id].File; got != file {
			t.Errorf("node %s landed in %s, want %s", id, got, file)
		}
	}
}

func TestOrderAttributesPrefersCanonicalOrder(t *testing.T) {
	attrs := map[string]graph.Value{
		"zebra":      graph.Str("z"),
		"cidr_block": graph.Str("c"),
		"apple":      graph.Str("a"),
		"tags":       graph.Str("t"),
		"skipped":    graph.Unset(),
	}
	got := orderAttributes(attrs, []string{"cidr_block", "tags", "absent"})
	want := []string{"cidr_block", "tags", "apple", "zebra"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestInvalidExpressionIsRejected(t *testing.T) {
	p := &graph.Project{
		Version: 1,
		Nodes: []graph.Node{{
			ID: "n", Kind: graph.KindResource, Type: "aws_vpc", Name: "main",
			Attributes: map[string]graph.Value{"cidr_block": graph.Expr("this is ( not valid")},
		}},
	}
	if _, err := Generate(p, Options{}); err == nil {
		t.Error("want parse error for malformed expression, got nil")
	}
}

// generateMain renders a project and returns main.tf as a string.
func generateMain(t *testing.T, p *graph.Project) string {
	t.Helper()
	result, err := Generate(p, Options{SingleFile: true})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	f, ok := result.FileByName(FileMain)
	if !ok {
		t.Fatalf("no %s in output", FileMain)
	}
	return string(f.Content)
}
