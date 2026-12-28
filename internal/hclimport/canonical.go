package hclimport

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/prashanth/vishwakarma/internal/codegen"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

const defaultHeader = codegen.DefaultHeader

// indexBlocks maps addresses to the canonical form of the generated blocks.
func indexBlocks(result *codegen.Result) (map[string]string, error) {
	out := map[string]string{}
	for _, file := range result.Files {
		parsed, diags := hclsyntax.ParseConfig(file.Content, file.Name, hcl.InitialPos)
		if diags.HasErrors() {
			return nil, fmt.Errorf("generated %s does not parse: %s", file.Name, diags.Error())
		}
		for _, b := range parsed.Body.(*hclsyntax.Body).Blocks {
			var addr string
			switch b.Type {
			case "resource":
				addr = strings.Join(b.Labels, ".")
			case "data", "module":
				addr = b.Type + "." + strings.Join(b.Labels, ".")
			default:
				continue
			}
			out[addr] = canonicalBlock(b, file.Content)
		}
	}
	return out, nil
}

// canonicalBlock renders a block so that two blocks terraform treats the same
// compare equal: argument order, layout, and comments do not count.
func canonicalBlock(b *hclsyntax.Block, src []byte) string {
	var out strings.Builder
	writeBody(&out, b.Body, src)
	return out.String()
}

func writeBody(out *strings.Builder, body *hclsyntax.Body, src []byte) {
	names := make([]string, 0, len(body.Attributes))
	for name := range body.Attributes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := body.Attributes[name].Expr
		text := canonicalExpr(e, src)
		if list, ok := e.(*hclsyntax.TupleConsExpr); ok && name == "depends_on" {
			items := make([]string, len(list.Exprs))
			for i, item := range list.Exprs {
				items[i] = canonicalExpr(item, src)
			}
			sort.Strings(items)
			text = strings.Join(items, ",")
		}
		fmt.Fprintf(out, "%s=%s\n", name, text)
	}

	// Blocks of different types do not affect each other's meaning, but the
	// order among one type can.
	blocks := append([]*hclsyntax.Block(nil), body.Blocks...)
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].Type < blocks[j].Type })
	for _, b := range blocks {
		fmt.Fprintf(out, "%s%q{\n", b.Type, b.Labels)
		writeBody(out, b.Body, src)
		out.WriteString("}\n")
	}
}

func canonicalExpr(e hclsyntax.Expression, src []byte) string {
	if v, ok := literal(e); ok {
		if raw, err := ctyjson.Marshal(v, v.Type()); err == nil {
			return "literal:" + string(raw)
		}
	}
	text := src[e.Range().Start.Byte:e.Range().End.Byte]
	tokens, _ := hclsyntax.LexExpression(text, "", hcl.InitialPos)
	var parts []string
	for _, t := range tokens {
		switch t.Type {
		case hclsyntax.TokenNewline, hclsyntax.TokenComment, hclsyntax.TokenEOF:
			continue
		case hclsyntax.TokenCBrack, hclsyntax.TokenCBrace, hclsyntax.TokenCParen:
			if len(parts) > 0 && parts[len(parts)-1] == "," {
				parts = parts[:len(parts)-1]
			}
		}
		parts = append(parts, string(t.Bytes))
	}
	return strings.Join(parts, "\x00")
}
