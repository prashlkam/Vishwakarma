// Package schema ingests provider schemas from terraform itself.
//
// The palette, the property forms, and reference validation are all derived
// from `terraform providers schema -json` rather than a hand-maintained node
// library. That is what lets any provider version terraform supports work
// without shipping an update to this tool.
package schema

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/prashanth/vishwakarma/internal/graph"
)

// TypeKind enumerates the cty type kinds a provider schema can express.
type TypeKind string

const (
	TypeString  TypeKind = "string"
	TypeNumber  TypeKind = "number"
	TypeBool    TypeKind = "bool"
	TypeList    TypeKind = "list"
	TypeSet     TypeKind = "set"
	TypeMap     TypeKind = "map"
	TypeObject  TypeKind = "object"
	TypeTuple   TypeKind = "tuple"
	TypeDynamic TypeKind = "dynamic"
)

// Type is a decoded cty type expression.
//
// Decoding this correctly is what drives everything downstream: which form
// widget to render, how a literal is encoded back to HCL, and whether a value
// the user entered is even legal.
type Type struct {
	Kind TypeKind `json:"kind"`
	// ElementType is set for list, set, and map.
	ElementType *Type `json:"elementType,omitempty"`
	// AttributeTypes is set for object.
	AttributeTypes map[string]*Type `json:"attributeTypes,omitempty"`
	// OptionalAttributes lists object attributes that may be omitted.
	OptionalAttributes []string `json:"optionalAttributes,omitempty"`
	// TupleTypes is set for tuple.
	TupleTypes []*Type `json:"tupleTypes,omitempty"`
}

// IsPrimitive reports whether the type holds a single scalar value.
func (t *Type) IsPrimitive() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TypeString, TypeNumber, TypeBool:
		return true
	}
	return false
}

// IsCollection reports whether the type holds a homogeneous collection.
func (t *Type) IsCollection() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TypeList, TypeSet, TypeMap:
		return true
	}
	return false
}

// String renders the type as the HCL type expression a user would recognise,
// e.g. "list(string)" or "object({ name = string })".
func (t *Type) String() string {
	if t == nil {
		return "dynamic"
	}
	switch t.Kind {
	case TypeList, TypeSet, TypeMap:
		return fmt.Sprintf("%s(%s)", t.Kind, t.ElementType.String())
	case TypeObject:
		names := make([]string, 0, len(t.AttributeTypes))
		for name := range t.AttributeTypes {
			names = append(names, name)
		}
		sort.Strings(names)
		optional := map[string]bool{}
		for _, name := range t.OptionalAttributes {
			optional[name] = true
		}
		parts := make([]string, len(names))
		for i, name := range names {
			rendered := t.AttributeTypes[name].String()
			if optional[name] {
				rendered = "optional(" + rendered + ")"
			}
			parts[i] = fmt.Sprintf("%s = %s", name, rendered)
		}
		return "object({ " + strings.Join(parts, ", ") + " })"
	case TypeTuple:
		parts := make([]string, len(t.TupleTypes))
		for i, e := range t.TupleTypes {
			parts[i] = e.String()
		}
		return "tuple([" + strings.Join(parts, ", ") + "])"
	default:
		return string(t.Kind)
	}
}

// NestingMode describes how a nested block or nested attribute repeats.
type NestingMode string

const (
	NestingSingle NestingMode = "single"
	NestingList   NestingMode = "list"
	NestingSet    NestingMode = "set"
	NestingMap    NestingMode = "map"
	NestingGroup  NestingMode = "group"
)

// Attribute is one argument of a resource, data source, or block.
type Attribute struct {
	Name        string      `json:"name"`
	Type        *Type       `json:"type,omitempty"`
	NestedType  *NestedType `json:"nestedType,omitempty"`
	Description string      `json:"description,omitempty"`
	Required    bool        `json:"required,omitempty"`
	Optional    bool        `json:"optional,omitempty"`
	Computed    bool        `json:"computed,omitempty"`
	Sensitive   bool        `json:"sensitive,omitempty"`
	Deprecated  bool        `json:"deprecated,omitempty"`
}

// Settable reports whether a user can assign this attribute in configuration.
func (a Attribute) Settable() bool { return a.Required || a.Optional }

// ReadOnly reports whether the attribute is populated by the provider and
// cannot be written. These never appear in forms, but they are exactly the
// attributes an edge can reference — `id`, `arn`, and friends.
func (a Attribute) ReadOnly() bool { return a.Computed && !a.Optional }

