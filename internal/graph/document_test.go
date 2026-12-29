package graph

import (
	"strings"
	"testing"
)

// Group files are written to disk, and documents can come from anywhere, so a
// name must never reach outside the output directory or replace a file codegen
// writes itself.
func TestGroupFileNames(t *testing.T) {
	cases := []struct {
		name  string
		group Group
		want  string // substring of the error; empty means valid
	}{
		{"plain", Group{File: "data-stores.tf"}, ""},
		{"derived from name", Group{Name: "Data Stores"}, ""},
		{"main is allowed", Group{File: "main.tf"}, ""},
		{"parent directory", Group{File: "../x.tf"}, "plain .tf file name"},
		{"absolute", Group{File: "/tmp/x.tf"}, "plain .tf file name"},
		{"subdirectory", Group{File: "sub/x.tf"}, "plain .tf file name"},
		{"windows separator", Group{File: `..\x.tf`}, "plain .tf file name"},
		{"trailing newline", Group{File: "x.tf\n"}, "plain .tf file name"},
		{"wrong extension", Group{File: "x.sh"}, "plain .tf file name"},
		{"hidden", Group{File: ".tf"}, "plain .tf file name"},
		{"reserved", Group{File: "providers.tf"}, "reserved"},
		{"reserved, other case", Group{File: "Outputs.tf"}, "reserved"},
		{"reserved via name", Group{Name: "Variables"}, "reserved"},
		{"override", Group{File: "network_override.tf"}, "override file"},
		{"main, other case", Group{File: "Main.tf"}, "only by case"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := tc.group
			g.ID = "g"
			if g.Name == "" {
				g.Name = "g"
			}
			checkErr(t, (&Project{Groups: []Group{g}}).Validate(), tc.want)
		})
	}
}

func TestGroupsMayShareAFileButNotDifferByCase(t *testing.T) {
	shared := &Project{Groups: []Group{{ID: "a", Name: "a", File: "net.tf"}, {ID: "b", Name: "b", File: "net.tf"}}}
	checkErr(t, shared.Validate(), "")

	clash := &Project{Groups: []Group{{ID: "a", Name: "a", File: "net.tf"}, {ID: "b", Name: "b", File: "Net.tf"}}}
	checkErr(t, clash.Validate(), "only by case")
}

// Version 1 accepted a provider on the node itself but never emitted it.
func TestLoadMigratesNodeProvider(t *testing.T) {
	const node = `{"version":%V,"terraform":{},"nodes":[{"id":"n","kind":"resource","type":"aws_vpc","name":"n","position":{"x":0,"y":0},%P}]}`
	doc := func(version, provider string) string {
		return strings.NewReplacer("%V", version, "%P", provider).Replace(node)
	}
	cases := []struct {
		name, doc, want, wantErr string
	}{
		{"moved into meta", doc("1", `"provider":"aws.west"`), "aws.west", ""},
		{"keeps other meta", doc("1", `"provider":"aws.west","meta":{"dependsOn":["x"]}`), "aws.west", ""},
		{"same in both", doc("1", `"provider":"aws.west","meta":{"provider":"aws.west"}`), "aws.west", ""},
		{"no version", doc("0", `"provider":"aws.west"`), "aws.west", ""},
		{"empty", doc("1", `"provider":""`), "", ""},
		{"conflict", doc("1", `"provider":"aws.west","meta":{"provider":"aws.east"}`), "", "conflicts"},
		{"rejected in version 2", doc("2", `"provider":"aws.west"`), "", "unknown field"},
		{"newer version", doc("4", `"meta":{}`), "", "newer than supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Load(strings.NewReader(tc.doc))
			checkErr(t, err, tc.wantErr)
			if err != nil {
				return
			}
			if got := p.Nodes[0].Meta.Provider; got != tc.want {
				t.Errorf("meta.provider = %q, want %q", got, tc.want)
			}
			if tc.name == "keeps other meta" && len(p.Nodes[0].Meta.DependsOn) != 1 {
				t.Error("migration dropped the rest of meta")
			}
			if p.Version != SchemaVersion {
				t.Errorf("version = %d, want %d", p.Version, SchemaVersion)
			}
		})
	}
}

