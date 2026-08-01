// Command vishwakarma turns a visual infrastructure graph into Terraform.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// version is overridden at build time via -ldflags.
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "vishwakarma: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return fmt.Errorf("no command given")
	}
	switch args[0] {
	case "export":
		return cmdExport(args[1:])
	case "validate":
		return cmdValidate(args[1:])
	case "schema":
		return cmdSchema(args[1:])
	case "version", "--version", "-v":
		fmt.Println("vishwakarma " + version)
		return nil
	case "help", "--help", "-h":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `vishwakarma — visual designer for Terraform

Usage:
  vishwakarma export   --graph <file.json> --out <dir>   Generate .tf files
  vishwakarma validate --graph <file.json>               Check a graph document
  vishwakarma schema   <fetch|list|show> ...             Manage provider schemas
  vishwakarma version

Run "vishwakarma schema" for schema subcommands.

`)
}

func cmdExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	graphPath := fs.String("graph", "", "path to the graph document (.json)")
	outDir := fs.String("out", ".", "directory to write .tf files into")
	singleFile := fs.Bool("single-file", false, "write everything to main.tf instead of splitting by convention")
	noHeader := fs.Bool("no-header", false, "omit the generated-by header comment")
	stdout := fs.Bool("stdout", false, "print generated files instead of writing them")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *graphPath == "" {
		return fmt.Errorf("export: --graph is required")
	}

	p, err := graph.LoadFile(*graphPath)
	if err != nil {
		return err
	}

	result, err := codegen.Generate(p, codegen.Options{
		SingleFile: *singleFile,
		OmitHeader: *noHeader,
	})
	if err != nil {
		return err
	}

	for _, w := range result.Warnings {
		if w.NodeID != "" {
			fmt.Fprintf(os.Stderr, "warning: node %s: %s\n", w.NodeID, w.Message)
		} else {
			fmt.Fprintf(os.Stderr, "warning: %s\n", w.Message)
		}
	}

	if *stdout {
		for i, f := range result.Files {
			if i > 0 {
				fmt.Println()
			}
			fmt.Printf("# ---------- %s ----------\n", f.Name)
			os.Stdout.Write(f.Content)
		}
		return nil
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	for _, f := range result.Files {
		path := filepath.Join(*outDir, f.Name)
		if err := os.WriteFile(path, f.Content, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		fmt.Printf("wrote %s (%d bytes)\n", path, len(f.Content))
	}
	return nil
}

func cmdValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	graphPath := fs.String("graph", "", "path to the graph document (.json)")
	asJSON := fs.Bool("json", false, "emit machine-readable diagnostics")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *graphPath == "" {
		return fmt.Errorf("validate: --graph is required")
	}

	p, err := graph.LoadFile(*graphPath)
	if err != nil {
		return err
	}

	verr := p.Validate()
	if *asJSON {
		var errs graph.ValidationErrors
		if verr != nil {
			var ok bool
			if errs, ok = verr.(graph.ValidationErrors); !ok {
				errs = graph.ValidationErrors{{Message: verr.Error()}}
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"valid": verr == nil, "diagnostics": errs}); err != nil {
			return err
		}
		if verr != nil {
			os.Exit(1)
		}
		return nil
	}

	if verr != nil {
		if errs, ok := verr.(graph.ValidationErrors); ok {
			msgs := make([]string, len(errs))
			for i, e := range errs {
				msgs[i] = "  - " + e.Error()
			}
			sort.Strings(msgs)
			return fmt.Errorf("graph is invalid:\n%s", strings.Join(msgs, "\n"))
		}
		return verr
	}

	// Generation exercises code paths Validate does not, such as expression
	// parsing, so a graph is only really valid if it also generates.
	if _, err := codegen.Generate(p, codegen.Options{}); err != nil {
		return err
	}
	fmt.Printf("%s is valid (%d nodes, %d edges)\n", *graphPath, len(p.Nodes), len(p.Edges))
	return nil
}
