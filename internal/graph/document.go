package graph

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// identRE matches a valid HCL identifier, which constrains node names, variable
// names, and provider local names.
var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// Load reads a project document from JSON.
func Load(r io.Reader) (*Project, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("graph: reading project: %w", err)
	}

	// The version decides how the rest is read, so look at it before decoding
	// strictly.
	var header struct {
		Version int `json:"version"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&header); err != nil {
		return nil, fmt.Errorf("graph: decoding project: %w", err)
	}
	if header.Version > SchemaVersion {
		return nil, fmt.Errorf("graph: document version %d is newer than supported version %d", header.Version, SchemaVersion)
	}
	if data, err = migrate(data, header.Version); err != nil {
		return nil, fmt.Errorf("graph: migrating project: %w", err)
	}

	var p Project
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("graph: decoding project: %w", err)
	}
	p.Version = SchemaVersion
	return &p, nil
}

// LoadFile reads a project document from a path.
func LoadFile(path string) (*Project, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Load(f)
}

// Save writes the document as indented JSON.
func (p *Project) Save(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(p)
}

// ValidationError is a single structural problem with the document. NodeID is
// set when the problem can be attributed to a node, so the UI can surface it on
// the canvas rather than in a toast.
type ValidationError struct {
	NodeID  string `json:"nodeId,omitempty"`
	EdgeID  string `json:"edgeId,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string {
	switch {
	case e.NodeID != "":
		return fmt.Sprintf("node %s: %s", e.NodeID, e.Message)
	case e.EdgeID != "":
		return fmt.Sprintf("edge %s: %s", e.EdgeID, e.Message)
	default:
		return e.Message
	}
}

// ValidationErrors is the aggregate returned by Validate.
type ValidationErrors []ValidationError

func (errs ValidationErrors) Error() string {
	msgs := make([]string, len(errs))
	for i, e := range errs {
		msgs[i] = e.Error()
	}
	return strings.Join(msgs, "; ")
}

