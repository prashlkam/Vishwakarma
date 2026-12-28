package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/schema"
)

const exportDoc = `{"version":2,"terraform":{},
"providers":[{"name":"fake","source":"hashicorp/fake","version":"~> 1.0"}],
"nodes":[
 {"id":"lb","kind":"resource","type":"fake_lb","name":"lb","position":{"x":0,"y":0},
  "attributes":{"alpha":{"kind":"literal","value":"a"},"name":{"kind":"literal","value":"n"}}},
 {"id":"s","kind":"resource","type":"fake_subnet","name":"s","position":{"x":0,"y":0}}],
"edges":[{"id":"e","source":"lb","target":"s","kind":"attribute","sourceAttr":"subnets","targetAttr":"id"}]}`

func fakeSchema(version string) *schema.ProviderSchema {
	str := &schema.Type{Kind: schema.TypeString}
	return &schema.ProviderSchema{
		Source: "hashicorp/fake", Address: schema.DefaultRegistry + "/hashicorp/fake", Version: version,
		Resources: map[string]*schema.ResourceSchema{
			"fake_lb": {Type: "fake_lb", Block: &schema.Block{Attributes: []schema.Attribute{
				{Name: "alpha", Type: str, Optional: true},
				{Name: "name", Type: str, Required: true},
				{Name: "subnets", Type: &schema.Type{Kind: schema.TypeSet, ElementType: str}, Optional: true},
			}}},
			"fake_subnet": {Type: "fake_subnet", Block: &schema.Block{Attributes: []schema.Attribute{
				{Name: "id", Type: str, Computed: true},
			}}},
		},
	}
}

func TestValidateUsesCachedSchema(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cache, err := schema.NewCache("")
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Put(fakeSchema("1.0.0")); err != nil {
		t.Fatal(err)
	}
	validate := func(content string, flags ...string) error {
		doc := filepath.Join(t.TempDir(), "graph.json")
		if err := os.WriteFile(doc, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return run(append([]string{"validate", "--graph", doc}, flags...))
	}

	if err := validate(exportDoc); err != nil {
		t.Errorf("valid graph rejected: %v", err)
	}
	bad := strings.Replace(exportDoc, `"name":{`, `"nam":{`, 1)
	err = validate(bad)
	if err == nil || !strings.Contains(err.Error(), `no argument "nam"`) || !strings.Contains(err.Error(), `needs a value for "name"`) {
		t.Errorf("want both problems reported, got %v", err)
	}
	if err := validate(bad, "--json"); !errors.Is(err, errReported) {
		t.Errorf("--json: want failure, got %v", err)
	}
}

// Export must pick up a cached schema by itself, but only one the project's
// version constraint allows.
func TestExportUsesCachedSchema(t *testing.T) {
	cases := []struct {
		name, cached string
		want         []string // in this order
	}{
		{"matching version", "1.4.0", []string{"name =", "alpha =", "subnets = [fake_subnet.s.id]"}},
		{"other major version", "2.0.0", []string{"alpha =", "name =", "subnets = fake_subnet.s.id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			cache, err := schema.NewCache("")
			if err != nil {
				t.Fatal(err)
			}
			err = cache.Put(fakeSchema(tc.cached))
			if err != nil {
				t.Fatal(err)
			}

			dir := t.TempDir()
			doc := filepath.Join(dir, "graph.json")
			if err := os.WriteFile(doc, []byte(exportDoc), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"export", "--graph", doc, "--out", dir}); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(dir, "main.tf"))
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(strings.Fields(string(content)), " ")
			pos := -1
			for _, w := range tc.want {
				i := strings.Index(got, w)
				if i <= pos {
					t.Fatalf("%q missing or out of order in:\n%s", w, content)
				}
				pos = i
			}
		})
	}
}

// The whole trip through the CLI: export, edit by hand, import, export again.
func TestExportImportCommands(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir := t.TempDir()
	doc, again := filepath.Join(dir, "graph.json"), filepath.Join(dir, "again.json")
	if err := os.WriteFile(doc, []byte(exportDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	must := func(args ...string) {
		t.Helper()
		if err := run(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	must("export", "--graph", doc, "--out", dir)
	main := filepath.Join(dir, "main.tf")
	content, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(content), `"a"`, `"by hand"`, 1)
	if err := os.WriteFile(main, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"export", "--graph", doc, "--out", dir}); err == nil || !strings.Contains(err.Error(), "main.tf") {
		t.Errorf("a hand edit was not protected: %v", err)
	}
	must("import", "--dir", dir, "--out", again)
	if err := run([]string{"import", "--dir", dir, "--out", again}); err == nil {
		t.Error("import replaced an existing document without --force")
	}
	must("export", "--graph", again, "--out", dir)
	if got, _ := os.ReadFile(main); string(got) != edited {
		t.Errorf("importing and exporting changed the file:\n%s", got)
	}
}
