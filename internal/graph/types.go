// Package graph defines the canonical Vishwakarma document.
//
// One document serves three roles: the on-disk save format
// (.vishwakarma.json), the HTTP API payload, and the input to codegen. There is
// deliberately no second representation to keep in sync.
package graph

import "fmt"

// SchemaVersion is the document format version. Bump it whenever a change would
// break loading an older file, and add a migration in Load.
//
// Version 2 removed the node-level provider field in favour of meta.provider.
// Version 3 gave a module's version a field of its own; it used to be among the
// attributes.
const SchemaVersion = 3

// NodeKind is the sort of top-level block a node becomes.
type NodeKind string

const (
	KindResource NodeKind = "resource"
	KindData     NodeKind = "data"
	KindModule   NodeKind = "module"
)

// NodeMode selects between schema-driven form editing and the raw HCL escape
// hatch. Raw nodes stay wired into the graph — they still participate in edges
// and ordering — but their body is authored by hand.
type NodeMode string

const (
	ModeForm NodeMode = "form"
	ModeRaw  NodeMode = "raw"
)

// Project is the whole document.
type Project struct {
	Version   int              `json:"version"`
	Name      string           `json:"name,omitempty"`
	Terraform TerraformBlock   `json:"terraform"`
	Providers []ProviderConfig `json:"providers,omitempty"`
	Groups    []Group          `json:"groups,omitempty"`
	Nodes     []Node           `json:"nodes,omitempty"`
	Edges     []Edge           `json:"edges,omitempty"`
	Variables []Variable       `json:"variables,omitempty"`
	Outputs   []Output         `json:"outputs,omitempty"`
	Locals    []Local          `json:"locals,omitempty"`
	Extras    []Extra          `json:"extras,omitempty"`
}

// Extra is verbatim HCL for top-level blocks the document has no model for,
// such as moved, check, or import blocks. It keeps them in the project instead
// of losing them.
type Extra struct {
	ID   string `json:"id"`
	File string `json:"file,omitempty"` // defaults to main.tf
	HCL  string `json:"hcl"`
}

// TerraformBlock is the `terraform { ... }` settings block.
type TerraformBlock struct {
	RequiredVersion string   `json:"requiredVersion,omitempty"`
	Backend         *Backend `json:"backend,omitempty"`
}

// Backend is an optional state backend configuration.
type Backend struct {
	Type   string           `json:"type"`
	Config map[string]Value `json:"config,omitempty"`
}

// ProviderConfig is one `provider "x" { ... }` block plus the information
// needed to pin it in required_providers.
type ProviderConfig struct {
	Name    string           `json:"name"`              // local name, e.g. "aws"
	Source  string           `json:"source,omitempty"`  // e.g. "hashicorp/aws"
	Version string           `json:"version,omitempty"` // constraint, e.g. "~> 5.0"
	Alias   string           `json:"alias,omitempty"`
	Config  map[string]Value `json:"config,omitempty"`
	// Blocks are nested blocks such as aws's assume_role or azurerm's features.
	Blocks map[string][]Block `json:"blocks,omitempty"`
}

// Group maps a set of nodes onto an output file. This is the primary control
// the user has over how generated code is split up.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	File string `json:"file,omitempty"` // defaults to <name>.tf
}

// Position is canvas coordinates. Codegen ignores it; it round-trips so layout
// survives save/load.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Node is one resource, data source, or module instance.
type Node struct {
	ID         string             `json:"id"`
	Kind       NodeKind           `json:"kind"`
	Type       string             `json:"type"`              // e.g. "aws_vpc"; for modules, unused
	Name       string             `json:"name"`              // HCL label
	Source     string             `json:"source,omitempty"`  // module source
	Version    string             `json:"version,omitempty"` // module version constraint, for a registry source
	GroupID    string             `json:"groupId,omitempty"`
	Mode       NodeMode           `json:"mode,omitempty"`
	Attributes map[string]Value   `json:"attributes,omitempty"`
	Blocks     map[string][]Block `json:"blocks,omitempty"`
	Meta       MetaArgs           `json:"meta,omitempty"`
	Raw        string             `json:"raw,omitempty"`     // body source, iff Mode == ModeRaw
	Comment    string             `json:"comment,omitempty"` // written above the block
	Position   Position           `json:"position"`
}

// Block is a nested configuration block body.
type Block struct {
	Labels     []string           `json:"labels,omitempty"`
	Attributes map[string]Value   `json:"attributes,omitempty"`
	Blocks     map[string][]Block `json:"blocks,omitempty"`
}

