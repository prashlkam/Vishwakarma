package schema

import (
	"errors"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
)

func cacheWith(t *testing.T, schemas ...*ProviderSchema) *Cache {
	t.Helper()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, ps := range schemas {
		if err := cache.Put(ps); err != nil {
			t.Fatal(err)
		}
	}
	return cache
}

// Using a schema outside the project's constraint would describe the wrong
// version of a resource, so having one cached must not be enough.
func TestFindMatchingHonoursConstraint(t *testing.T) {
	cache := cacheWith(t,
		// Cached out of order: choice depends on version, not fetch time.
		testSchema("hashicorp/aws", "5.100.0", "aws_vpc"),
		testSchema("hashicorp/aws", "6.57.1", "aws_vpc"),
		testSchema("hashicorp/aws", "7.0.0-beta1", "aws_vpc"),
		testSchema("hashicorp/aws", "5.9.0", "aws_vpc"),
	)
	cases := []struct{ constraint, want string }{
		{"~> 5.0", "5.100.0"},
		{"~> 5.9.0", "5.9.0"},
		{">= 5.0, < 6.0", "5.100.0"},
		{"5.9.0", "5.9.0"},
		{"", "6.57.1"},
		{"7.0.0-beta1", "7.0.0-beta1"},
		{"~> 4.0", ""},
	}
	for _, tc := range cases {
		ps, err := cache.FindMatching("hashicorp/aws", tc.constraint)
		if tc.want == "" {
			if !errors.Is(err, ErrNotCached) {
				t.Errorf("%q: want ErrNotCached, got %v", tc.constraint, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.constraint, err)
		} else if ps.Version != tc.want {
			t.Errorf("%q: picked %s, want %s", tc.constraint, ps.Version, tc.want)
		}
	}
	if _, err := cache.FindMatching("hashicorp/aws", "not a version"); err == nil {
		t.Error("malformed constraint accepted")
	}
}

func TestLoadProjectRoutesNodesToTheirProvider(t *testing.T) {
	// Both providers define the same type, as google and google-beta do.
	stable := testSchema("hashicorp/google", "6.0.0", "google_thing")
	beta := testSchema("hashicorp/google-beta", "6.0.0", "google_thing")
	beta.Resources["google_thing"].Block.Attributes = append(beta.Resources["google_thing"].Block.Attributes,
		Attribute{Name: "beta_only", Type: &Type{Kind: TypeList, ElementType: &Type{Kind: TypeString}}, Optional: true})
	cache := cacheWith(t, stable, beta, testSchema("hashicorp/random", "3.9.0", "random_id"))

	node := func(id string, kind graph.NodeKind, typ, provider string) graph.Node {
		return graph.Node{ID: id, Kind: kind, Type: typ, Name: id, Meta: graph.MetaArgs{Provider: provider}}
	}
	inBeta := node("b", graph.KindResource, "google_thing", "google-beta.eu")
	inStable := node("s", graph.KindResource, "google_thing", "")
	p := &graph.Project{
		Providers: []graph.ProviderConfig{
			{Name: "google", Source: "hashicorp/google", Version: "~> 6.0"},
			{Name: "google-beta", Source: "hashicorp/google-beta"},
			{Name: "google-beta", Alias: "eu"},
			{Name: "aws", Source: "hashicorp/aws", Version: "~> 5.0"},
			{Name: "unused", Source: "acme/unused"},
		},
		Nodes: []graph.Node{
			inBeta, inStable,
			node("r", graph.KindResource, "random_id", ""), // not declared, so hashicorp/random
			node("a", graph.KindData, "aws_ami", ""),
			node("t", graph.KindResource, "terraform_data", ""),
			node("m", graph.KindModule, "", ""),
		},
	}

	schemas, missing := cache.LoadProject(p, "")
	if len(schemas.Providers) != 3 {
		t.Errorf("loaded %d schemas, want google, google-beta and random", len(schemas.Providers))
	}
	// Unused providers, a module without a source, and terraform's own types need no schema.
	if len(missing) != 1 || missing[0].Ref != "hashicorp/aws@~> 5.0" {
		t.Errorf("missing = %+v, want only hashicorp/aws@~> 5.0", missing)
	}

	if isList, known := schemas.AttributeIsList(inBeta, "beta_only"); !isList || !known {
		t.Error("node using google-beta was not described by the google-beta schema")
	}
	if _, known := schemas.AttributeIsList(inStable, "beta_only"); known {
		t.Error("node using google was described by the google-beta schema")
	}
	if got := schemas.AttributeOrder(inBeta); len(got) != 2 {
		t.Errorf("AttributeOrder = %v, want [name beta_only]", got)
	}
	if got := schemas.AttributeOrder(node("a", graph.KindData, "aws_ami", "")); got != nil {
		t.Errorf("AttributeOrder without a schema = %v, want nil", got)
	}
}
