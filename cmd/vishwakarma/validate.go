package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/tfcheck"
)

// errReported makes the process fail without printing anything further, for
// problems already written out as JSON.
var errReported = errors.New("already reported")

func cmdValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	graphPath := fs.String("graph", "", "path to the graph document (.json)")
	asJSON := fs.Bool("json", false, "emit machine-readable diagnostics")
	withTerraform := fs.Bool("terraform", false, "check the generated configuration with terraform validate instead of cached provider schemas")
	dir := fs.String("dir", "", "with --terraform, the directory relative module sources and file paths start from (default: the graph document's directory)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *graphPath == "" {
		return fmt.Errorf("validate: --graph is required")
	}
	if *dir != "" && !*withTerraform {
		return fmt.Errorf("validate: --dir only applies with --terraform")
	}

	p, err := graph.LoadFile(*graphPath)
	if err != nil {
		return err
	}

	if verr := p.Validate(); verr != nil {
		return reportInvalidGraph(verr, *asJSON)
	}

	opts, schemas := schemaOptions(p)
	var problems graph.ValidationErrors
	if !*withTerraform {
		// Terraform checks all this itself, against the provider version it
		// actually selects. The cached schema may be older, so it must not be
		// able to turn away what terraform would accept.
		problems = schemas.Validate(p)
	}
	// Generation exercises code paths the checks above do not, such as
	// expression parsing, so a graph is only really valid if it also generates.
	if _, err := codegen.Generate(p, opts); err != nil {
		problems = append(problems, codegen.Problems(err)...)
	}
	if len(problems) > 0 {
		return reportInvalidGraph(problems, *asJSON)
	}

	var diags []tfcheck.Diagnostic
	checked := ""
	if *withTerraform {
		if *dir == "" {
			*dir = filepath.Dir(*graphPath)
		}
		if diags, err = terraformCheck(p, opts, *dir); err != nil {
			return err
		}
		checked = ", checked by terraform"
	}

	failures := 0
	for _, d := range diags {
		if d.Severity == tfcheck.SeverityError {
			failures++
		}
	}
	if *asJSON {
		return writeJSON(failures == 0, diags)
	}
	for _, d := range diags {
		printDiagnostic(os.Stdout, d)
	}
	if failures > 0 {
		return fmt.Errorf("terraform found %d error(s) in %s", failures, *graphPath)
	}
	fmt.Printf("%s is valid (%d nodes, %d edges%s)\n", *graphPath, len(p.Nodes), len(p.Edges), checked)
	return nil
}

func terraformCheck(p *graph.Project, opts codegen.Options, dir string) ([]tfcheck.Diagnostic, error) {
	workDir, err := tfcheck.DefaultDir()
	if err != nil {
		return nil, err
	}
	c := &tfcheck.Checker{
		Dir: workDir,
		Log: func(line string) { fmt.Fprintln(os.Stderr, "  "+line) },
	}
	return c.Check(context.Background(), p, opts, dir)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeJSON prints the result, failing the command if it is not valid.
func writeJSON(valid bool, diagnostics any) error {
	if err := printJSON(map[string]any{"valid": valid, "diagnostics": diagnostics}); err != nil {
		return err
	}
	if !valid {
		return errReported
	}
	return nil
}

func reportInvalidGraph(verr error, asJSON bool) error {
	var errs graph.ValidationErrors
	if !errors.As(verr, &errs) {
		errs = graph.ValidationErrors{{Message: verr.Error()}}
	}
	if asJSON {
		return writeJSON(false, errs)
	}
	msgs := make([]string, len(errs))
	for i, e := range errs {
		msgs[i] = "  - " + e.Error()
	}
	sort.Strings(msgs)
	return fmt.Errorf("graph is invalid:\n%s", strings.Join(msgs, "\n"))
}

func printDiagnostic(w io.Writer, d tfcheck.Diagnostic) {
	where := ""
	if d.File != "" {
		where = fmt.Sprintf("%s:%d", d.File, d.Line)
	}
	if d.NodeID != "" {
		node := fmt.Sprintf("node %s (%s)", d.NodeID, d.Address)
		if where != "" {
			node += ", " + where
		}
		where = node
	}
	if where != "" {
		where += ": "
	}
	fmt.Fprintf(w, "%s: %s%s\n", d.Severity, where, d.Summary)
	for _, line := range strings.Split(strings.TrimSpace(d.Detail), "\n") {
		if line != "" {
			fmt.Fprintln(w, "    "+line)
		}
	}
}
