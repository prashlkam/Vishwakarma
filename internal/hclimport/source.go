package hclimport

import (
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// span is a byte range.
type span struct{ from, to int }

type comment struct {
	span
	line int
	text string
}

// source is one parsed file.
type source struct {
	name     string
	src      []byte
	body     *hclsyntax.Body
	comments []comment
	kept     []span // ranges that survive verbatim
	// misplaced is set once it has been reported that the file cannot be kept.
	misplaced bool
}

func newSource(name string, src []byte) (*source, hcl.Diagnostics) {
	parsed, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, diags
	}
	f := &source{name: name, src: src, body: parsed.Body.(*hclsyntax.Body)}
	// The parser sorts nothing but keeps attributes in a map; blocks are in
	// file order already.
	tokens, _ := hclsyntax.LexConfig(src, name, hcl.InitialPos)
	for _, t := range tokens {
		if t.Type == hclsyntax.TokenComment {
			text := strings.TrimRight(string(t.Bytes), "\r\n")
			f.comments = append(f.comments, comment{
				span: span{t.Range.Start.Byte, t.Range.Start.Byte + len(text)},
				line: t.Range.Start.Line, text: text,
			})
		}
	}
	return f, nil
}

func (f *source) text(s span) string { return string(f.src[s.from:s.to]) }

func (f *source) isKept(s span) bool {
	for _, k := range f.kept {
		if k.from <= s.from && s.to <= k.to {
			return true
		}
	}
	return false
}

func exprSpan(e hclsyntax.Expression) span {
	r := e.Range()
	return span{r.Start.Byte, r.End.Byte}
}

func (f *source) exprText(e hclsyntax.Expression) string {
	return strings.TrimSpace(f.text(exprSpan(e)))
}

func attributeSpan(a *hclsyntax.Attribute) span {
	return span{a.SrcRange.Start.Byte, a.SrcRange.End.Byte}
}

func blockSpan(b *hclsyntax.Block) span {
	return span{b.TypeRange.Start.Byte, b.CloseBraceRange.End.Byte}
}

// wholeLines widens a span to full lines if nothing else is on them.
func (f *source) wholeLines(s span) span {
	from := s.from
	for from > 0 && (f.src[from-1] == ' ' || f.src[from-1] == '\t') {
		from--
	}
	to := s.to
	for to < len(f.src) && (f.src[to] == ' ' || f.src[to] == '\t' || f.src[to] == '\r') {
		to++
	}
	if (from == 0 || f.src[from-1] == '\n') && to < len(f.src) && f.src[to] == '\n' {
		return span{from, to + 1}
	}
	return s
}

// attached returns the comments directly above a block, first one first.
func (f *source) attached(b *hclsyntax.Block) []comment {
	var out []comment
	next := b.TypeRange.Start.Line
	for i := len(f.comments) - 1; i >= 0; i-- {
		c := f.comments[i]
		if c.from >= b.TypeRange.Start.Byte {
			continue
		}
		last := c.line + strings.Count(c.text, "\n")
		if last != next-1 || !f.startsLine(c.from) || c.text == defaultHeader {
			break
		}
		out = append([]comment{c}, out...)
		next = c.line
	}
	return out
}

func (f *source) startsLine(at int) bool {
	for at > 0 && (f.src[at-1] == ' ' || f.src[at-1] == '\t') {
		at--
	}
	return at == 0 || f.src[at-1] == '\n'
}

func (f *source) commentStart(b *hclsyntax.Block) int {
	if cs := f.attached(b); len(cs) > 0 {
		return cs[0].from
	}
	return b.TypeRange.Start.Byte
}

// comment returns the text above a block without comment markers.
func (f *source) comment(b *hclsyntax.Block) (string, span) {
	cs := f.attached(b)
	if len(cs) == 0 {
		return "", span{}
	}
	var lines []string
	for _, c := range cs {
		text := c.text
		if inner, ok := strings.CutPrefix(text, "/*"); ok {
			for _, l := range strings.Split(strings.TrimSuffix(inner, "*/"), "\n") {
				l = strings.TrimSpace(l)
				l = strings.TrimSpace(strings.TrimPrefix(l, "*"))
				lines = append(lines, l)
			}
			continue
		}
		text = strings.TrimPrefix(strings.TrimPrefix(text, "#"), "//")
		lines = append(lines, strings.TrimPrefix(text, " "))
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n"), span{cs[0].from, cs[len(cs)-1].to}
}

func sortedAttributes(b *hclsyntax.Body) []*hclsyntax.Attribute {
	out := make([]*hclsyntax.Attribute, 0, len(b.Attributes))
	for _, a := range b.Attributes {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SrcRange.Start.Byte < out[j].SrcRange.Start.Byte })
	return out
}

