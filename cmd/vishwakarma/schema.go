package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

func cmdSchema(args []string) error {
	if len(args) == 0 {
		schemaUsage()
		return fmt.Errorf("schema: no subcommand given")
	}
	switch args[0] {
	case "fetch", "refresh":
		return cmdSchemaFetch(args[0], args[1:])
	case "list":
		return cmdSchemaList(args[1:])
	case "show":
		return cmdSchemaShow(args[1:])
	default:
		schemaUsage()
		return fmt.Errorf("schema: unknown subcommand %q", args[0])
	}
}

func schemaUsage() {
	fmt.Fprint(os.Stderr, `Manage cached provider schemas.

Usage:
  vishwakarma schema fetch <provider>[@<version>]   Download and cache a schema
  vishwakarma schema fetch --graph <file.json>      ...for everything a project uses
  vishwakarma schema refresh <provider>[@<version>] Re-fetch, ignoring the cache
  vishwakarma schema list                           Show cached schemas
  vishwakarma schema show <provider>[@<version>]    Inspect a cached schema

Providers may be given as "aws", "hashicorp/aws", or a full registry address.
Version may be exact ("5.100.0") or a constraint ("~> 5.0"); only exact
versions can be served from cache.

Examples:
  vishwakarma schema fetch aws
  vishwakarma schema fetch hashicorp/azurerm@4.0.0
  vishwakarma schema show aws --resource aws_vpc

`)
}

// parseWithPositionals parses flags that may appear before or after positional
// arguments.
//
// Go's flag package stops at the first non-flag argument, so
// "schema show aws --resource aws_vpc" would otherwise silently ignore
// --resource — the flag ends up as a leftover argument instead of an error.
func parseWithPositionals(fs *flag.FlagSet, args []string) ([]string, error) {
	var leading []string
	rest := args
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			leading, rest = args[:i], args[i:]
			break
		}
		if i == len(args)-1 {
			leading, rest = args, nil
		}
	}
	if err := fs.Parse(rest); err != nil {
		return nil, err
	}
	return append(leading, fs.Args()...), nil
}

func newFetcher(quiet bool) (*schema.Fetcher, error) {
	f, err := schema.NewFetcher()
	if err != nil {
		return nil, err
	}
	if !quiet {
		// A cold provider download takes tens of seconds; silence would look
		// like a hang.
		f.Log = func(line string) { fmt.Fprintln(os.Stderr, "  "+line) }
	}
	return f, nil
}

func cmdSchemaFetch(name string, args []string) error {
	fs := flag.NewFlagSet("schema "+name, flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "suppress terraform progress output")
	graphPath := fs.String("graph", "", "fetch what this graph document uses and is not cached yet, modules included")
	refs, err := parseWithPositionals(fs, args)
	if err != nil {
		return err
	}
	if len(refs) == 0 && *graphPath == "" {
		return fmt.Errorf("schema %s: a provider is required, e.g. \"aws\"", name)
	}

	f, err := newFetcher(*quiet)
	if err != nil {
		return err
	}

	if *graphPath != "" {
		p, err := graph.LoadFile(*graphPath)
		if err != nil {
			return err
		}
		_, missing := f.Cache.LoadProject(p, filepath.Dir(*graphPath))
		for _, m := range missing {
			switch {
			case !m.Fetchable():
				return fmt.Errorf("%s: %w", m, m.Err)
			case m.Module != "":
				fetched, err := f.FetchModule(context.Background(), m.Module, m.Version)
				if err != nil {
					return err
				}
				printModuleSummary(fetched)
			default:
				refs = append(refs, m.Ref)
			}
		}
	}

	for _, ref := range refs {
		ps, err := f.Fetch(context.Background(), ref, schema.FetchOptions{Force: name == "refresh"})
		if err != nil {
			return err
		}
		fmt.Printf("%s@%s — %d resources, %d data sources\n",
			ps.Source, ps.Version, len(ps.Resources), len(ps.DataSources))
	}
	return nil
}

