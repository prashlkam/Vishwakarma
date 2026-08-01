package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// DefaultRegistry is the registry host terraform assumes for unqualified
// provider sources.
const DefaultRegistry = "registry.terraform.io"

// NormalizeSource expands a user-supplied provider reference into its canonical
// source and fully qualified address.
//
//	"aws"                                 -> "hashicorp/aws", "registry.terraform.io/hashicorp/aws"
//	"hashicorp/aws"                       -> "hashicorp/aws", "registry.terraform.io/hashicorp/aws"
//	"registry.terraform.io/hashicorp/aws" -> "hashicorp/aws", "registry.terraform.io/hashicorp/aws"
func NormalizeSource(s string) (source, address string) {
	s = strings.Trim(strings.TrimSpace(s), "/")
	parts := strings.Split(s, "/")
	switch len(parts) {
	case 1:
		// A bare name is only meaningful for HashiCorp's own providers, which
		// is the overwhelmingly common case for a shorthand.
		source = "hashicorp/" + parts[0]
		return source, DefaultRegistry + "/" + source
	case 2:
		source = s
		return source, DefaultRegistry + "/" + source
	default:
		source = strings.Join(parts[len(parts)-2:], "/")
		return source, s
	}
}

// ParseRef splits "hashicorp/aws@5.100.0" into its source and version parts.
// The version may be an exact version or a constraint, and may be empty.
func ParseRef(ref string) (source, version string) {
	if i := strings.LastIndex(ref, "@"); i > 0 {
		return strings.TrimSpace(ref[:i]), strings.TrimSpace(ref[i+1:])
	}
	return strings.TrimSpace(ref), ""
}

// DecodeType decodes a terraform JSON type expression.
//
// The encoding is positional rather than tagged: a bare string is a primitive,
// and anything else is an array whose first element names the kind.
//
//	"string"                      -> string
//	["list","string"]             -> list(string)
//	["object",{"a":"string"}]     -> object({ a = string })
//	["object",{"a":"string"},["a"]] -> object({ a = optional(string) })
//	["map",["object",{...}]]      -> map(object({...}))
func DecodeType(raw json.RawMessage) (*Type, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var primitive string
	if err := json.Unmarshal(raw, &primitive); err == nil {
		switch TypeKind(primitive) {
		case TypeString, TypeNumber, TypeBool, TypeDynamic:
			return &Type{Kind: TypeKind(primitive)}, nil
		default:
			return nil, fmt.Errorf("unknown primitive type %q", primitive)
		}
	}

	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, fmt.Errorf("type is neither a string nor an array: %s", raw)
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty type expression")
	}

	var kind string
	if err := json.Unmarshal(parts[0], &kind); err != nil {
		return nil, fmt.Errorf("type kind is not a string: %s", parts[0])
	}

	switch TypeKind(kind) {
	case TypeList, TypeSet, TypeMap:
		if len(parts) < 2 {
			return nil, fmt.Errorf("%s type is missing its element type", kind)
		}
		elem, err := DecodeType(parts[1])
		if err != nil {
			return nil, fmt.Errorf("%s element: %w", kind, err)
		}
		return &Type{Kind: TypeKind(kind), ElementType: elem}, nil

	case TypeObject:
		if len(parts) < 2 {
			return nil, fmt.Errorf("object type is missing its attribute types")
		}
		var rawAttrs map[string]json.RawMessage
		if err := json.Unmarshal(parts[1], &rawAttrs); err != nil {
			return nil, fmt.Errorf("object attribute types: %w", err)
		}
		attrs := make(map[string]*Type, len(rawAttrs))
		for name, rt := range rawAttrs {
			at, err := DecodeType(rt)
			if err != nil {
				return nil, fmt.Errorf("object attribute %q: %w", name, err)
			}
			attrs[name] = at
		}
		t := &Type{Kind: TypeObject, AttributeTypes: attrs}
		// A third element, when present, names the optional attributes.
		if len(parts) >= 3 {
			if err := json.Unmarshal(parts[2], &t.OptionalAttributes); err != nil {
				return nil, fmt.Errorf("object optional attributes: %w", err)
			}
			sort.Strings(t.OptionalAttributes)
		}
		return t, nil

	case TypeTuple:
		if len(parts) < 2 {
			return nil, fmt.Errorf("tuple type is missing its element types")
		}
		var rawElems []json.RawMessage
		if err := json.Unmarshal(parts[1], &rawElems); err != nil {
			return nil, fmt.Errorf("tuple element types: %w", err)
		}
		elems := make([]*Type, len(rawElems))
		for i, re := range rawElems {
			et, err := DecodeType(re)
			if err != nil {
				return nil, fmt.Errorf("tuple element %d: %w", i, err)
			}
			elems[i] = et
		}
		return &Type{Kind: TypeTuple, TupleTypes: elems}, nil

	default:
		return nil, fmt.Errorf("unknown type kind %q", kind)
	}
}

// Raw terraform `providers schema -json` structures. These exist only to be
// converted into the normalized model above; nothing outside this file should
// depend on terraform's wire format.

type rawSchemas struct {
	FormatVersion   string                        `json:"format_version"`
	ProviderSchemas map[string]*rawProviderSchema `json:"provider_schemas"`
}

type rawProviderSchema struct {
	Provider          *rawSchema            `json:"provider"`
	ResourceSchemas   map[string]*rawSchema `json:"resource_schemas"`
	DataSourceSchemas map[string]*rawSchema `json:"data_source_schemas"`
}

type rawSchema struct {
	Version int       `json:"version"`
	Block   *rawBlock `json:"block"`
}

