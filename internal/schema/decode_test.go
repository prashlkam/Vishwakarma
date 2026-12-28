package schema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/graph"
)

// Decoding the cty type expression drives the form widget, the literal
// encoder, and reference validation, so every shape terraform emits needs a
// case here.
func TestDecodeType(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{"string", `"string"`, "string"},
		{"number", `"number"`, "number"},
		{"bool", `"bool"`, "bool"},
		{"dynamic", `"dynamic"`, "dynamic"},
		{"list of string", `["list","string"]`, "list(string)"},
		{"set of string", `["set","string"]`, "set(string)"},
		{"map of string", `["map","string"]`, "map(string)"},
		{"list of list", `["list",["list","number"]]`, "list(list(number))"},
		{"object", `["object",{"a":"string","b":"number"}]`, "object({ a = string, b = number })"},
		{"object with optional", `["object",{"a":"string","b":"number"},["b"]]`, "object({ a = string, b = optional(number) })"},
		{"map of object", `["map",["object",{"k":"bool"}]]`, "map(object({ k = bool }))"},
		{"set of object", `["set",["object",{"x":"string"}]]`, "set(object({ x = string }))"},
		{"tuple", `["tuple",["string","number","bool"]]`, "tuple([string, number, bool])"},
		{"empty tuple", `["tuple",[]]`, "tuple([])"},
		{"nested object", `["object",{"outer":["object",{"inner":"string"}]}]`, "object({ outer = object({ inner = string }) })"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeType(json.RawMessage(tc.json))
			if err != nil {
				t.Fatalf("DecodeType(%s): %v", tc.json, err)
			}
			if got.String() != tc.want {
				t.Errorf("DecodeType(%s) = %q, want %q", tc.json, got.String(), tc.want)
			}
		})
	}
}

