package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/export"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/hclimport"
	"github.com/prashanth/vishwakarma/internal/infer"
)

func cmdImport(args []string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	dir := flags.String("dir", ".", "directory holding the .tf files")
	out := flags.String("out", defaultProject, "graph document to write")
	force := flags.Bool("force", false, "replace the graph document if it exists")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*out); err == nil && !*force {
		return fmt.Errorf("import: %s already exists; use --force to replace it", *out)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	res, err := hclimport.Dir(*dir, func(p *graph.Project) codegen.Options {
		opts, _ := schemaOptions(p, *dir)
		return opts
	})
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	if err := res.Project.Save(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := export.RecordImported(*dir, res.Contents); err != nil {
		return err
	}

	raw := 0
	for _, n := range res.Project.Nodes {
		if n.Mode == graph.ModeRaw {
			raw++
		}
	}
	fmt.Printf("wrote %s: %d nodes (%d kept as raw HCL), %d edges, %d other blocks kept as written\n",
		*out, len(res.Project.Nodes), raw, len(res.Project.Edges), len(res.Project.Extras))
	for _, n := range res.Notes {
		fmt.Fprintln(os.Stderr, "note: "+n.String())
	}
	return nil
}

func cmdSuggest(args []string) error {
	flags := flag.NewFlagSet("suggest", flag.ContinueOnError)
	graphPath := flags.String("graph", defaultProject, "path to the graph document (.json)")
	asJSON := flags.Bool("json", false, "emit JSON")
	nodes, err := parseWithPositionals(flags, args)
	if err != nil {
		return err
	}
	if len(nodes) != 2 {
		return fmt.Errorf("suggest: give two nodes, by ID or address")
	}
	p, err := graph.LoadFile(*graphPath)
	if err != nil {
		return err
	}
	for i, name := range nodes {
		found := false
		for _, n := range p.Nodes {
			if n.ID == name || n.Address() == name {
				nodes[i], found = n.ID, true
				break
			}
		}
		if !found {
			return fmt.Errorf("suggest: there is no node %q", name)
		}
	}
	_, schemas := schemaOptions(p, filepath.Dir(*graphPath))
	result := infer.Between(p, schemas, nodes[0], nodes[1])
	if *asJSON {
		return printJSON(result)
	}
	if len(result.Suggestions) == 0 {
		fmt.Println("no obvious connection")
		return nil
	}
	for _, s := range result.Suggestions {
		source, _ := p.NodeByID(s.Source)
		target, _ := p.NodeByID(s.Target)
		note := ""
		if s.Required {
			note = "  (required)"
		}
		fmt.Printf("%s.%s = %s.%s%s\n", source.Address(), s.SourceAttr, target.Address(), s.TargetAttr, note)
	}
	return nil
}