// value converts an expression to the most specific value that means the same.
func (f *source) value(e hclsyntax.Expression) graph.Value {
	text := f.exprText(e)
	if v, ok := literal(e); ok && !strings.HasPrefix(text, "<<") {
		if raw, err := ctyjson.Marshal(v, v.Type()); err == nil {
			return graph.Value{Kind: graph.ValueLiteral, Literal: raw}
		}
	}
	if t, ok := e.(*hclsyntax.ScopeTraversalExpr); ok {
		if parts, ok := plainParts(t.Traversal); ok && len(parts) >= 2 {
			switch root := parts[0]; {
			case root == "var" && len(parts) == 2:
				return graph.Var(parts[1])
			case root != "each" && root != "count" && root != "self" && root != "path" && root != "terraform" && root != "var":
				return graph.Ref(parts...)
			}
		}
	}
	return graph.Expr(text)
}

// keptValue is value for something converted only once, so that comments inside
// a verbatim expression count as kept.
func (f *source) keptValue(e hclsyntax.Expression) graph.Value {
	v := f.value(e)
	if v.Kind == graph.ValueExpression {
		f.kept = append(f.kept, exprSpan(e))
	}
	return v
}

func plainParts(t hcl.Traversal) ([]string, bool) {
	var parts []string
	for _, step := range t {
		switch s := step.(type) {
		case hcl.TraverseRoot:
			parts = append(parts, s.Name)
		case hcl.TraverseAttr:
			parts = append(parts, s.Name)
		default:
			return nil, false
		}
	}
	return parts, true
}

// literal evaluates an expression that is written out in full. Constant
// arithmetic and the like is left as it was written.
func literal(e hclsyntax.Expression) (cty.Value, bool) {
	if !isLiteral(e) {
		return cty.NilVal, false
	}
	v, diags := e.Value(nil)
	if diags.HasErrors() || !v.IsWhollyKnown() {
		return cty.NilVal, false
	}
	return v, true
}

func isLiteral(e hclsyntax.Expression) bool {
	switch e := e.(type) {
	case *hclsyntax.LiteralValueExpr:
		return true
	case *hclsyntax.TemplateExpr:
		return e.IsStringLiteral()
	case *hclsyntax.UnaryOpExpr:
		_, ok := e.Val.(*hclsyntax.LiteralValueExpr)
		return ok && e.Op == hclsyntax.OpNegate
	case *hclsyntax.TupleConsExpr:
		for _, item := range e.Exprs {
			if !isLiteral(item) {
				return false
			}
		}
		return true
	case *hclsyntax.ObjectConsExpr:
		for _, item := range e.Items {
			key, ok := item.KeyExpr.(*hclsyntax.ObjectConsKeyExpr)
			if !ok || key.ForceNonLiteral || !isLiteral(item.ValueExpr) {
				return false
			}
			if hcl.ExprAsKeyword(key.Wrapped) == "" && !isLiteral(key.Wrapped) {
				return false
			}
		}
		return true
	}
	return false
}

func stringLiteral(e hclsyntax.Expression) (string, bool) {
	v, ok := literal(e)
	if !ok || v.IsNull() || v.Type() != cty.String {
		return "", false
	}
	return v.AsString(), true
}

func boolLiteral(e hclsyntax.Expression) (bool, bool) {
	v, ok := literal(e)
	if !ok || v.IsNull() || v.Type() != cty.Bool {
		return false, false
	}
	return v.True(), true
}

func (f *source) attributes(b *hclsyntax.Body) map[string]graph.Value {
	if len(b.Attributes) == 0 {
		return nil
	}
	out := map[string]graph.Value{}
	for name, a := range b.Attributes {
		out[name] = f.value(a.Expr)
	}
	return out
}

