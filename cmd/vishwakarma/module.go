package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/prashanth/vishwakarma/internal/schema"
)

func cmdModule(args []string) error {
	if len(args) == 0 || args[0] != "fetch" && args[0] != "show" {
		fmt.Fprint(os.Stderr, `Read what a module accepts and returns.

Usage:
  vishwakarma module fetch <source> [--version <constraint>]   Download a module and remember its inputs and outputs
  vishwakarma module show  <source> [--version <constraint>]   List the inputs and outputs of a module

A source is written as in Terraform. A local one, such as ./modules/network, is
read from disk and never has to be fetched.

Examples:
  vishwakarma module fetch terraform-aws-modules/vpc/aws --version "~> 5.0"
  vishwakarma module show ./modules/network

`)
		return fmt.Errorf("module: expected fetch or show")
	}
	fs := flag.NewFlagSet("module "+args[0], flag.ContinueOnError)
	version := fs.String("version", "", "version constraint, for a module from a registry")
	dir := fs.String("dir", ".", "directory a relative source starts from")
	asJSON := fs.Bool("json", false, "emit JSON")
	sources, err := parseWithPositionals(fs, args[1:])
	if err != nil {
		return err
	}
	if len(sources) != 1 {
		return fmt.Errorf("module %s: give one module source", args[0])
	}

	f, err := newFetcher(false)
	if err != nil {
		return err
	}
	var m *schema.ModuleSchema
	if args[0] == "fetch" {
		m, err = f.FetchModule(context.Background(), sources[0], *version)
	} else if m, err = f.Cache.Module(sources[0], *version, *dir); errors.Is(err, schema.ErrNotCached) {
		return fmt.Errorf("%w\nFetch it first: vishwakarma module fetch %s", err, sources[0])
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(m)
	}
	printModuleSummary(m)
	if args[0] == "show" {
		return showModule(m)
	}
	return nil
}

func printModuleSummary(m *schema.ModuleSchema) {
	// One of the arguments is the providers meta-argument, not an input.
	fmt.Printf("module %s — %d inputs, %d outputs\n", m, len(m.Settable())-1, len(m.Outputs))
}

func showModule(m *schema.ModuleSchema) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "\nINPUT\tTYPE\t")
	for _, a := range m.Settable() {
		if a.Name == schema.ProvidersArgument {
			continue
		}
		note := ""
		if a.Required {
			note = "required"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.Name, a.Type, note)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Println("\nOUTPUT")
	for _, a := range m.Outputs {
		fmt.Println(a.Name)
	}
	return nil
}
