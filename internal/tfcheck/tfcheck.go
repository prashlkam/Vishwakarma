// Package tfcheck runs `terraform validate` on a project's generated
// configuration and attributes each problem to the node that caused it.
package tfcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
	"github.com/prashanth/vishwakarma/internal/tfexec"
)

// Checker validates projects with the user's terraform.
type Checker struct {
	// Dir holds the reusable workspace.
	Dir string
	// Log, if set, receives progress. Downloading a provider for the first time
	// can take minutes.
	Log func(line string)
}

// DefaultDir is where the workspace lives, next to the schema cache.
func DefaultDir() (string, error) {
	schemas, err := schema.DefaultCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(schemas), "validate"), nil
}

func (c *Checker) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(fmt.Sprintf(format, args...))
	}
}

// Check generates the project and runs terraform init and validate on it.
//
// baseDir is the directory the configuration is meant to live in. Relative
// module sources and paths given to functions such as file() resolve against
// it; nothing is ever written there.
//
// Problems with the configuration are returned as diagnostics. An error means
// the check itself could not be carried out.
func (c *Checker) Check(ctx context.Context, p *graph.Project, opts codegen.Options, baseDir string) ([]Diagnostic, error) {
	execPath, err := tfexec.Lookup()
	if err != nil {
		return nil, err
	}
	baseDir, err = filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating validation workspace: %w", err)
	}
	direct := ""
	if !canLink(c.Dir) {
		direct = filepath.Join(realPath(c.Dir), "workspace")
	}
	linked, links, diags := linkLocalModules(p, baseDir, direct)
	if len(diags) > 0 {
		return diags, nil
	}
	result, err := codegen.Generate(linked, opts)
	if err != nil {
		return nil, err
	}

	unlock, err := lockFile(filepath.Join(c.Dir, "lock"), func() {
		c.logf("waiting for another validation to finish")
	})
	if err != nil {
		return nil, fmt.Errorf("locking validation workspace: %w", err)
	}
	defer unlock()

	ws, err := openWorkspace(c.Dir, providerKey(p))
	if err != nil {
		return nil, fmt.Errorf("preparing validation workspace: %w", err)
	}
	if err := ws.fill(result.Files, links, baseDir); err != nil {
		return nil, fmt.Errorf("preparing validation workspace: %w", err)
	}

	tf := &tfexec.Terraform{
		ExecPath: execPath,
		Dir:      ws.dir,
		// A TF_DATA_DIR meant for the user's own project must not be shared
		// with this workspace.
		Env: []string{"TF_DATA_DIR=" + filepath.Join(ws.dir, dataDir)},
	}
	if !ws.reused {
		c.logf("preparing terraform; the first run downloads the project's providers")
		tf.Log = c.Log
	}

	m := newMapper(p, result.SourceMap, ws.dir, baseDir)
	key := initKey(p)
	if ws.initialized(key) {
		// If terraform is unhappy with the workspace itself, fall through and
		// initialize after all.
		if diags, err := validate(ctx, tf, m); err == nil && !anyUnlocated(diags) {
			return diags, nil
		}
	}

	if err := c.init(ctx, tf, ws); err != nil {
		// Ask again for structured output: a bad module source, for one, is a
		// problem with a node rather than with the check.
		raw, _ := tf.InitJSON(ctx)
		if diags := m.mapInit(decodeInit(raw)); anyLocated(diags) {
			return diags, nil
		}
		return nil, err
	}
	if err := ws.markInitialized(key); err != nil {
		return nil, err
	}
	return validate(ctx, tf, m)
}

func validate(ctx context.Context, tf *tfexec.Terraform, m *mapper) ([]Diagnostic, error) {
	raw, err := tf.Validate(ctx)
	if err != nil {
		return nil, err
	}
	found, err := decodeValidate(raw)
	if err != nil {
		return nil, err
	}
	return m.mapAll(found), nil
}

// init runs terraform init, retrying without the version lock if a reused
// workspace's lock may be what is in the way.
func (c *Checker) init(ctx context.Context, tf *tfexec.Terraform, ws *workspace) error {
	err := tf.Init(ctx)
	if err == nil || !ws.reused || ctx.Err() != nil {
		return err
	}
	// The locked versions may not suit a module that has changed since. Let
	// terraform choose again, keeping what is already downloaded.
	path := filepath.Join(ws.dir, lockName)
	locked, readErr := os.ReadFile(path)
	if readErr != nil {
		return err
	}
	if rmErr := os.Remove(path); rmErr != nil {
		return err
	}
	if err = tf.Init(ctx); err != nil {
		// Put the lock back: validate needs it to use the installed providers.
		if writeErr := os.WriteFile(path, locked, 0o644); writeErr != nil {
			return errors.Join(err, writeErr)
		}
	}
	return err
}
