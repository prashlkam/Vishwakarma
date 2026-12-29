package server

import (
	"encoding/json"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/export"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/hclimport"
	"github.com/prashanth/vishwakarma/internal/schema"
)

// The types below are the HTTP API. TypeScript definitions are generated from
// them by cmd/gentypes, so the canvas and the server cannot drift apart.

// StatusResponse answers GET /api/status.
type StatusResponse struct {
	Version     string `json:"version"`
	ProjectPath string `json:"projectPath"`
	Dir         string `json:"dir"`
	Terraform   bool   `json:"terraform"`
	// CanImport is set when there is Terraform here but no project yet.
	CanImport bool `json:"canImport"`
}

// ProjectResponse answers GET and PUT /api/project. Revision is empty when the
// project has not been saved yet.
type ProjectResponse struct {
	Project  *graph.Project `json:"project"`
	Revision string         `json:"revision"`
}

// ConflictResponse is the error for a save based on an old revision. Revision is
// that of the file as it is now.
type ConflictResponse struct {
	Error    string `json:"error"`
	Revision string `json:"revision"`
}

// ProjectRequest is the body of PUT /api/project and of every request that
// works on a project. Each uses the fields it needs.
type ProjectRequest struct {
	Project json.RawMessage `json:"project"`
	// Revision is the one the changes were based on.
	Revision string `json:"revision,omitempty"`
	// Terraform asks validate to run terraform.
	Terraform bool `json:"terraform,omitempty"`
	// Source and Target are nodes to suggest connections between.
	Source string `json:"source,omitempty"`
	Target string `json:"target,omitempty"`
	// Node and Mode ask convert to switch a node's mode.
	Node string         `json:"node,omitempty"`
	Mode graph.NodeMode `json:"mode,omitempty"`
	// Confirmed maps edited files to the hash that was reviewed.
	Confirmed map[string]string `json:"confirmed,omitempty"`
}

// OutputFile is a generated file.
type OutputFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// MissingSchema is a provider or module whose schema is not available. Module
// and Version are set instead of Ref if it is a module.
type MissingSchema struct {
	Ref     string `json:"ref,omitempty"`
	Module  string `json:"module,omitempty"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error"`
	// Fetchable is set when fetching the schema would help.
	Fetchable bool `json:"fetchable"`
}

// GenerateResponse answers POST /api/generate.
type GenerateResponse struct {
	Files      []OutputFile            `json:"files"`
	Nodes      map[string]codegen.Span `json:"nodes"`
	Warnings   []codegen.Warning       `json:"warnings"`
	References []codegen.Dependency    `json:"references"`
	Missing    []MissingSchema         `json:"missing"`
	// Problems says why there are no files.
	Problems []Diagnostic `json:"problems"`
}

// Diagnostic is a problem from any of the checks.
type Diagnostic struct {
	NodeID   string `json:"nodeId,omitempty"`
	EdgeID   string `json:"edgeId,omitempty"`
	Field    string `json:"field,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Detail   string `json:"detail,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// ValidateResponse answers POST /api/validate.
type ValidateResponse struct {
	Valid       bool            `json:"valid"`
	Diagnostics []Diagnostic    `json:"diagnostics"`
	Missing     []MissingSchema `json:"missing"`
}

// ExportResponse answers POST /api/diff and POST /api/export. Export replies
// with status 409 and Written unset if a file needs confirmation.
type ExportResponse struct {
	Written bool            `json:"written"`
	Changes []export.Change `json:"changes"`
}

// ImportResponse answers POST /api/import. The project is not saved.
type ImportResponse struct {
	Project *graph.Project   `json:"project"`
	Notes   []hclimport.Note `json:"notes"`
}

// CheckRawRequest is the body of POST /api/check-raw.
type CheckRawRequest struct {
	Raw string `json:"raw"`
}

// CheckRawResponse answers it.
type CheckRawResponse struct {
	Errors []hclimport.SyntaxError `json:"errors"`
}

// TypeSummary is one entry in the palette.
type TypeSummary struct {
	Kind graph.NodeKind `json:"kind"`
	Type string         `json:"type"`
}

// TypesResponse answers GET /api/types.
type TypesResponse struct {
	Version string        `json:"version"`
	Types   []TypeSummary `json:"types"`
	Total   int           `json:"total"`
}

// SchemaResponse answers GET /api/schema: one type, never a whole provider. It
// also answers GET /api/module.
type SchemaResponse struct {
	Block *schema.Block `json:"block"`
	// Settable lists top-level arguments in the order they are written.
	Settable []string `json:"settable"`
	// Outputs is what edges can refer to on a module. For anything else, that is
	// the block's own attributes.
	Outputs []schema.Attribute `json:"outputs,omitempty"`
	// Version is the exact version of a module from a registry.
	Version string `json:"version,omitempty"`
}

// SchemasResponse answers GET /api/schemas.
type SchemasResponse struct {
	Schemas []schema.Metadata `json:"schemas"`
}

// FetchRequest is the body of POST /api/schemas/fetch. It names either a
// provider or a module.
type FetchRequest struct {
	Ref     string `json:"ref,omitempty"`
	Module  string `json:"module,omitempty"`
	Version string `json:"version,omitempty"`
}

// FetchEvent is one line of the reply to it. The last one has Done, the
// source of what was fetched, or Error.
type FetchEvent struct {
	Log     string `json:"log,omitempty"`
	Done    string `json:"done,omitempty"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ErrorResponse is the body of any other failure.
type ErrorResponse struct {
	Error string `json:"error"`
}
