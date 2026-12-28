package tfcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/tfexec"
)

// These tests run the real terraform. They only use terraform_data, which is
// built in, so nothing is downloaded.
func newChecker(t *testing.T) *Checker {
	t.Helper()
	if _, err := tfexec.Lookup(); err != nil {
		t.Skip("terraform is not installed")
	}
	return &Checker{Dir: t.TempDir()}
}

func check(t *testing.T, c *Checker, p *graph.Project, baseDir string) []Diagnostic {
	t.Helper()
	diags, err := c.Check(context.Background(), p, codegen.Options{}, baseDir)
	if err != nil {
		t.Fatal(err)
	}
	return diags
}

func data(id string, attrs map[string]graph.Value) graph.Node {
	return graph.Node{ID: id, Kind: graph.KindResource, Type: "terraform_data", Name: id, Attributes: attrs}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestErrorsLandOnTheirNodes(t *testing.T) {
	c := newChecker(t)
	bad := data("bad", map[string]graph.Value{"bogus": graph.Num(1)})
	bad.GroupID = "g" // a different file from the rest
	raw := data("raw", nil)
	raw.Mode, raw.Raw = graph.ModeRaw, "input = 1\n\nnonsense = 2"

	diags := check(t, c, &graph.Project{
		Groups:  []graph.Group{{ID: "g", Name: "storage"}},
		Nodes:   []graph.Node{data("good", map[string]graph.Value{"input": graph.Str("x")}), bad, raw},
		Outputs: []graph.Output{{Name: "o", Value: graph.Ref("terraform_data", "gone", "id")}},
	}, t.TempDir())

	byNode := map[string]Diagnostic{}
	for _, d := range diags {
		if d.Severity != SeverityError {
			t.Errorf("unexpected severity in %+v", d)
		}
		byNode[d.NodeID] = d
	}
	if len(diags) != 3 {
		t.Fatalf("want 3 diagnostics, got %+v", diags)
	}
	if d := byNode["bad"]; d.File != "storage.tf" || d.Address != "terraform_data.bad" || !strings.Contains(d.Detail, "bogus") {
		t.Errorf("bad: %+v", d)
	}
	if d := byNode["raw"]; !strings.Contains(d.Detail, "nonsense") {
		t.Errorf("raw: %+v", d)
	}
	// Not a node's problem, but it must still be reported.
	if d := byNode[""]; d.File != "outputs.tf" || d.Line == 0 {
		t.Errorf("output: %+v", d)
	}
}

func TestValidProjectHasNoDiagnostics(t *testing.T) {
	c := newChecker(t)
	if diags := check(t, c, &graph.Project{Nodes: []graph.Node{data("a", nil)}}, t.TempDir()); len(diags) != 0 {
		t.Errorf("want none, got %+v", diags)
	}
}

// Generated code refers to things beside it, which must resolve even though the
// check runs elsewhere — and running it must leave that directory alone.
func TestReferencesResolveAgainstBaseDir(t *testing.T) {
	c := newChecker(t)
	root := t.TempDir()
	base := filepath.Join(root, "project")
	writeFile(t, filepath.Join(base, "init.sh"), "echo hi")
	writeFile(t, filepath.Join(base, "stale.tf"), "this is not valid HCL")
	writeFile(t, filepath.Join(base, "mod", "main.tf"), "module \"inner\" {\n  source = \"../../shared\"\n}\n")
	writeFile(t, filepath.Join(root, "shared", "main.tf"), "variable \"x\" {\n  default = 1\n}\n")

	module := func(id, source string) graph.Node {
		return graph.Node{ID: id, Kind: graph.KindModule, Name: id, Source: source}
	}
	p := &graph.Project{Nodes: []graph.Node{
		data("script", map[string]graph.Value{"input": graph.Expr(`file("${path.module}/init.sh")`)}),
		module("child", "./mod"), module("sibling", "../shared"),
	}}
	if diags := check(t, c, p, base); len(diags) != 0 {
		t.Errorf("want none, got %+v", diags)
	}
	if p.Nodes[1].Source != "./mod" {
		t.Errorf("the project was modified: source is %q", p.Nodes[1].Source)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Errorf("project directory changed: %v", entries)
	}

	// The second run clears the first one's links, not what they point to.
	check(t, c, &graph.Project{Nodes: []graph.Node{data("a", nil)}}, t.TempDir())
	if _, err := os.Stat(filepath.Join(base, "mod", "main.tf")); err != nil {
		t.Errorf("clearing the workspace removed project files: %v", err)
	}
}

func TestModuleProblemsLandOnTheModuleNode(t *testing.T) {
	c := newChecker(t)
	base := t.TempDir()
	writeFile(t, filepath.Join(base, "mod", "main.tf"), "resource \"terraform_data\" \"in\" {\n  nope = 1\n}\n")
	p := func(source string) *graph.Project {
		return &graph.Project{Nodes: []graph.Node{
			data("a", nil), {ID: "m", Kind: graph.KindModule, Name: "net", Source: source},
		}}
	}

	for _, source := range []string{"./mod", "./missing"} {
		diags := check(t, c, p(source), base)
		if len(diags) != 1 || diags[0].NodeID != "m" || diags[0].Address != "module.net" {
			t.Errorf("%s: want one diagnostic on m, got %+v", source, diags)
		}
	}
	diags := check(t, c, p("./mod"), base)
	if want := filepath.Join(realPath(base), "mod", "main.tf"); diags[0].File != want || diags[0].Line != 2 {
		t.Errorf("reported at %s:%d, want %s:2", diags[0].File, diags[0].Line, want)
	}
}

// Providers are huge, so they must survive between runs, and must not pile up
// once the pins change.
func TestWorkspaceReuse(t *testing.T) {
	root := t.TempDir()
	open := func(version string) *workspace {
		t.Helper()
		ws, err := openWorkspace(root, providerKey(&graph.Project{Providers: []graph.ProviderConfig{
			{Name: "aws", Source: "hashicorp/aws", Version: version},
		}}))
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	ws := open("~> 5.0")
	if ws.reused {
		t.Error("a new workspace claims to be reused")
	}
	provider := filepath.Join(ws.dir, dataDir, "providers", "aws")
	writeFile(t, provider, "binary")
	writeFile(t, filepath.Join(ws.dir, "main.tf"), "old")

	if ws = open("~> 5.0"); !ws.reused {
		t.Error("unchanged pins did not reuse the workspace")
	}
	if _, err := os.Stat(provider); err != nil {
		t.Error("provider was discarded")
	}
	if _, err := os.Stat(filepath.Join(ws.dir, "main.tf")); err == nil {
		t.Error("the previous run's configuration was left behind")
	}

	if ws = open("~> 6.0"); ws.reused {
		t.Error("changed pins reused the workspace")
	}
	if _, err := os.Stat(provider); err == nil {
		t.Error("old provider was kept after the pins changed")
	}
}

func TestMapInit(t *testing.T) {
	p := &graph.Project{
		Providers: []graph.ProviderConfig{{Name: "aws", Source: "hashicorp/aws"}},
		Nodes: []graph.Node{
			{ID: "typo", Kind: graph.KindResource, Type: "awss_vpc", Name: "main"},
			{ID: "fine", Kind: graph.KindResource, Type: "aws_vpc", Name: "main"},
		},
	}
	m := newMapper(p, &codegen.SourceMap{}, t.TempDir(), t.TempDir())

	unknown := decodeInit([]byte(`{"type":"log"}
not json
{"type":"diagnostic","diagnostic":{"severity":"error","summary":"Failed to query available provider packages","detail":"Could not retrieve the list of available versions for provider hashicorp/awss: provider registry registry.terraform.io does not have a provider named registry.terraform.io/hashicorp/awss"}}`))
	if got := m.mapInit(unknown); len(got) != 1 || got[0].NodeID != "typo" {
		t.Errorf("want the misspelled node, got %+v", got)
	}

	offline := []tfDiagnostic{{Severity: "error", Detail: "Could not retrieve the list of available versions for provider hashicorp/awss: could not connect"}}
	if got := m.mapInit(offline); anyLocated(got) {
		t.Errorf("a network failure was blamed on a node: %+v", got)
	}
}

func TestDecodeValidateRejectsUnusableOutput(t *testing.T) {
	for _, raw := range []string{"", "Error: boom", "{}", `{"valid":false,"diagnostics":[]}`} {
		if _, err := decodeValidate([]byte(raw)); err == nil {
			t.Errorf("%q was accepted", raw)
		}
	}
}

func TestInstalledModuleMapsToItsNode(t *testing.T) {
	p := &graph.Project{Nodes: []graph.Node{{ID: "m", Kind: graph.KindModule, Name: "net", Source: "acme/net/aws"}}}
	m := newMapper(p, &codegen.SourceMap{}, t.TempDir(), t.TempDir())
	for _, dir := range []string{"net", "net.child", "net/modules/sub"} {
		if n, ok := m.nodeAt(".terraform/modules/"+dir+"/main.tf", 3); !ok || n.ID != "m" {
			t.Errorf("%s: not attributed to the module node", dir)
		}
	}
	if _, ok := m.nodeAt(".terraform/modules/network/main.tf", 3); ok {
		t.Error("another module was attributed to net")
	}
}

// A failed init must not cost the version lock, without which the installed
// providers cannot be used offline.
func TestFailedInitKeepsTheLock(t *testing.T) {
	c := newChecker(t)
	good := &graph.Project{Nodes: []graph.Node{data("a", nil)}}
	check(t, c, good, t.TempDir())

	ws := filepath.Join(c.Dir, "workspace")
	const lock = "# kept\n"
	writeFile(t, filepath.Join(ws, dataDir, "marker"), "")
	writeFile(t, filepath.Join(ws, lockName), lock)

	bad := &graph.Project{Nodes: []graph.Node{{ID: "m", Kind: graph.KindModule, Name: "m", Source: "not a valid source"}}}
	diags, err := c.Check(context.Background(), bad, codegen.Options{}, t.TempDir())
	if err == nil && len(diags) == 0 {
		t.Fatal("an invalid module source was accepted")
	}
	if got, err := os.ReadFile(filepath.Join(ws, lockName)); err != nil || string(got) != lock {
		t.Errorf("lock = %q, %v; want it restored", got, err)
	}
}

func TestInitKey(t *testing.T) {
	aws := graph.Node{ID: "v", Kind: graph.KindResource, Type: "aws_vpc", Name: "v"}
	base := initKey(&graph.Project{Nodes: []graph.Node{aws}})

	edited := aws
	edited.Attributes = map[string]graph.Value{"cidr_block": graph.Str("10.0.0.0/16")}
	if initKey(&graph.Project{Nodes: []graph.Node{edited}}) != base {
		t.Error("editing an attribute should not need another init")
	}

	raw := aws
	raw.Mode, raw.Raw = graph.ModeRaw, "provider = other"
	for name, p := range map[string]*graph.Project{
		"new provider": {Nodes: []graph.Node{aws, {ID: "r", Kind: graph.KindResource, Type: "random_id", Name: "r"}}},
		"new pin":      {Nodes: []graph.Node{aws}, Providers: []graph.ProviderConfig{{Name: "aws", Source: "hashicorp/aws"}}},
		"raw body":     {Nodes: []graph.Node{raw}},
	} {
		if initKey(p) == base {
			t.Errorf("%s: init would be skipped", name)
		}
	}
	if initKey(&graph.Project{Nodes: []graph.Node{{ID: "m", Kind: graph.KindModule, Name: "m", Source: "./m"}}}) != "" {
		t.Error("projects with modules must always init")
	}
}

// Windows usually does not allow links; copies have to do the same job.
func TestCopiesStandInForLinks(t *testing.T) {
	symlink = func(string, string) error { return errors.New("not allowed") }
	t.Cleanup(func() { symlink = os.Symlink })
	t.Run("files", TestReferencesResolveAgainstBaseDir)
	t.Run("modules", TestModuleProblemsLandOnTheModuleNode)
}