// Validate checks structural invariants that codegen relies on. It deliberately
// does not check anything requiring a provider schema — that is a separate,
// later pass — so this stays usable before any provider is installed.
func (p *Project) Validate() error {
	var errs ValidationErrors

	seenIDs := map[string]bool{}
	seenAddrs := map[string]string{}
	for _, n := range p.Nodes {
		if n.ID == "" {
			errs = append(errs, ValidationError{Message: "node has empty id"})
			continue
		}
		if seenIDs[n.ID] {
			errs = append(errs, ValidationError{NodeID: n.ID, Message: "duplicate node id"})
		}
		seenIDs[n.ID] = true

		switch n.Kind {
		case KindResource, KindData, KindModule:
		case "":
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "kind", Message: "kind is required"})
		default:
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "kind", Message: fmt.Sprintf("unknown kind %q", n.Kind)})
		}

		if !identRE.MatchString(n.Name) {
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "name", Message: fmt.Sprintf("%q is not a valid HCL identifier", n.Name)})
		}
		if n.Kind != KindModule && n.Type == "" {
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "type", Message: "type is required"})
		}
		if n.Kind == KindModule && n.Source == "" {
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "source", Message: "module source is required"})
		}

		// Two nodes producing the same address would generate duplicate blocks
		// that terraform validate rejects with a confusing message, so catch it
		// here where we can point at both nodes.
		if addr := n.Address(); addr != "." && n.Name != "" {
			if prev, ok := seenAddrs[addr]; ok {
				errs = append(errs, ValidationError{NodeID: n.ID, Message: fmt.Sprintf("address %s already used by node %s", addr, prev)})
			}
			seenAddrs[addr] = n.ID
		}

		if n.Mode == ModeRaw && strings.TrimSpace(n.Raw) == "" {
			errs = append(errs, ValidationError{NodeID: n.ID, Field: "raw", Message: "node is in raw mode but has no HCL body"})
		}
		if n.Meta.Count != nil && n.Meta.ForEach != nil {
			errs = append(errs, ValidationError{NodeID: n.ID, Message: "count and for_each are mutually exclusive"})
		}
		if n.GroupID != "" {
			if _, ok := p.GroupByID(n.GroupID); !ok {
				errs = append(errs, ValidationError{NodeID: n.ID, Field: "groupId", Message: fmt.Sprintf("unknown group %q", n.GroupID)})
			}
		}
	}

	for _, e := range p.Edges {
		src, srcOK := p.NodeByID(e.Source)
		if !srcOK {
			errs = append(errs, ValidationError{EdgeID: e.ID, Message: fmt.Sprintf("unknown source node %q", e.Source)})
		}
		tgt, tgtOK := p.NodeByID(e.Target)
		if !tgtOK {
			errs = append(errs, ValidationError{EdgeID: e.ID, Message: fmt.Sprintf("unknown target node %q", e.Target)})
		}
		switch e.Kind {
		case EdgeAttribute:
			if e.SourceAttr == "" {
				errs = append(errs, ValidationError{EdgeID: e.ID, Message: "attribute edge needs sourceAttr"})
			}
			if e.TargetAttr == "" {
				errs = append(errs, ValidationError{EdgeID: e.ID, Message: "attribute edge needs targetAttr"})
			}
			if tgtOK {
				// Edges out of raw nodes are never written, only warned about,
				// so there is no reference here to be ambiguous.
				raw := srcOK && src.Mode == ModeRaw
				repeats := tgt.Repetition()
				switch {
				case e.TargetInstance == "" && repeats != RepeatNone && !raw:
					errs = append(errs, ValidationError{EdgeID: e.ID, Field: "targetInstance", Message: fmt.Sprintf(
						"%s uses %s, so the edge must choose an instance: set targetInstance to an index or key, or \"*\" for all", tgt.Address(), repeats)})
				case e.TargetInstance != "" && repeats == RepeatNone:
					errs = append(errs, ValidationError{EdgeID: e.ID, Field: "targetInstance", Message: fmt.Sprintf(
						"targetInstance is set, but %s does not use count or for_each", tgt.Address())})
				case e.TargetInstance != "" && !validInstance(e.TargetInstance):
					errs = append(errs, ValidationError{EdgeID: e.ID, Field: "targetInstance", Message: fmt.Sprintf(
						"%q is not a valid instance index", e.TargetInstance)})
				}
			}
			// An edge writing an attribute the user also set by hand is
			// ambiguous; the edge wins, but say so rather than silently
			// discarding their input.
			if srcOK && e.SourceAttr != "" {
				if v, ok := src.Attributes[e.SourceAttr]; ok && v.IsSet() {
					errs = append(errs, ValidationError{
						NodeID:  e.Source,
						EdgeID:  e.ID,
						Field:   e.SourceAttr,
						Message: fmt.Sprintf("attribute %q is set both directly and by an edge", e.SourceAttr),
					})
				}
			}
		case EdgeDependsOn:
			if e.TargetInstance != "" {
				errs = append(errs, ValidationError{EdgeID: e.ID, Field: "targetInstance", Message: "depends_on applies to the whole target, not one instance"})
			}
		case "":
			errs = append(errs, ValidationError{EdgeID: e.ID, Message: "edge kind is required"})
		default:
			errs = append(errs, ValidationError{EdgeID: e.ID, Message: fmt.Sprintf("unknown edge kind %q", e.Kind)})
		}
		if e.Source == e.Target {
			errs = append(errs, ValidationError{EdgeID: e.ID, Message: "edge is a self-loop"})
		}
	}

	seenVars := map[string]bool{}
	for _, v := range p.Variables {
		if !identRE.MatchString(v.Name) {
			errs = append(errs, ValidationError{Field: "variables", Message: fmt.Sprintf("%q is not a valid variable name", v.Name)})
		}
		if seenVars[v.Name] {
			errs = append(errs, ValidationError{Field: "variables", Message: fmt.Sprintf("duplicate variable %q", v.Name)})
		}
		seenVars[v.Name] = true
	}

	seenOuts := map[string]bool{}
	for _, o := range p.Outputs {
		if !identRE.MatchString(o.Name) {
			errs = append(errs, ValidationError{Field: "outputs", Message: fmt.Sprintf("%q is not a valid output name", o.Name)})
		}
		if seenOuts[o.Name] {
			errs = append(errs, ValidationError{Field: "outputs", Message: fmt.Sprintf("duplicate output %q", o.Name)})
		}
		seenOuts[o.Name] = true
	}

	// Nodes without a group land in main.tf, so its spelling is always taken.
	seenFiles := map[string]string{
		FileMain: FileMain, FileProviders: FileProviders, FileVariables: FileVariables,
		FileOutputs: FileOutputs, FileLocals: FileLocals,
	}
	for _, g := range p.Groups {
		if g.ID == "" {
			errs = append(errs, ValidationError{Field: "groups", Message: "group has empty id"})
		}
		if g.Name == "" {
			errs = append(errs, ValidationError{Field: "groups", Message: fmt.Sprintf("group %s has empty name", g.ID)})
		}

		// Sharing a file between groups is fine; names differing only by case
		// are not, since one would overwrite the other on some systems.
		name := g.FileName()
		if err := checkFileName(name); err != nil {
			errs = append(errs, ValidationError{Field: "groups", Message: fmt.Sprintf("group %s: %v", g.ID, err)})
		} else if prev, ok := seenFiles[strings.ToLower(name)]; ok && prev != name {
			errs = append(errs, ValidationError{Field: "groups", Message: fmt.Sprintf("group %s: file %q differs from %q only by case", g.ID, name, prev)})
		} else {
			seenFiles[strings.ToLower(name)] = name
		}
	}

	for _, x := range p.Extras {
		if x.File == "" {
			continue
		}
		// Unlike a group, an extra block may sit in a file codegen also writes.
		if !fileNameRE.MatchString(x.File) {
			errs = append(errs, ValidationError{Field: "extras", Message: fmt.Sprintf("extra block %s: %q is not a plain .tf file name", x.ID, x.File)})
		} else if prev, ok := seenFiles[strings.ToLower(x.File)]; ok && prev != x.File {
			errs = append(errs, ValidationError{Field: "extras", Message: fmt.Sprintf("extra block %s: file %q differs from %q only by case", x.ID, x.File, prev)})
		}
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}
