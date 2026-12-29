package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// resolved is a node with its edge-derived attributes and dependencies already
// merged in, so emission is a pure rendering step with no graph lookups.
type resolved struct {
	node      graph.Node
	attrs     map[string]graph.Value
	dependsOn []string // Terraform addresses, already sorted
}

// orderAttributes returns attribute names in emission order: canonical order
// first (schema order once a schema is wired in), then anything left over
// alphabetically. Unset attributes are dropped.
//
// Deterministic ordering is what makes the output diffable — without it, a
// no-op edit produces a scrambled file and the tool becomes unusable in review.
func orderAttributes(attrs map[string]graph.Value, canonical []string) []string {
	remaining := make(map[string]bool, len(attrs))
	for name, v := range attrs {
		if v.IsSet() {
			remaining[name] = true
		}
	}

	out := make([]string, 0, len(remaining))
	for _, name := range canonical {
		if remaining[name] {
			out = append(out, name)
			delete(remaining, name)
		}
	}

	rest := make([]string, 0, len(remaining))
	for name := range remaining {
		rest = append(rest, name)
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// emitNode writes a resource, data, or module block.
//
// Body order is fixed: meta-arguments, then attributes, then nested blocks,
// then depends_on and lifecycle last. That mirrors how experienced authors
// write HCL by hand — the shape of the thing first, its wiring last.
func (g *generator) emitNode(body *hclwrite.Body, r resolved) error {
	n := r.node

	var block *hclwrite.Block
	switch n.Kind {
	case graph.KindResource:
		block = body.AppendNewBlock("resource", []string{n.Type, n.Name})
	case graph.KindData:
		block = body.AppendNewBlock("data", []string{n.Type, n.Name})
	case graph.KindModule:
		block = body.AppendNewBlock("module", []string{n.Name})
	default:
		return &NodeError{n.ID, fmt.Errorf("unknown kind %q", n.Kind)}
	}
	nb := block.Body()

	// Meta-arguments that change how many instances exist go first, because
	// they change how everything below them is read.
	if n.Meta.Count != nil {
		if err := setAttribute(nb, "count", *n.Meta.Count); err != nil {
			return &NodeError{n.ID, err}
		}
	}
	if n.Meta.ForEach != nil {
		if err := setAttribute(nb, "for_each", *n.Meta.ForEach); err != nil {
			return &NodeError{n.ID, err}
		}
	}
	if n.Meta.Provider != "" {
		toks, err := exprTokens(n.Meta.Provider)
		if err != nil {
			return &NodeError{n.ID, fmt.Errorf("provider: %w", err)}
		}
		nb.SetAttributeRaw("provider", toks)
	}
	if n.Kind == graph.KindModule && n.Source != "" {
		nb.SetAttributeValue("source", cvString(n.Source))
		if n.Version != "" {
			nb.SetAttributeValue("version", cvString(n.Version))
		}
	}

	if n.Mode == graph.ModeRaw {
		// The escape hatch: the body is the user's, verbatim. hclwrite
		// re-indents it on output, so it still lands formatted.
		if err := appendRawBody(nb, n.Raw); err != nil {
			return &NodeError{n.ID, err}
		}
		// depends_on and lifecycle still apply to raw nodes — they come from
		// the graph, not the body.
		if err := emitTrailer(nb, r, true); err != nil {
			return &NodeError{n.ID, err}
		}
		return nil
	}

	canonical := g.canonicalOrder(n)
	names := orderAttributes(r.attrs, canonical)
	for _, name := range names {
		if err := setAttribute(nb, name, r.attrs[name]); err != nil {
			return &NodeError{n.ID, err}
		}
	}

	// depends_on is an attribute, so it stays with the attribute list rather
	// than floating after the nested blocks.
	if err := setAddressList(nb, "depends_on", r.dependsOn); err != nil {
		return &NodeError{n.ID, err}
	}
	hasContent := len(names) > 0 || len(r.dependsOn) > 0

	if err := emitNestedBlocks(nb, n.Blocks, hasContent, g.nestedOrder(n)); err != nil {
		return &NodeError{n.ID, err}
	}
	hasContent = hasContent || len(n.Blocks) > 0

	if err := emitLifecycle(nb, n.Meta.Lifecycle, hasContent); err != nil {
		return &NodeError{n.ID, err}
	}
	return nil
}

// emitTrailer writes the graph-derived tail of a raw-mode node.
func emitTrailer(body *hclwrite.Body, r resolved, hasContent bool) error {
	if len(r.dependsOn) > 0 {
		if hasContent {
			body.AppendNewline()
		}
		if err := setAddressList(body, "depends_on", r.dependsOn); err != nil {
			return err
		}
		hasContent = true
	}
	return emitLifecycle(body, r.node.Meta.Lifecycle, hasContent)
}

// emitNestedBlocks writes nested configuration blocks, sorted by block type for
// determinism while preserving author order within a type.
//
// precededByContent tells it whether the body already has attributes above, so
// a blank line can separate them. Hand-written HCL always has that break, and
// its absence is the most obvious tell that a file was machine-generated.
//
// order gives the attribute order for a block, by the block names leading to it.
// A dynamic block counts as the block it generates, and so does its content.
func emitNestedBlocks(body *hclwrite.Body, blocks map[string][]graph.Block, precededByContent bool, order func(path []string) []string, path ...string) error {
	types := make([]string, 0, len(blocks))
	for t := range blocks {
		types = append(types, t)
	}
	sort.Strings(types)

	for _, t := range types {
		for _, b := range blocks[t] {
			if precededByContent {
				body.AppendNewline()
			}
			precededByContent = true

			nested := body.AppendNewBlock(t, b.Labels)
			nb := nested.Body()
			if t == "dynamic" && len(b.Labels) == 1 {
				if err := emitDynamic(nb, b, order, append(path[:len(path):len(path)], b.Labels[0])); err != nil {
					return fmt.Errorf("block %q: %w", t, err)
				}
				continue
			}
			here := append(path[:len(path):len(path)], t)
			names := orderAttributes(b.Attributes, order(here))
			for _, name := range names {
				if err := setAttribute(nb, name, b.Attributes[name]); err != nil {
					return fmt.Errorf("block %q: %w", t, err)
				}
			}
			if err := emitNestedBlocks(nb, b.Blocks, len(names) > 0, order, here...); err != nil {
				return err
			}
		}
	}
	return nil
}

// emitDynamic writes the inside of a dynamic block. path names the block it
// generates.
func emitDynamic(body *hclwrite.Body, b graph.Block, order func([]string) []string, path []string) error {
	for _, name := range orderAttributes(b.Attributes, []string{"for_each", "iterator", "labels"}) {
		if err := setAttribute(body, name, b.Attributes[name]); err != nil {
			return err
		}
	}
	for _, content := range b.Blocks["content"] {
		nb := body.AppendNewBlock("content", nil).Body()
		names := orderAttributes(content.Attributes, order(path))
		for _, name := range names {
			if err := setAttribute(nb, name, content.Attributes[name]); err != nil {
				return err
			}
		}
		if err := emitNestedBlocks(nb, content.Blocks, len(names) > 0, order, path...); err != nil {
			return err
		}
	}
	return nil
}

func emitLifecycle(body *hclwrite.Body, lc *graph.Lifecycle, precededByContent bool) error {
	if lc == nil {
		return nil
	}
	if lc.CreateBeforeDestroy == nil && lc.PreventDestroy == nil &&
		len(lc.IgnoreChanges) == 0 && len(lc.ReplaceTriggeredBy) == 0 {
		return nil
	}
	if precededByContent {
		body.AppendNewline()
	}
	lb := body.AppendNewBlock("lifecycle", nil).Body()
	if lc.CreateBeforeDestroy != nil {
		lb.SetAttributeValue("create_before_destroy", cvBool(*lc.CreateBeforeDestroy))
	}
	if lc.PreventDestroy != nil {
		lb.SetAttributeValue("prevent_destroy", cvBool(*lc.PreventDestroy))
	}
	// ignore_changes and replace_triggered_by take bare references, not strings.
	if err := setAddressList(lb, "ignore_changes", lc.IgnoreChanges); err != nil {
		return err
	}
	return setAddressList(lb, "replace_triggered_by", lc.ReplaceTriggeredBy)
}

// appendRawBody splices hand-written HCL into a block body.
//
// The trailing newline matters: without it the token stream ends mid-line, and
// any newline appended afterwards is swallowed as that line's terminator
// instead of separating what follows.
func appendRawBody(body *hclwrite.Body, raw string) error {
	if !strings.HasSuffix(raw, "\n") {
		raw += "\n"
	}
	parsed, diags := hclwrite.ParseConfig([]byte(raw), "raw.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return fmt.Errorf("raw HCL: %s", diags.Error())
	}
	body.AppendUnstructuredTokens(parsed.Body().BuildTokens(nil))
	return nil
}

// appendExtra writes verbatim top-level blocks.
func appendExtra(body *hclwrite.Body, x graph.Extra) error {
	parsed, diags := hclwrite.ParseConfig([]byte(x.HCL), "extra.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		return fmt.Errorf("extra block %s: %s", x.ID, diags.Error())
	}
	if len(parsed.Body().Attributes()) > 0 {
		return fmt.Errorf("extra block %s: only blocks can appear at the top level of a file", x.ID)
	}
	return appendRawBody(body, strings.Trim(x.HCL, "\n"))
}

// nestedOrder looks up attribute orders for a node's nested blocks.
func (g *generator) nestedOrder(n graph.Node) func([]string) []string {
	if g.opts.Ordering == nil {
		return noOrder
	}
	return func(path []string) []string { return g.opts.Ordering.NestedAttributeOrder(n, path) }
}

func noOrder([]string) []string { return nil }

// emitTerraformBlock writes the terraform settings block, including
// required_providers assembled from the project's provider list.
func (g *generator) emitTerraformBlock(body *hclwrite.Body, p *graph.Project) error {
	tf := p.Terraform
	pinned := providersWithSource(p.Providers)
	if tf.RequiredVersion == "" && tf.Backend == nil && len(pinned) == 0 {
		return nil
	}

	tb := body.AppendNewBlock("terraform", nil).Body()
	if tf.RequiredVersion != "" {
		tb.SetAttributeValue("required_version", cvString(tf.RequiredVersion))
	}

	if len(pinned) > 0 {
		rp := tb.AppendNewBlock("required_providers", nil).Body()
		for _, pc := range pinned {
			fields := map[string]string{"source": pc.Source}
			if pc.Version != "" {
				fields["version"] = pc.Version
			}
			toks, err := objectTokens(fields)
			if err != nil {
				return fmt.Errorf("required_providers %q: %w", pc.Name, err)
			}
			rp.SetAttributeRaw(pc.Name, toks)
		}
	}

	if tf.Backend != nil {
		bb := tb.AppendNewBlock("backend", []string{tf.Backend.Type}).Body()
		for _, name := range orderAttributes(tf.Backend.Config, nil) {
			if err := setAttribute(bb, name, tf.Backend.Config[name]); err != nil {
				return fmt.Errorf("backend: %w", err)
			}
		}
	}
	return nil
}

// emitProvider writes one provider block. Providers without an alias or any
// configuration still get a block, since that is where region and default_tags
// normally live.
func (g *generator) emitProvider(body *hclwrite.Body, pc graph.ProviderConfig) error {
	pb := body.AppendNewBlock("provider", []string{pc.Name}).Body()
	if pc.Alias != "" {
		pb.SetAttributeValue("alias", cvString(pc.Alias))
	}
	for _, name := range orderAttributes(pc.Config, nil) {
		if err := setAttribute(pb, name, pc.Config[name]); err != nil {
			return fmt.Errorf("provider %q: %w", pc.Name, err)
		}
	}
	if err := emitNestedBlocks(pb, pc.Blocks, pc.Alias != "" || len(pc.Config) > 0, noOrder); err != nil {
		return fmt.Errorf("provider %q: %w", pc.Name, err)
	}
	return nil
}

// emitVariable writes a variable block. Attribute order follows the convention
// used across the Terraform registry: description, type, default, then flags.
func (g *generator) emitVariable(body *hclwrite.Body, v graph.Variable) error {
	vb := body.AppendNewBlock("variable", []string{v.Name}).Body()
	if v.Description != "" {
		vb.SetAttributeValue("description", cvString(v.Description))
	}
	if v.Type != "" {
		toks, err := exprTokens(v.Type)
		if err != nil {
			return fmt.Errorf("variable %q: type: %w", v.Name, err)
		}
		vb.SetAttributeRaw("type", toks)
	}
	if v.Default != nil {
		if err := setAttribute(vb, "default", *v.Default); err != nil {
			return fmt.Errorf("variable %q: %w", v.Name, err)
		}
	}
	if v.Sensitive {
		vb.SetAttributeValue("sensitive", cvBool(true))
	}
	if v.Nullable != nil {
		vb.SetAttributeValue("nullable", cvBool(*v.Nullable))
	}
	return nil
}

func (g *generator) emitOutput(body *hclwrite.Body, o graph.Output) error {
	ob := body.AppendNewBlock("output", []string{o.Name}).Body()
	if o.Description != "" {
		ob.SetAttributeValue("description", cvString(o.Description))
	}
	if err := setAttribute(ob, "value", o.Value); err != nil {
		return fmt.Errorf("output %q: %w", o.Name, err)
	}
	if o.Sensitive {
		ob.SetAttributeValue("sensitive", cvBool(true))
	}
	return setAddressList(ob, "depends_on", o.DependsOn)
}

func (g *generator) emitLocals(body *hclwrite.Body, locals []graph.Local) error {
	if len(locals) == 0 {
		return nil
	}
	lb := body.AppendNewBlock("locals", nil).Body()
	for _, l := range locals {
		if err := setAttribute(lb, l.Name, l.Value); err != nil {
			return fmt.Errorf("local %q: %w", l.Name, err)
		}
	}
	return nil
}

// objectTokens renders a small map as an HCL object with string values, used
// for required_providers entries.
func objectTokens(fields map[string]string) (hclwrite.Tokens, error) {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	src := "{\n"
	for _, k := range keys {
		src += fmt.Sprintf("  %s = %q\n", k, fields[k])
	}
	src += "}"
	return exprTokens(src)
}

func providersWithSource(pcs []graph.ProviderConfig) []graph.ProviderConfig {
	seen := map[string]bool{}
	var out []graph.ProviderConfig
	for _, pc := range pcs {
		// Aliased providers share the required_providers entry of their base
		// provider, so only the first occurrence of each local name is pinned.
		if pc.Source == "" || seen[pc.Name] {
			continue
		}
		seen[pc.Name] = true
		out = append(out, pc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