// A module's version used to be stored among its inputs.
func TestLoadMigratesModuleVersion(t *testing.T) {
	const doc = `{"version":%V,"terraform":{},"nodes":[{"id":"n","kind":"%K","type":"t","name":"n","source":"a/b/c","position":{"x":0,"y":0},
		"attributes":{"version":%A,"cidr":{"kind":"literal","value":"x"}}}]}`
	for _, tc := range []struct{ name, version, kind, attr, want string }{
		{"module", "2", "module", `{"kind":"literal","value":"~> 5.0"}`, "~> 5.0"},
		{"from version 1", "1", "module", `{"kind":"literal","value":"~> 5.0"}`, "~> 5.0"},
		{"an expression has to stay", "2", "module", `{"kind":"variable","name":"v"}`, ""},
		{"a resource's own argument", "2", "resource", `{"kind":"literal","value":"8.0"}`, ""},
		{"current format", "3", "module", `{"kind":"literal","value":"~> 5.0"}`, ""},
	} {
		p, err := Load(strings.NewReader(strings.NewReplacer("%V", tc.version, "%K", tc.kind, "%A", tc.attr).Replace(doc)))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		n := p.Nodes[0]
		if _, kept := n.Attributes["version"]; n.Version != tc.want || kept != (tc.want == "") || !n.Attributes["cidr"].IsSet() {
			t.Errorf("%s: version %q, attributes %v", tc.name, n.Version, n.Attributes)
		}
	}
}

// A bare reference to a repeated node is invalid Terraform, and only the user
// knows which instance they meant.
func TestTargetInstanceValidation(t *testing.T) {
	two := Num(2)
	plain := Node{}
	counted := Node{Meta: MetaArgs{Count: &two}}
	rawForEach := Node{Mode: ModeRaw, Raw: "for_each = var.names\nbucket = each.key"}
	// for_each on a dynamic block repeats the block, not the resource.
	rawDynamic := Node{Mode: ModeRaw, Raw: "dynamic \"x\" {\n  for_each = var.names\n  content {}\n}"}

	cases := []struct {
		name     string
		target   Node
		instance string
		kind     EdgeKind
		want     string
	}{
		{"plain", plain, "", EdgeAttribute, ""},
		{"plain with instance", plain, "0", EdgeAttribute, "does not use count"},
		{"count without instance", counted, "", EdgeAttribute, "must choose an instance"},
		{"count with index", counted, "count.index", EdgeAttribute, ""},
		{"count with all", counted, "*", EdgeAttribute, ""},
		{"index cannot break out", counted, "0].id, x[0", EdgeAttribute, "not a valid instance"},
		{"raw for_each without instance", rawForEach, "", EdgeAttribute, "must choose an instance"},
		{"raw for_each with key", rawForEach, `"logs"`, EdgeAttribute, ""},
		{"raw dynamic block", rawDynamic, "", EdgeAttribute, ""},
		{"depends_on needs none", counted, "", EdgeDependsOn, ""},
		{"depends_on rejects one", counted, "0", EdgeDependsOn, "whole target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.target
			target.ID, target.Kind, target.Type, target.Name = "t", KindResource, "aws_subnet", "t"
			p := &Project{
				Nodes: []Node{{ID: "s", Kind: KindResource, Type: "aws_instance", Name: "s"}, target},
				Edges: []Edge{{ID: "e", Source: "s", Target: "t", Kind: tc.kind, TargetInstance: tc.instance}},
			}
			if tc.kind == EdgeAttribute {
				p.Edges[0].SourceAttr, p.Edges[0].TargetAttr = "subnet_id", "id"
			}
			checkErr(t, p.Validate(), tc.want)
		})
	}
}

func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Errorf("unexpected error: %v", err)
	case want != "" && err == nil:
		t.Errorf("want error containing %q, got nil", want)
	case want != "" && !strings.Contains(err.Error(), want):
		t.Errorf("want error containing %q, got %v", want, err)
	}
}