// NestedType is a nested attribute type, as used by plugin-framework providers.
// It differs from a nested block in syntax but carries the same information.
type NestedType struct {
	NestingMode NestingMode `json:"nestingMode"`
	Attributes  []Attribute `json:"attributes,omitempty"`
	MinItems    int         `json:"minItems,omitempty"`
	MaxItems    int         `json:"maxItems,omitempty"`
}

// BlockType is a nested configuration block.
type BlockType struct {
	Name        string      `json:"name"`
	NestingMode NestingMode `json:"nestingMode"`
	MinItems    int         `json:"minItems,omitempty"`
	MaxItems    int         `json:"maxItems,omitempty"`
	Block       *Block      `json:"block,omitempty"`
}

// Block is a schema body: its attributes and its nested block types.
type Block struct {
	Description string      `json:"description,omitempty"`
	Attributes  []Attribute `json:"attributes,omitempty"`
	BlockTypes  []BlockType `json:"blockTypes,omitempty"`
	Deprecated  bool        `json:"deprecated,omitempty"`
}

// AttributeByName looks up an attribute.
func (b *Block) AttributeByName(name string) (Attribute, bool) {
	if b == nil {
		return Attribute{}, false
	}
	for _, a := range b.Attributes {
		if a.Name == name {
			return a, true
		}
	}
	return Attribute{}, false
}

// BlockTypeByName looks up a nested block type.
func (b *Block) BlockTypeByName(name string) (BlockType, bool) {
	if b == nil {
		return BlockType{}, false
	}
	for _, bt := range b.BlockTypes {
		if bt.Name == name {
			return bt, true
		}
	}
	return BlockType{}, false
}

// reservedAttribute reports whether Terraform itself owns a top-level attribute
// name, regardless of what the provider's schema claims about it.
//
// The legacy SDK marks "id" as optional+computed on essentially every resource
// it defines, so taking the schema at face value would put an "id" field in
// every form. Terraform always assigns the identifier itself. This is an
// SDK-wide artifact rather than any one provider's quirk, so filtering it here
// keeps the pipeline provider-agnostic.
//
// A provider that requires an id, or takes one it never computes, does mean it
// as an argument: several data sources look things up that way.
func reservedAttribute(a Attribute) bool { return a.Name == "id" && a.Computed }

// SettableAttributes returns the attributes a user may assign on a resource or
// data source, in emission order: required first, then optional, each
// alphabetically. For a nested block use BlockType.SettableAttributes, since the
// reserved names only apply at the top level.
//
// Terraform's JSON gives attributes as an unordered map, so there is no
// "schema order" to preserve — this imposes one, and it has to be stable or
// generated files churn between runs.
func (b *Block) SettableAttributes() []Attribute {
	return b.settable(reservedAttribute)
}

// SettableAttributes returns the attributes a user may assign inside the nested
// block, in emission order. Nothing is reserved here: an "id" in a nested block
// is an ordinary argument, such as the rule id of an S3 lifecycle rule.
func (bt BlockType) SettableAttributes() []Attribute {
	return bt.Block.settable(func(Attribute) bool { return false })
}

func (b *Block) settable(skip func(Attribute) bool) []Attribute {
	if b == nil {
		return nil
	}
	var required, optional []Attribute
	for _, a := range b.Attributes {
		if skip(a) {
			continue
		}
		switch {
		case a.Required:
			required = append(required, a)
		case a.Optional:
			optional = append(optional, a)
		}
	}
	byName := func(as []Attribute) {
		sort.Slice(as, func(i, j int) bool { return as[i].Name < as[j].Name })
	}
	byName(required)
	byName(optional)
	return append(required, optional...)
}

