// Command vishwakarma turns a visual infrastructure graph into Terraform.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/export"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

// version is overridden at build time via -ldflags.
var version = "dev"

// defaultProject is the document used when none is named.
const defaultProject = ".vishwakarma.json"

func main() {
	if err := run(os.Args[1:]); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(os.Stderr, "vishwakarma: "+err.Error())
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return cmdServe(nil)
	}
	switch args[0] {
	case "serve":
		return cmdServe(args[1:])
	case "setup":
		return cmdSetup(args[1:])
	case "import":
		return cmdImport(args[1:])
	case "suggest":
		return cmdSuggest(args[1:])
	case "export":
		return cmdExport(args[1:])
	case "validate":
		return cmdValidate(args[1:])
	case "schema":
		return cmdSchema(args[1:])
	case "module":
		return cmdModule(args[1:])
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
  vishwakarma [serve] [<file.json>]                      Open the canvas in a browser
  vishwakarma export   --graph <file.json> --out <dir>   Generate .tf files
  vishwakarma validate --graph <file.json>               Check a graph document
                       [--terraform]                     ...using terraform validate
  vishwakarma import   --dir <dir> --out <file.json>     Read .tf files into a graph document
  vishwakarma suggest  --graph <file.json> <node> <node> Suggest how to connect two nodes
  vishwakarma schema   <fetch|list|show> ...             Manage provider schemas
  vishwakarma module   <fetch|show> <source>             Read a module's inputs and outputs
  vishwakarma setup                                      Download Terraform if there is none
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
	showDiff := fs.Bool("diff", false, "show what would change in --out instead of writing it")
	force := fs.Bool("force", false, "overwrite files even if they were edited since they were generated")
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

	opts, _ := schemaOptions(p, filepath.Dir(*graphPath))
	opts.SingleFile = *singleFile
	opts.OmitHeader = *noHeader
	result, err := codegen.Generate(p, opts)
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

	if *showDiff {
		changes, err := export.Plan(*outDir, result.Files)
		if err != nil {
			return err
		}
		for _, c := range changes {
			if c.NeedsConfirm {
				fmt.Fprintf(os.Stderr, "note: %s was edited since it was last generated\n", c.Name)
			}
			fmt.Print(c.Diff)
		}
		return nil
	}

	changes, err := export.Apply(*outDir, result.Files, export.Options{Force: *force})
	var confirm *export.ConfirmError
	if errors.As(err, &confirm) {
		return fmt.Errorf("export: %w\nReview the changes with --diff, then use --force to go ahead", err)
	}
	if err != nil {
		return err
	}
	written := 0
	for _, c := range changes {
		path := filepath.Join(*outDir, c.Name)
		switch c.Status {
		case export.Unchanged:
			continue
		case export.Stale, export.StaleEdited:
			fmt.Printf("removed %s (no longer part of the project)\n", path)
		default:
			fmt.Printf("wrote %s\n", path)
		}
		written++
	}
	if written == 0 {
		fmt.Println("everything is up to date")
	}
	return nil
}

// schemaOptions fills in what cached provider schemas know about the project:
// attribute order, and which attributes hold lists. It returns the schemas too.
// Relative module sources start from dir.
//
// A missing schema is not an error, but it does change the output, so it is
// always mentioned along with the command that fixes it.
func schemaOptions(p *graph.Project, dir string) (codegen.Options, schema.ProjectSchemas) {
	cache, err := schema.NewCache("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "note: provider schemas unavailable: %v\n", err)
		return codegen.Options{}, schema.ProjectSchemas{}
	}
	schemas, missing := cache.LoadProject(p, dir)
	for _, m := range missing {
		if m.Fetchable() && m.Module != "" {
			version := ""
			if m.Version != "" {
				version = fmt.Sprintf(" --version %q", m.Version)
			}
			fmt.Fprintf(os.Stderr, "note: the inputs and outputs of %s are not known, so validate cannot check them. Fetch them with: vishwakarma module fetch %q%s\n", m, m.Module, version)
		} else if m.Fetchable() {
			fmt.Fprintf(os.Stderr, "note: no cached schema for %s, so validate cannot check its nodes, and export orders attributes alphabetically and does not recognise list attributes. Fetch it with: vishwakarma schema fetch %q\n", m.Ref, m.Ref)
		} else {
			fmt.Fprintf(os.Stderr, "note: ignoring the schema for %s: %v\n", m, m.Err)
		}
	}
	return codegen.Options{Ordering: schemas, Typing: schemas}, schemas
}