// blocks converts nested blocks, adding to keep what is preserved verbatim.
func (f *source) blocks(b *hclsyntax.Body, skip func(*hclsyntax.Block) bool, keep *[]span) map[string][]graph.Block {
	out := map[string][]graph.Block{}
	for _, nb := range b.Blocks {
		if skip != nil && skip(nb) {
			continue
		}
		block := graph.Block{Labels: nb.Labels, Attributes: f.attributes(nb.Body), Blocks: f.blocks(nb.Body, nil, keep)}
		for name, v := range block.Attributes {
			if v.Kind == graph.ValueExpression {
				*keep = append(*keep, exprSpan(nb.Body.Attributes[name].Expr))
			}
		}
		out[nb.Type] = append(out[nb.Type], block)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hasDynamic(b *hclsyntax.Body) bool {
	for _, nb := range b.Blocks {
		if nb.Type == "dynamic" || hasDynamic(nb.Body) {
			return true
		}
	}
	return false
}

func (f *source) variable(b *hclsyntax.Block) (graph.Variable, bool) {
	if len(b.Labels) != 1 || len(b.Body.Blocks) > 0 {
		return graph.Variable{}, false
	}
	v := graph.Variable{Name: b.Labels[0]}
	for name, a := range b.Body.Attributes {
		ok := true
		switch name {
		case "type":
			v.Type = f.exprText(a.Expr)
			f.kept = append(f.kept, exprSpan(a.Expr))
		case "description":
			v.Description, ok = stringLiteral(a.Expr)
		case "default":
			value := f.keptValue(a.Expr)
			v.Default = &value
		case "sensitive":
			v.Sensitive, ok = boolLiteral(a.Expr)
		case "nullable":
			var b bool
			b, ok = boolLiteral(a.Expr)
			v.Nullable = &b
		default:
			ok = false
		}
		if !ok {
			return graph.Variable{}, false
		}
	}
	return v, true
}

func (f *source) output(b *hclsyntax.Block) (graph.Output, bool) {
	if len(b.Labels) != 1 || len(b.Body.Blocks) > 0 || b.Body.Attributes["value"] == nil {
		return graph.Output{}, false
	}
	o := graph.Output{Name: b.Labels[0]}
	for name, a := range b.Body.Attributes {
		ok := true
		switch name {
		case "value":
			o.Value = f.keptValue(a.Expr)
		case "description":
			o.Description, ok = stringLiteral(a.Expr)
		case "sensitive":
			o.Sensitive, ok = boolLiteral(a.Expr)
		default:
			ok = false // depends_on included: it is rare enough to keep as written
		}
		if !ok {
			return graph.Output{}, false
		}
	}
	return o, true
}

func (f *source) provider(b *hclsyntax.Block) graph.ProviderConfig {
	pc := graph.ProviderConfig{Name: b.Labels[0], Config: f.attributes(b.Body)}
	if a, ok := b.Body.Attributes["alias"]; ok {
		if alias, ok := stringLiteral(a.Expr); ok {
			pc.Alias = alias
			delete(pc.Config, "alias")
		}
	}
	if len(pc.Config) == 0 {
		pc.Config = nil
	}
	pc.Blocks = f.blocks(b.Body, nil, &f.kept)
	for name, v := range pc.Config {
		if v.Kind == graph.ValueExpression {
			f.kept = append(f.kept, exprSpan(b.Body.Attributes[name].Expr))
		}
	}
	return pc
}

// requiredProviders reads entries that only pin a source and version. Anything
// else, such as configuration_aliases, keeps the whole block verbatim, since
// there may only be one.
func (f *source) requiredProviders(b *hclsyntax.Block) ([]graph.ProviderConfig, bool) {
	var out []graph.ProviderConfig
	for _, a := range sortedAttributes(b.Body) {
		v, ok := literal(a.Expr)
		if !ok || v.IsNull() {
			return nil, false
		}
		pc := graph.ProviderConfig{Name: a.Name, Source: "hashicorp/" + a.Name}
		switch {
		case v.Type() == cty.String:
			pc.Version = v.AsString()
		case v.Type().IsObjectType():
			for key, field := range v.AsValueMap() {
				if field.IsNull() || field.Type() != cty.String {
					return nil, false
				}
				switch key {
				case "source":
					pc.Source = field.AsString()
				case "version":
					pc.Version = field.AsString()
				default:
					return nil, false
				}
			}
		default:
			return nil, false
		}
		out = append(out, pc)
	}
	return out, true
}

// lifecycle reads a lifecycle block, or returns nil if it has something the
// document does not model, such as a precondition.
func (f *source) lifecycle(b *hclsyntax.Block) *graph.Lifecycle {
	if len(b.Body.Blocks) > 0 || len(b.Body.Attributes) == 0 {
		return nil
	}
	lc := &graph.Lifecycle{}
	for name, a := range b.Body.Attributes {
		switch name {
		case "create_before_destroy", "prevent_destroy":
			v, ok := boolLiteral(a.Expr)
			if !ok {
				return nil
			}
			if name == "prevent_destroy" {
				lc.PreventDestroy = &v
			} else {
				lc.CreateBeforeDestroy = &v
			}
		case "ignore_changes", "replace_triggered_by":
			list, ok := a.Expr.(*hclsyntax.TupleConsExpr)
			if !ok || len(list.Exprs) == 0 {
				return nil
			}
			var items []string
			for _, item := range list.Exprs {
				items = append(items, f.exprText(item))
			}
			if name == "ignore_changes" {
				lc.IgnoreChanges = items
			} else {
				lc.ReplaceTriggeredBy = items
			}
		default:
			return nil
		}
	}
	return lc
}

// dedent removes common indentation. Text with a heredoc is left alone, since
// the spaces inside one are part of the value.
func dedent(s string) string {
	s = strings.Trim(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	s = strings.TrimRight(s, " \t\n")
	if strings.Contains(s, "<<") {
		return s
	}
	lines := strings.Split(s, "\n")
	common := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " \t"))
		if common < 0 || n < common {
			common = n
		}
	}
	for i, l := range lines {
		if len(l) >= common && common > 0 {
			lines[i] = l[common:]
		}
	}
	return strings.Join(lines, "\n")
}