// ReferenceableAttributes returns attributes an edge can point at — those the
// provider populates, such as id and arn.
func (b *Block) ReferenceableAttributes() []Attribute {
	if b == nil {
		return nil
	}
	var out []Attribute
	for _, a := range b.Attributes {
		if a.Computed {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ResourceSchema is the schema of one resource type or data source.
type ResourceSchema struct {
	Type    string `json:"type"`
	Version int    `json:"version"`
	Block   *Block `json:"block,omitempty"`
}

// ProviderSchema is everything known about one provider at one exact version.
type ProviderSchema struct {
	// Source is the registry source, e.g. "hashicorp/aws".
	Source string `json:"source"`
	// Address is the fully qualified address terraform keys schemas by,
	// e.g. "registry.terraform.io/hashicorp/aws".
	Address string `json:"address"`
	// Version is the exact resolved version, e.g. "5.100.0" — never a
	// constraint. Caching keys on this so a version bump is a cache miss by
	// construction.
	Version          string    `json:"version"`
	TerraformVersion string    `json:"terraformVersion,omitempty"`
	FetchedAt        time.Time `json:"fetchedAt"`

	Provider    *Block                     `json:"provider,omitempty"`
	Resources   map[string]*ResourceSchema `json:"resources,omitempty"`
	DataSources map[string]*ResourceSchema `json:"dataSources,omitempty"`
}

// LocalName is the provider's local name in configuration, e.g. "aws".
func (ps *ProviderSchema) LocalName() string {
	if i := strings.LastIndex(ps.Source, "/"); i >= 0 {
		return ps.Source[i+1:]
	}
	return ps.Source
}

// Resource returns the schema for a resource type.
func (ps *ProviderSchema) Resource(typeName string) (*ResourceSchema, bool) {
	rs, ok := ps.Resources[typeName]
	return rs, ok
}

// DataSource returns the schema for a data source type.
func (ps *ProviderSchema) DataSource(typeName string) (*ResourceSchema, bool) {
	rs, ok := ps.DataSources[typeName]
	return rs, ok
}

// ResourceTypes lists resource type names, sorted.
func (ps *ProviderSchema) ResourceTypes() []string { return sortedKeys(ps.Resources) }

// DataSourceTypes lists data source type names, sorted.
func (ps *ProviderSchema) DataSourceTypes() []string { return sortedKeys(ps.DataSources) }

func sortedKeys(m map[string]*ResourceSchema) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BlockFor returns the schema body for a node kind and type.
func (ps *ProviderSchema) BlockFor(kind graph.NodeKind, typeName string) (*Block, bool) {
	var (
		rs *ResourceSchema
		ok bool
	)
	switch kind {
	case graph.KindData:
		rs, ok = ps.DataSource(typeName)
	case graph.KindResource:
		rs, ok = ps.Resource(typeName)
	default:
		return nil, false
	}
	if !ok {
		return nil, false
	}
	return rs.Block, true
}

// AttributeOrder is the order codegen writes a type's attributes in, so resources
// list their required arguments first instead of alphabetically.
func (ps *ProviderSchema) AttributeOrder(kind graph.NodeKind, typeName string) []string {
	block, ok := ps.BlockFor(kind, typeName)
	if !ok {
		return nil
	}
	return names(block.SettableAttributes())
}

// NestedAttributeOrder is AttributeOrder for the nested block at a path of
// block names, such as ["root_block_device"].
func (ps *ProviderSchema) NestedAttributeOrder(kind graph.NodeKind, typeName string, path []string) []string {
	block, ok := ps.BlockFor(kind, typeName)
	if !ok || len(path) == 0 {
		return nil
	}
	var bt BlockType
	for _, name := range path {
		if bt, ok = block.BlockTypeByName(name); !ok {
			return nil
		}
		block = bt.Block
	}
	return names(bt.SettableAttributes())
}

func names(attrs []Attribute) []string {
	out := make([]string, len(attrs))
	for i, a := range attrs {
		out[i] = a.Name
	}
	return out
}

// AttributeIsList tells codegen which attributes hold a list, so edges into one
// are written as a list. known is false when the schema does not
// describe the attribute or leaves its type open.
func (ps *ProviderSchema) AttributeIsList(kind graph.NodeKind, typeName, attr string) (isList, known bool) {
	block, ok := ps.BlockFor(kind, typeName)
	if !ok {
		return false, false
	}
	a, ok := block.AttributeByName(attr)
	if !ok {
		return false, false
	}
	return a.isList()
}

func (a Attribute) isList() (isList, known bool) {
	if a.NestedType != nil {
		return a.NestedType.NestingMode == NestingList || a.NestedType.NestingMode == NestingSet, true
	}
	if a.Type == nil || a.Type.Kind == TypeDynamic {
		return false, false
	}
	return a.Type.Kind == TypeList || a.Type.Kind == TypeSet || a.Type.Kind == TypeTuple, true
}