func cmdSchemaList(args []string) error {
	fs := flag.NewFlagSet("schema list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cache, err := schema.NewCache("")
	if err != nil {
		return err
	}
	entries, err := cache.List()
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}

	if len(entries) == 0 {
		fmt.Printf("No schemas cached in %s\n", cache.Dir)
		fmt.Println("Fetch one with: vishwakarma schema fetch aws")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROVIDER\tVERSION\tRESOURCES\tDATA SOURCES\tSIZE\tFETCHED")
	for _, e := range entries {
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\n",
			e.Source, e.Version, e.ResourceCount, e.DataSourceCount,
			humanBytes(e.SizeBytes), e.FetchedAt.Local().Format("2006-01-02 15:04"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Printf("\nCache: %s\n", cache.Dir)
	return nil
}

func cmdSchemaShow(args []string) error {
	fs := flag.NewFlagSet("schema show", flag.ContinueOnError)
	resource := fs.String("resource", "", "show the schema of one resource type")
	dataSource := fs.String("data-source", "", "show the schema of one data source type")
	search := fs.String("search", "", "filter listed type names by substring")
	asJSON := fs.Bool("json", false, "emit JSON")
	positional, err := parseWithPositionals(fs, args)
	if err != nil {
		return err
	}
	if len(positional) == 0 {
		return fmt.Errorf("schema show: a provider is required")
	}
	ref := positional[0]

	f, err := newFetcher(true)
	if err != nil {
		return err
	}
	ps, err := f.Load(ref)
	if err != nil {
		return fmt.Errorf("%w\nFetch it first: vishwakarma schema fetch %s", err, ref)
	}

	kind, typeName := graph.KindResource, *resource
	if *dataSource != "" {
		kind, typeName = graph.KindData, *dataSource
	}

	if typeName == "" {
		return showProviderSummary(ps, *search, *asJSON)
	}

	block, ok := ps.BlockFor(kind, typeName)
	if !ok {
		return fmt.Errorf("%s has no %s type %q", ps.Source, kind, typeName)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(block)
	}
	printBlock(ps, kind, typeName, block)
	return nil
}

func showProviderSummary(ps *schema.ProviderSchema, search string, asJSON bool) error {
	resources := filterNames(ps.ResourceTypes(), search)
	dataSources := filterNames(ps.DataSourceTypes(), search)

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"source":      ps.Source,
			"version":     ps.Version,
			"resources":   resources,
			"dataSources": dataSources,
		})
	}

	fmt.Printf("%s@%s (terraform %s)\n", ps.Source, ps.Version, ps.TerraformVersion)
	fmt.Printf("%d resources, %d data sources\n\n", len(ps.Resources), len(ps.DataSources))

	const limit = 40
	printNames := func(label string, names []string) {
		fmt.Printf("%s (%d):\n", label, len(names))
		shown := names
		if len(shown) > limit && search == "" {
			shown = shown[:limit]
		}
		for _, n := range shown {
			fmt.Println("  " + n)
		}
		if len(shown) < len(names) {
			fmt.Printf("  ... and %d more; narrow with --search\n", len(names)-len(shown))
		}
		fmt.Println()
	}
	printNames("Resources", resources)
	printNames("Data sources", dataSources)
	fmt.Printf("Inspect one with: vishwakarma schema show %s --resource <type>\n", ps.Source)
	return nil
}

func printBlock(ps *schema.ProviderSchema, kind graph.NodeKind, typeName string, block *schema.Block) {
	fmt.Printf("%s %s (%s@%s)\n", kind, typeName, ps.Source, ps.Version)
	if block.Description != "" {
		fmt.Printf("\n%s\n", block.Description)
	}

	settable := block.SettableAttributes()
	fmt.Printf("\nArguments (%d) — required first, which is the order generated code uses:\n", len(settable))
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, a := range settable {
		flags := "optional"
		if a.Required {
			flags = "required"
		}
		if a.Sensitive {
			flags += ", sensitive"
		}
		if a.Deprecated {
			flags += ", deprecated"
		}
		typeStr := a.Type.String()
		if a.NestedType != nil {
			typeStr = fmt.Sprintf("%s of nested attributes", a.NestedType.NestingMode)
		}
		// Object types render in full detail, which for something like an AWS
		// security group rule runs to hundreds of characters and shoves every
		// other column off the screen.
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", a.Name, truncate(typeStr, 46), flags, firstLine(a.Description))
	}
	w.Flush()

	if bts := block.BlockTypes; len(bts) > 0 {
		fmt.Printf("\nNested blocks (%d):\n", len(bts))
		bw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, bt := range bts {
			count := string(bt.NestingMode)
			if bt.MaxItems > 0 {
				count = fmt.Sprintf("%s, max %d", bt.NestingMode, bt.MaxItems)
			}
			fmt.Fprintf(bw, "  %s\t%s\t%d arguments\n", bt.Name, count, len(bt.SettableAttributes()))
		}
		bw.Flush()
	}

	refs := block.ReferenceableAttributes()
	fmt.Printf("\nReferenceable outputs (%d) — valid targets for an edge:\n  %s\n",
		len(refs), strings.Join(attributeNames(refs), ", "))
}

func attributeNames(attrs []schema.Attribute) []string {
	out := make([]string, len(attrs))
	for i, a := range attrs {
		out[i] = a.Name
	}
	return out
}

func filterNames(names []string, search string) []string {
	if search == "" {
		return names
	}
	var out []string
	for _, n := range names {
		if strings.Contains(n, search) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return truncate(s, 70)
}

// truncate shortens s to at most max characters, counting runes so a multi-byte
// description is not cut mid-character.
func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