// MetaArgs are the Terraform meta-arguments common to every node kind.
type MetaArgs struct {
	Count    *Value `json:"count,omitempty"`
	ForEach  *Value `json:"forEach,omitempty"`
	Provider string `json:"provider,omitempty"` // e.g. "aws.west"
	// DependsOn holds node IDs, not addresses. Codegen resolves them, so
	// renaming a node cannot leave a dangling dependency.
	DependsOn []string   `json:"dependsOn,omitempty"`
	Lifecycle *Lifecycle `json:"lifecycle,omitempty"`
}

// Lifecycle is the `lifecycle { ... }` block.
type Lifecycle struct {
	CreateBeforeDestroy *bool    `json:"createBeforeDestroy,omitempty"`
	PreventDestroy      *bool    `json:"preventDestroy,omitempty"`
	IgnoreChanges       []string `json:"ignoreChanges,omitempty"`
	ReplaceTriggeredBy  []string `json:"replaceTriggeredBy,omitempty"`
}

// EdgeKind distinguishes a real attribute reference from a bare ordering
// constraint.
type EdgeKind string

const (
	// EdgeAttribute sets SourceAttr on the source node to a reference onto the
	// target, e.g. vpc_id = aws_vpc.main.id.
	EdgeAttribute EdgeKind = "attribute"
	// EdgeDependsOn adds the target's address to the source's depends_on.
	EdgeDependsOn EdgeKind = "depends_on"
)

// Edge is a directed relationship. Source is the node that gains the reference;
// Target is the node being referenced.
type Edge struct {
	ID         string   `json:"id"`
	Source     string   `json:"source"`
	Target     string   `json:"target"`
	Kind       EdgeKind `json:"kind"`
	SourceAttr string   `json:"sourceAttr,omitempty"` // e.g. "vpc_id"
	TargetAttr string   `json:"targetAttr,omitempty"` // e.g. "id"
	// TargetInstance selects which instance of a count or for_each target an
	// attribute edge refers to. It is an HCL index expression (0, "web",
	// count.index, each.key) or "*" for every instance. It is required when the
	// target repeats, because a bare reference to it is not valid Terraform.
	TargetInstance string `json:"targetInstance,omitempty"`
}

// Variable is an input variable declaration. Variables always land in
// variables.tf regardless of node grouping, per standard module convention.
type Variable struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"` // HCL type expression, e.g. "list(string)"
	Description string `json:"description,omitempty"`
	Default     *Value `json:"default,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
	Nullable    *bool  `json:"nullable,omitempty"`
}

// Output is an output value declaration. DependsOn holds node IDs, resolved to
// addresses at generation time.
type Output struct {
	Name        string   `json:"name"`
	Value       Value    `json:"value"`
	Description string   `json:"description,omitempty"`
	Sensitive   bool     `json:"sensitive,omitempty"`
	DependsOn   []string `json:"dependsOn,omitempty"`
}

// Local is a single named local value. This is a slice rather than a map so
// author ordering survives — locals often read as a sequence building on each
// other, even though Terraform resolves them as a DAG.
type Local struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
}

// Address returns the Terraform address of the node, e.g. "aws_vpc.main",
// "data.aws_ami.ubuntu", or "module.vpc".
func (n Node) Address() string {
	switch n.Kind {
	case KindData:
		return fmt.Sprintf("data.%s.%s", n.Type, n.Name)
	case KindModule:
		return "module." + n.Name
	default:
		return fmt.Sprintf("%s.%s", n.Type, n.Name)
	}
}

// AddressParts returns Address split into traversal components, suitable for
// building a reference Value.
func (n Node) AddressParts() []string {
	switch n.Kind {
	case KindData:
		return []string{"data", n.Type, n.Name}
	case KindModule:
		return []string{"module", n.Name}
	default:
		return []string{n.Type, n.Name}
	}
}

// NodeByID finds a node by ID.
func (p *Project) NodeByID(id string) (*Node, bool) {
	for i := range p.Nodes {
		if p.Nodes[i].ID == id {
			return &p.Nodes[i], true
		}
	}
	return nil, false
}

// GroupByID finds a group by ID.
func (p *Project) GroupByID(id string) (*Group, bool) {
	for i := range p.Groups {
		if p.Groups[i].ID == id {
			return &p.Groups[i], true
		}
	}
	return nil, false
}