func TestDecodeTypeRejectsGarbage(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{"unknown primitive", `"stringy"`},
		{"unknown kind", `["heap","string"]`},
		{"list without element", `["list"]`},
		{"object without attributes", `["object"]`},
		{"kind not a string", `[42,"string"]`},
		{"empty array", `[]`},
		{"number", `5`},
		{"bad element type", `["list","nonsense"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := DecodeType(json.RawMessage(tc.json)); err == nil {
				t.Errorf("DecodeType(%s) = %v, want error", tc.json, got)
			}
		})
	}
}

func TestDecodeTypeRoundTripsThroughJSON(t *testing.T) {
	// The decoded type is sent to the frontend and stored in the cache, so it
	// has to survive its own serialization.
	original, err := DecodeType(json.RawMessage(`["map",["object",{"a":"string","b":["list","number"]},["b"]]]`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var got Type
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.String() != original.String() {
		t.Errorf("after round trip got %q, want %q", got.String(), original.String())
	}
}

func TestNormalizeSource(t *testing.T) {
	cases := []struct{ in, source, address string }{
		{"aws", "hashicorp/aws", "registry.terraform.io/hashicorp/aws"},
		{"azurerm", "hashicorp/azurerm", "registry.terraform.io/hashicorp/azurerm"},
		{"hashicorp/google", "hashicorp/google", "registry.terraform.io/hashicorp/google"},
		{"integrations/github", "integrations/github", "registry.terraform.io/integrations/github"},
		{"registry.terraform.io/hashicorp/aws", "hashicorp/aws", "registry.terraform.io/hashicorp/aws"},
		{"example.com/myorg/custom", "myorg/custom", "example.com/myorg/custom"},
	}
	for _, tc := range cases {
		source, address := NormalizeSource(tc.in)
		if source != tc.source || address != tc.address {
			t.Errorf("NormalizeSource(%q) = (%q, %q), want (%q, %q)", tc.in, source, address, tc.source, tc.address)
		}
	}
}

func TestParseRef(t *testing.T) {
	cases := []struct{ in, source, version string }{
		{"aws", "aws", ""},
		{"hashicorp/aws@5.100.0", "hashicorp/aws", "5.100.0"},
		{"aws@~> 5.0", "aws", "~> 5.0"},
		{"registry.terraform.io/hashicorp/aws@6.0.0", "registry.terraform.io/hashicorp/aws", "6.0.0"},
	}
	for _, tc := range cases {
		source, version := ParseRef(tc.in)
		if source != tc.source || version != tc.version {
			t.Errorf("ParseRef(%q) = (%q, %q), want (%q, %q)", tc.in, source, version, tc.source, tc.version)
		}
	}
}

func TestIsExactVersion(t *testing.T) {
	exact := []string{"5.100.0", "1.0.0", "6.0.0-beta1", "10.20.30"}
	notExact := []string{"", "~> 5.0", ">= 1.0", "5.0", "latest", "< 2.0.0"}
	for _, v := range exact {
		if !IsExactVersion(v) {
			t.Errorf("IsExactVersion(%q) = false, want true", v)
		}
	}
	for _, v := range notExact {
		if IsExactVersion(v) {
			t.Errorf("IsExactVersion(%q) = true, want false", v)
		}
	}
}

// This is the behaviour confirmed against terraform 1.15.8: an uninitialized
// directory yields format_version with no schemas and exit code 0. Trusting
// the exit code would silently produce an empty palette.
func TestEmptyDocumentIsAnError(t *testing.T) {
	_, err := ParseProvidersSchema([]byte(`{"format_version":"1.0"}`))
	if err == nil {
		t.Fatal("want error for schema document with no providers, got nil")
	}
	var noSchemas *ErrNoSchemas
	if !errorsAs(err, &noSchemas) {
		t.Fatalf("want *ErrNoSchemas, got %T: %v", err, err)
	}
	if noSchemas.FormatVersion != "1.0" {
		t.Errorf("FormatVersion = %q, want %q", noSchemas.FormatVersion, "1.0")
	}
}

func loadFixture(t *testing.T) *ProviderSchema {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "providers-schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := ParseProvidersSchema(data)
	if err != nil {
		t.Fatalf("ParseProvidersSchema: %v", err)
	}
	ps, ok := schemas["registry.terraform.io/hashicorp/fake"]
	if !ok {
		t.Fatalf("fixture provider missing; got %v", schemas)
	}
	return ps
}

func TestParseProvidersSchema(t *testing.T) {
	ps := loadFixture(t)

	if ps.Source != "hashicorp/fake" {
		t.Errorf("Source = %q, want %q", ps.Source, "hashicorp/fake")
	}
	if ps.LocalName() != "fake" {
		t.Errorf("LocalName() = %q, want %q", ps.LocalName(), "fake")
	}
	if got := ps.ResourceTypes(); len(got) != 1 || got[0] != "fake_network" {
		t.Errorf("ResourceTypes() = %v", got)
	}
	if got := ps.DataSourceTypes(); len(got) != 1 || got[0] != "fake_zones" {
		t.Errorf("DataSourceTypes() = %v", got)
	}
	if _, ok := ps.Provider.AttributeByName("region"); !ok {
		t.Error("provider block missing region attribute")
	}

	rs, ok := ps.Resource("fake_network")
	if !ok {
		t.Fatal("fake_network missing")
	}
	if rs.Version != 1 {
		t.Errorf("resource Version = %d, want 1", rs.Version)
	}

	cidr, ok := rs.Block.AttributeByName("cidr_block")
	if !ok {
		t.Fatal("cidr_block missing")
	}
	if !cidr.Required || cidr.Type.Kind != TypeString {
		t.Errorf("cidr_block = %+v", cidr)
	}
	if cidr.Description == "" {
		t.Error("cidr_block lost its description; descriptions come from the schema, not hand-copied docs")
	}

	routes, _ := rs.Block.AttributeByName("routes")
	if got, want := routes.Type.String(), "set(object({ destination = string, hop = string }))"; got != want {
		t.Errorf("routes type = %q, want %q", got, want)
	}
	policy, _ := rs.Block.AttributeByName("policy")
	if got, want := policy.Type.String(), "object({ name = string, weight = optional(number) })"; got != want {
		t.Errorf("policy type = %q, want %q", got, want)
	}
	if secret, _ := rs.Block.AttributeByName("secret"); !secret.Sensitive {
		t.Error("secret lost its sensitive flag")
	}
	if legacy, _ := rs.Block.AttributeByName("legacy_name"); !legacy.Deprecated {
		t.Error("legacy_name lost its deprecated flag")
	}
}

// Plugin-framework providers express repeated structures as nested attributes
// rather than nested blocks, and both have to survive normalization.
func TestNestedAttributeTypes(t *testing.T) {
	ps := loadFixture(t)
	rs, _ := ps.Resource("fake_network")

	filters, ok := rs.Block.AttributeByName("filters")
	if !ok {
		t.Fatal("filters missing")
	}
	if filters.NestedType == nil {
		t.Fatal("filters lost its nested type")
	}
	if filters.NestedType.NestingMode != NestingList {
		t.Errorf("nesting mode = %q, want %q", filters.NestedType.NestingMode, NestingList)
	}
	if len(filters.NestedType.Attributes) != 2 {
		t.Fatalf("nested attributes = %d, want 2", len(filters.NestedType.Attributes))
	}
	if got := filters.NestedType.Attributes[0].Name; got != "field" {
		t.Errorf("nested attributes not sorted; first is %q", got)
	}
}

func TestNestedBlockTypes(t *testing.T) {
	ps := loadFixture(t)
	rs, _ := ps.Resource("fake_network")

	ingress, ok := rs.Block.BlockTypeByName("ingress")
	if !ok {
		t.Fatal("ingress block type missing")
	}
	if ingress.NestingMode != NestingSet {
		t.Errorf("ingress nesting = %q, want %q", ingress.NestingMode, NestingSet)
	}
	timeouts, ok := rs.Block.BlockTypeByName("timeouts")
	if !ok {
		t.Fatal("timeouts block type missing")
	}
	if timeouts.NestingMode != NestingSingle || timeouts.MaxItems != 1 {
		t.Errorf("timeouts = %+v", timeouts)
	}
}

// Required arguments must lead, because that is how a person writes a resource
// and it is what makes generated code reviewable.
func TestSettableAttributesOrdering(t *testing.T) {
	ps := loadFixture(t)
	rs, _ := ps.Resource("fake_network")

	var got []string
	for _, a := range rs.Block.SettableAttributes() {
		got = append(got, a.Name)
	}
	want := []string{
		// required, alphabetical
		"cidr_block", "name",
		// then optional, alphabetical
		"default_route_table_id", "enable_dns", "filters", "legacy_name",
		"metadata", "mixed", "policy", "routes", "secret", "subnet_cidrs", "tags",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("SettableAttributes() =\n  %v\nwant\n  %v", got, want)
	}

	// Read-only attributes can never be assigned, so they must not appear in a
	// form or in generated configuration.
	for _, name := range got {
		if name == "arn" {
			t.Errorf("%q is computed-only and must not be settable", name)
		}
	}
}

// The legacy SDK marks "id" optional+computed on nearly every resource it
// defines — the real AWS provider does exactly this for aws_vpc. Taking the
// schema literally would put an "id" field in every single form, so Terraform's
// ownership of the name has to win over what the provider claims.
func TestIDIsNeverSettable(t *testing.T) {
	ps := loadFixture(t)
	rs, _ := ps.Resource("fake_network")

	id, ok := rs.Block.AttributeByName("id")
	if !ok {
		t.Fatal("fixture should declare id")
	}
	if !id.Optional || !id.Computed {
		t.Fatal("fixture should mark id optional+computed, matching the legacy SDK")
	}

	for _, a := range rs.Block.SettableAttributes() {
		if a.Name == "id" {
			t.Error("id must not be offered as a settable argument")
		}
	}
	for _, name := range ps.AttributeOrder(graph.KindResource, "fake_network") {
		if name == "id" {
			t.Error("id must not appear in the codegen attribute order")
		}
	}

	// It remains the single most important edge target, so it must stay
	// referenceable.
	var referenceable []string
	for _, a := range rs.Block.ReferenceableAttributes() {
		referenceable = append(referenceable, a.Name)
	}
	if !contains(referenceable, "id") {
		t.Errorf("id must stay referenceable; got %v", referenceable)
	}
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// Computed attributes are exactly the valid targets for a reference edge.
func TestReferenceableAttributes(t *testing.T) {
	ps := loadFixture(t)
	rs, _ := ps.Resource("fake_network")

	var got []string
	for _, a := range rs.Block.ReferenceableAttributes() {
		got = append(got, a.Name)
	}
	// default_route_table_id is optional+computed, so it is both settable and
	// referenceable.
	want := []string{"arn", "default_route_table_id", "id"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("ReferenceableAttributes() = %v, want %v", got, want)
	}

	arn, _ := rs.Block.AttributeByName("arn")
	if !arn.ReadOnly() {
		t.Error("arn is computed-only and should be read-only")
	}
	// ReadOnly reflects the schema literally. "id" is optional+computed under
	// the legacy SDK, so it is not read-only by that definition — it is
	// excluded from forms by the reserved-name rule instead, which
	// TestIDIsNeverSettable covers.
	drt, _ := rs.Block.AttributeByName("default_route_table_id")
	if drt.ReadOnly() {
		t.Error("optional+computed attribute should not be read-only")
	}
}

// AttributeOrder is what codegen consumes to stop ordering attributes
// alphabetically.
func TestAttributeOrderImplementsCodegenInterface(t *testing.T) {
	ps := loadFixture(t)

	order := ps.AttributeOrder(graph.KindResource, "fake_network")
	if len(order) < 2 || order[0] != "cidr_block" || order[1] != "name" {
		t.Errorf("AttributeOrder = %v, want required attributes first", order)
	}
	if got := ps.AttributeOrder(graph.KindResource, "does_not_exist"); got != nil {
		t.Errorf("AttributeOrder for unknown type = %v, want nil", got)
	}
	if got := ps.AttributeOrder(graph.KindData, "fake_zones"); len(got) != 1 || got[0] != "state" {
		t.Errorf("data source AttributeOrder = %v, want [state]", got)
	}
	if got := ps.AttributeOrder(graph.KindModule, "anything"); got != nil {
		t.Errorf("module AttributeOrder = %v, want nil", got)
	}
}

func TestBlockForUnknownKind(t *testing.T) {
	ps := loadFixture(t)
	if _, ok := ps.BlockFor(graph.KindResource, "nope"); ok {
		t.Error("BlockFor returned ok for an unknown resource type")
	}
	if _, ok := ps.BlockFor(graph.KindData, "fake_zones"); !ok {
		t.Error("BlockFor could not find a data source")
	}
}

// errorsAs is a local stand-in so the test file does not need the errors
// import solely for one assertion.
func errorsAs[T error](err error, target *T) bool {
	for err != nil {
		if t, ok := err.(T); ok {
			*target = t
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// A data source that looks things up by id needs it, so it is not reserved.
func TestRequiredIDIsSettable(t *testing.T) {
	b := &Block{Attributes: []Attribute{{Name: "id", Required: true}}}
	if got := b.SettableAttributes(); len(got) != 1 {
		t.Errorf("SettableAttributes() = %+v, want id", got)
	}
}

func TestNestedAttributeOrder(t *testing.T) {
	ps := loadFixture(t)
	if got := ps.NestedAttributeOrder(graph.KindResource, "fake_network", []string{"ingress"}); strings.Join(got, ",") != "from_port,protocol" {
		t.Errorf("ingress order = %v", got)
	}
	if got := ps.NestedAttributeOrder(graph.KindResource, "fake_network", []string{"ingress", "nope"}); got != nil {
		t.Errorf("unknown path = %v, want nil", got)
	}
}

// Only the top-level id belongs to Terraform. In a nested block it is an
// ordinary argument — an S3 lifecycle rule requires one.
func TestNestedBlockIDIsSettable(t *testing.T) {
	id := Attribute{Name: "id", Type: &Type{Kind: TypeString}, Required: true}
	rule := BlockType{Name: "rule", NestingMode: NestingList, Block: &Block{Attributes: []Attribute{id}}}

	if got := rule.SettableAttributes(); len(got) != 1 || got[0].Name != "id" {
		t.Errorf("nested SettableAttributes() = %+v, want id", got)
	}
	computed := Attribute{Name: "id", Type: id.Type, Optional: true, Computed: true}
	if got := (&Block{Attributes: []Attribute{computed}}).SettableAttributes(); len(got) != 0 {
		t.Errorf("top-level SettableAttributes() = %+v, want none", got)
	}
}

func TestAttributeIsList(t *testing.T) {
	ps := loadFixture(t)
	cases := []struct {
		attr          string
		isList, known bool
	}{
		{"subnet_cidrs", true, true}, // list
		{"routes", true, true},       // set
		{"filters", true, true},      // nested attributes
		{"name", false, true},
		{"tags", false, true},      // map
		{"metadata", false, false}, // dynamic
		{"missing", false, false},
	}
	for _, tc := range cases {
		isList, known := ps.AttributeIsList(graph.KindResource, "fake_network", tc.attr)
		if isList != tc.isList || known != tc.known {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", tc.attr, isList, known, tc.isList, tc.known)
		}
	}
	if _, known := ps.AttributeIsList(graph.KindResource, "nope", "name"); known {
		t.Error("unknown resource type reported as known")
	}
}
