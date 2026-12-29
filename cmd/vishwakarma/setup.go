package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/prashanth/vishwakarma/internal/tfexec"
)

// cmdSetup gets everything the program needs. The installers run it, and it is
// safe to run again.
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("setup: unexpected argument %q", fs.Arg(0))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	path, err := ensureTerraform(ctx, os.Stdout)
	if err != nil {
		return err
	}
	// Run it, since a program for the wrong system can be found but not used.
	info, err := (&tfexec.Terraform{ExecPath: path}).Version(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Terraform %s is ready (%s)\n", info.Version, path)
	return nil
}

// ensureTerraform finds terraform, downloading it if there is none.
func ensureTerraform(ctx context.Context, out io.Writer) (string, error) {
	if path, err := tfexec.Lookup(); err == nil {
		return path, nil
	}
	fmt.Fprintln(out, "Terraform is not installed. Downloading it from releases.hashicorp.com for Vishwakarma to use…")
	return tfexec.Install(ctx)
}
