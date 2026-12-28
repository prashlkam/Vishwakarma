package tfcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Diagnostic is one problem terraform found. NodeID is empty when it does not
// belong to a node, as with an output or a provider block.
type Diagnostic struct {
	NodeID   string `json:"nodeId,omitempty"`
	Address  string `json:"address,omitempty"`
	Severity string `json:"severity"`
	Summary  string `json:"message"`
	Detail   string `json:"detail,omitempty"`
	// File is the generated file's name or, for a problem inside a module, the
	// path of the module's own file.
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}

// tfDiagnostic is terraform's JSON form.
type tfDiagnostic struct {
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	Range    *struct {
		Filename string `json:"filename"`
		Start    struct {
			Line int `json:"line"`
		} `json:"start"`
	} `json:"range"`
}

func decodeValidate(raw []byte) ([]tfDiagnostic, error) {
	var out struct {
		// A pointer, so that some other JSON document is not read as success.
		Valid       *bool          `json:"valid"`
		Diagnostics []tfDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decoding terraform validate output: %w", err)
	}
	if out.Valid == nil {
		return nil, fmt.Errorf("terraform validate output does not say whether the configuration is valid")
	}
	if !*out.Valid && len(out.Diagnostics) == 0 {
		return nil, fmt.Errorf("terraform validate rejected the configuration without saying why")
	}
	return out.Diagnostics, nil
}

// decodeInit picks the diagnostics out of `terraform init -json`, which writes
// one JSON object per line. Older versions do not support the flag; their
// output yields nothing.
func decodeInit(raw []byte) []tfDiagnostic {
	var out []tfDiagnostic
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var entry struct {
			Diagnostic *tfDiagnostic `json:"diagnostic"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Diagnostic != nil {
			out = append(out, *entry.Diagnostic)
		}
	}
	return out
}

func anyLocated(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.NodeID != "" && d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// anyUnlocated reports whether terraform raised an error without a position,
// which is how it describes trouble with the workspace, such as a provider that
// is not installed.
func anyUnlocated(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.File == "" && d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// mapper attributes positions in the workspace to nodes.
type mapper struct {
	sourceMap *codegen.SourceMap
	workDir   string
	nodes     []graph.Node
	// moduleDirs maps the real directory of a local module to its node.
	moduleDirs map[string]graph.Node
	// declared holds the local names of providers the project gives a source.
	declared map[string]bool
}

func newMapper(p *graph.Project, sm *codegen.SourceMap, workDir, baseDir string) *mapper {
	m := &mapper{sourceMap: sm, workDir: realPath(workDir), nodes: p.Nodes, moduleDirs: map[string]graph.Node{}, declared: map[string]bool{}}
	for _, pc := range p.Providers {
		if pc.Source != "" {
			m.declared[pc.Name] = true
		}
	}
	for i, n := range p.Nodes {
		if n.Kind != graph.KindModule || !isLocalSource(n.Source) {
			continue
		}
		dir := realPath(filepath.Join(baseDir, filepath.FromSlash(n.Source)))
		if _, taken := m.moduleDirs[dir]; !taken {
			m.moduleDirs[dir] = n
		}
		// Where links are not possible, terraform reads and reports a copy.
		if copied := realPath(filepath.Join(workDir, modulesDir, moduleLink(i))); copied != dir {
			m.moduleDirs[copied] = n
		}
	}
	return m
}

// realPath resolves symlinks, which terraform does before reporting a path.
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func (m *mapper) mapAll(in []tfDiagnostic) []Diagnostic {
	out := make([]Diagnostic, 0, len(in))
	for _, d := range in {
		mapped := Diagnostic{Severity: d.Severity, Summary: d.Summary, Detail: d.Detail}
		if d.Range != nil {
			mapped.File, mapped.Line = d.Range.Filename, d.Range.Start.Line
			node, ok := m.nodeAt(mapped.File, mapped.Line)
			if ok {
				mapped.NodeID, mapped.Address = node.ID, node.Address()
			}
			if filepath.Dir(mapped.File) != "." {
				// Relative to a workspace the user never sees.
				mapped.File = m.absolute(mapped.File)
			}
		}
		out = append(out, mapped)
	}
	return out
}

// mapInit is mapAll for init, which reports an unknown provider without saying
// where it is used. Usually that is a misspelled resource type, so the problem
// is reported on every node that implies the provider.
func (m *mapper) mapInit(in []tfDiagnostic) []Diagnostic {
	var out []Diagnostic
	for i, d := range m.mapAll(in) {
		var nodes []graph.Node
		// Other failures, such as having no network, are not the node's fault.
		if in[i].Range == nil && strings.Contains(strings.Join(strings.Fields(d.Detail), " "), "does not have a provider named") {
			nodes = m.nodesImplying(d.Detail)
		}
		if len(nodes) == 0 {
			out = append(out, d)
		}
		for _, n := range nodes {
			d.NodeID, d.Address = n.ID, n.Address()
			out = append(out, d)
		}
	}
	return out
}

// nodesImplying lists nodes whose undeclared provider is named in a message.
func (m *mapper) nodesImplying(message string) []graph.Node {
	mentioned := map[string]bool{}
	for _, word := range strings.Fields(message) {
		word = strings.Trim(word, `.,:;"'`)
		mentioned[strings.TrimPrefix(word, schema.DefaultRegistry+"/")] = true
	}
	var out []graph.Node
	for _, n := range m.nodes {
		name := schema.ProviderLocalName(n)
		if name != "" && !m.declared[name] && mentioned["hashicorp/"+name] {
			out = append(out, n)
		}
	}
	return out
}

func (m *mapper) absolute(file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	return filepath.Join(m.workDir, file)
}

// nodeAt finds the node a position belongs to. A position inside a module's
// own files belongs to the node that uses the module.
func (m *mapper) nodeAt(file string, line int) (graph.Node, bool) {
	if filepath.Dir(file) == "." {
		for _, n := range m.nodes {
			span, ok := m.sourceMap.Nodes[n.ID]
			if ok && span.File == file && span.StartLine <= line && line <= span.EndLine {
				return n, true
			}
		}
		return graph.Node{}, false
	}

	path := m.absolute(file)
	// Modules from elsewhere are installed under the name of the module block,
	// with nested ones as "parent.child".
	installed := filepath.Join(m.workDir, dataDir, "modules") + string(filepath.Separator)
	if rest, ok := strings.CutPrefix(path, installed); ok {
		name, _, _ := strings.Cut(rest, string(filepath.Separator))
		name, _, _ = strings.Cut(name, ".")
		for _, n := range m.nodes {
			if n.Kind == graph.KindModule && n.Name == name {
				return n, true
			}
		}
		return graph.Node{}, false
	}
	n, ok := m.moduleDirs[filepath.Dir(path)]
	return n, ok
}
