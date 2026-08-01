package graph

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestValueJSONRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		val  Value
	}{
		{"string literal", Str("10.0.0.0/16")},
		{"int literal", Num(3)},
		{"float literal", Num(1.5)},
		{"bool literal", Bool(true)},
		{"list literal", Literal([]string{"a", "b"})},
		{"object literal", Literal(map[string]string{"Name": "main", "Env": "prod"})},
		{"null literal", Literal(nil)},
		{"reference", Ref("aws_vpc", "main", "id")},
		{"data reference", Ref("data", "aws_ami", "ubuntu", "id")},
		{"variable", Var("region")},
		{"expression", Expr(`cidrsubnet(var.cidr, 8, count.index)`)},
		{"unset", Unset()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var got Value
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal %s: %v", data, err)
			}
			if !reflect.DeepEqual(tc.val, got) {
				t.Errorf("round trip mismatch\n  json: %s\n   got: %#v\n  want: %#v", data, got, tc.val)
			}
		})
	}
}

// The zero Value must mean "omit this attribute" so that an absent JSON field
// does the right thing without any special-casing at the call site.
func TestZeroValueIsUnset(t *testing.T) {
	var v Value
	if v.IsSet() {
		t.Error("zero Value reports IsSet() == true")
	}
	if Unset().IsSet() {
		t.Error("Unset() reports IsSet() == true")
	}
	if !Str("x").IsSet() {
		t.Error("Str() reports IsSet() == false")
	}
}

func TestValueCtyDecoding(t *testing.T) {
	cases := []struct {
		name string
		val  Value
		want cty.Value
	}{
		{"string", Str("hello"), cty.StringVal("hello")},
		{"number", Num(42), cty.NumberIntVal(42)},
		{"bool", Bool(false), cty.False},
		{"list of string", Literal([]string{"a", "b"}), cty.TupleVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")})},
		{"object", Literal(map[string]any{"Name": "main"}), cty.ObjectVal(map[string]cty.Value{"Name": cty.StringVal("main")})},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.val.CtyValue()
			if err != nil {
				t.Fatalf("CtyValue: %v", err)
			}
			if !got.RawEquals(tc.want) {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestCtyValueRejectsNonLiterals(t *testing.T) {
	for _, v := range []Value{Ref("aws_vpc", "main", "id"), Var("region"), Expr("1 + 1"), Unset()} {
		if _, err := v.CtyValue(); err == nil {
			t.Errorf("CtyValue on %s value: want error, got nil", v.Kind)
		}
	}
}

func TestValueUnmarshalRejectsMalformed(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{"unknown kind", `{"kind":"magic"}`},
		{"literal without value", `{"kind":"literal"}`},
		{"reference without traversal", `{"kind":"reference"}`},
		{"variable without name", `{"kind":"variable"}`},
		{"expression without expr", `{"kind":"expression"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v Value
			if err := json.Unmarshal([]byte(tc.json), &v); err == nil {
				t.Errorf("want error for %s, got %#v", tc.json, v)
			}
		})
	}
}

// A reference must never serialize in a way that could be mistaken for a
// string literal — that confusion is the classic HCL-generator bug.
func TestReferenceIsNotAString(t *testing.T) {
	data, err := json.Marshal(Ref("aws_vpc", "main", "id"))
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		t.Fatal(err)
	}
	if probe.Kind != string(ValueReference) {
		t.Errorf("reference serialized with kind %q", probe.Kind)
	}
}