type rawBlock struct {
	Attributes  map[string]*rawAttribute `json:"attributes"`
	BlockTypes  map[string]*rawBlockType `json:"block_types"`
	Description string                   `json:"description"`
	Deprecated  bool                     `json:"deprecated"`
}

type rawAttribute struct {
	Type        json.RawMessage `json:"type"`
	NestedType  *rawNestedType  `json:"nested_type"`
	Description string          `json:"description"`
	Required    bool            `json:"required"`
	Optional    bool            `json:"optional"`
	Computed    bool            `json:"computed"`
	Sensitive   bool            `json:"sensitive"`
	Deprecated  bool            `json:"deprecated"`
}

type rawNestedType struct {
	NestingMode string                   `json:"nesting_mode"`
	Attributes  map[string]*rawAttribute `json:"attributes"`
	MinItems    int                      `json:"min_items"`
	MaxItems    int                      `json:"max_items"`
}

type rawBlockType struct {
	NestingMode string    `json:"nesting_mode"`
	Block       *rawBlock `json:"block"`
	MinItems    int       `json:"min_items"`
	MaxItems    int       `json:"max_items"`
}

// ErrNoSchemas reports that terraform produced a document with no provider
// schemas in it.
//
// This is the failure mode worth naming explicitly: `terraform providers schema
// -json` exits 0 and prints {"format_version":"1.0"} when the working directory
// was never initialized, so trusting the exit code silently yields an empty
// palette instead of an error.
type ErrNoSchemas struct {
	FormatVersion string
}

func (e *ErrNoSchemas) Error() string {
	return fmt.Sprintf("terraform returned no provider schemas (format_version %q); the workspace was probably not initialized", e.FormatVersion)
}

// ParseProvidersSchema converts raw `terraform providers schema -json` output
// into normalized schemas, keyed by fully qualified provider address.
func ParseProvidersSchema(data []byte) (map[string]*ProviderSchema, error) {
	var rs rawSchemas
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, fmt.Errorf("decoding providers schema: %w", err)
	}
	if len(rs.ProviderSchemas) == 0 {
		return nil, &ErrNoSchemas{FormatVersion: rs.FormatVersion}
	}

	out := make(map[string]*ProviderSchema, len(rs.ProviderSchemas))
	for address, rps := range rs.ProviderSchemas {
		source, _ := NormalizeSource(address)
		ps := &ProviderSchema{
			Source:      source,
			Address:     address,
			Resources:   map[string]*ResourceSchema{},
			DataSources: map[string]*ResourceSchema{},
		}
		if rps.Provider != nil {
			block, err := convertBlock(rps.Provider.Block)
			if err != nil {
				return nil, fmt.Errorf("provider %s: %w", address, err)
			}
			ps.Provider = block
		}
		for name, raw := range rps.ResourceSchemas {
			conv, err := convertSchema(name, raw)
			if err != nil {
				return nil, fmt.Errorf("provider %s: resource %s: %w", address, name, err)
			}
			ps.Resources[name] = conv
		}
		for name, raw := range rps.DataSourceSchemas {
			conv, err := convertSchema(name, raw)
			if err != nil {
				return nil, fmt.Errorf("provider %s: data source %s: %w", address, name, err)
			}
			ps.DataSources[name] = conv
		}
		out[address] = ps
	}
	return out, nil
}

func convertSchema(name string, raw *rawSchema) (*ResourceSchema, error) {
	if raw == nil {
		return &ResourceSchema{Type: name}, nil
	}
	block, err := convertBlock(raw.Block)
	if err != nil {
		return nil, err
	}
	return &ResourceSchema{Type: name, Version: raw.Version, Block: block}, nil
}

func convertBlock(raw *rawBlock) (*Block, error) {
	if raw == nil {
		return nil, nil
	}
	b := &Block{Description: raw.Description, Deprecated: raw.Deprecated}

	attrs, err := convertAttributes(raw.Attributes)
	if err != nil {
		return nil, err
	}
	b.Attributes = attrs

	names := make([]string, 0, len(raw.BlockTypes))
	for name := range raw.BlockTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rbt := raw.BlockTypes[name]
		nested, err := convertBlock(rbt.Block)
		if err != nil {
			return nil, fmt.Errorf("block %q: %w", name, err)
		}
		b.BlockTypes = append(b.BlockTypes, BlockType{
			Name:        name,
			NestingMode: NestingMode(rbt.NestingMode),
			MinItems:    rbt.MinItems,
			MaxItems:    rbt.MaxItems,
			Block:       nested,
		})
	}
	return b, nil
}

// convertAttributes returns attributes sorted by name. Terraform hands them
// over as a map, so an explicit sort is the only way output stays stable.
func convertAttributes(raw map[string]*rawAttribute) ([]Attribute, error) {
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]Attribute, 0, len(names))
	for _, name := range names {
		ra := raw[name]
		a := Attribute{
			Name:        name,
			Description: ra.Description,
			Required:    ra.Required,
			Optional:    ra.Optional,
			Computed:    ra.Computed,
			Sensitive:   ra.Sensitive,
			Deprecated:  ra.Deprecated,
		}
		if len(ra.Type) > 0 {
			t, err := DecodeType(ra.Type)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			a.Type = t
		}
		if ra.NestedType != nil {
			nestedAttrs, err := convertAttributes(ra.NestedType.Attributes)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			a.NestedType = &NestedType{
				NestingMode: NestingMode(ra.NestedType.NestingMode),
				Attributes:  nestedAttrs,
				MinItems:    ra.NestedType.MinItems,
				MaxItems:    ra.NestedType.MaxItems,
			}
		}
		out = append(out, a)
	}
	return out, nil
}
