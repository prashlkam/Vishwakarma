// Package tfexec wraps the terraform binary.
//
// Vishwakarma shells out to the user's own terraform rather than reimplementing
// any of it: the schemas, the validation rules, and the formatting all come
// from the same binary that will later run plan and apply, so there is no
// second implementation to drift.
package tfexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ErrNotFound is returned when no terraform binary is available.
var ErrNotFound = errors.New("terraform was not found; run \"vishwakarma setup\" to download it, or install it from https://developer.hashicorp.com/terraform/install and make sure it is on your PATH")

// Terraform runs terraform commands in a working directory.
type Terraform struct {
	// ExecPath is the terraform binary. Empty means look it up in PATH.
	ExecPath string
	// Dir is the working directory commands run in.
	Dir string
	// Log, if set, receives terraform's output line by line. A cold provider
	// download takes tens of seconds, so callers need something to show.
	Log func(line string)
	// Env holds extra environment variables, as "KEY=value", appended to the
	// inherited environment.
	Env []string
}

// Lookup finds the terraform binary: the user's own if there is one, and
// otherwise the one Install downloaded.
func Lookup() (string, error) {
	path, err := exec.LookPath("terraform")
	if err == nil {
		return path, nil
	}
	if path, err = ownPath(); err == nil {
		if _, err = os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", ErrNotFound
}

// New builds a Terraform for a directory, resolving the binary from PATH.
func New(dir string) (*Terraform, error) {
	path, err := Lookup()
	if err != nil {
		return nil, err
	}
	return &Terraform{ExecPath: path, Dir: dir}, nil
}

// Error is a failed terraform invocation, carrying stderr so the cause is
// visible rather than reduced to an exit code.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("terraform %s: %v", strings.Join(e.Args, " "), e.Err)
	if s := strings.TrimSpace(e.Stderr); s != "" {
		msg += "\n" + s
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// maxLoggedLine caps how much of a single output line is buffered for logging.
// Progress output is short; this only exists so a pathological line cannot grow
// the buffer without bound.
const maxLoggedLine = 8 << 10

// lineWriter splits writes into lines and hands them to emit.
//
// It replaces the obvious pipe-plus-Scanner approach on purpose. A Scanner has
// a maximum token size, and when it trips it stops reading — which leaves the
// child process blocked forever on a full pipe. Writing synchronously here can
// never block or deadlock, whatever the output looks like.
type lineWriter struct {
	emit      func(string)
	buf       []byte
	truncated bool
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.append(p)
			break
		}
		w.append(p[:i])
		w.flush()
		p = p[i+1:]
	}
	return n, nil
}

func (w *lineWriter) append(p []byte) {
	if room := maxLoggedLine - len(w.buf); room > 0 {
		if len(p) > room {
			p = p[:room]
			w.truncated = true
		}
		w.buf = append(w.buf, p...)
	} else if len(p) > 0 {
		w.truncated = true
	}
}

func (w *lineWriter) flush() {
	line := strings.TrimSpace(string(w.buf))
	if w.truncated {
		line += " …"
	}
	w.buf, w.truncated = w.buf[:0], false
	if line != "" {
		w.emit(line)
	}
}

// exec runs terraform and returns stdout.
//
// streamStdout must only be set for commands whose stdout is human-readable
// progress. For commands that emit data — `providers schema -json` produces a
// single line that can exceed a hundred megabytes — stdout is captured whole
// and never interpreted.
func (t *Terraform) exec(ctx context.Context, streamStdout bool, args ...string) ([]byte, error) {
	execPath := t.ExecPath
	if execPath == "" {
		var err error
		if execPath, err = Lookup(); err != nil {
			return nil, err
		}
	}

	cmd := exec.CommandContext(ctx, execPath, args...)
	cmd.Dir = t.Dir
	cmd.Env = append(os.Environ(),
		// Suppress the interactive affordances that make no sense when the
		// caller is a program.
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		"CHECKPOINT_DISABLE=1",
	)
	cmd.Env = append(cmd.Env, t.Env...)

	var stdout, stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stdout

	var lw *lineWriter
	if streamStdout && t.Log != nil {
		lw = &lineWriter{emit: t.Log}
		cmd.Stdout = io.MultiWriter(&stdout, lw)
	}

	err := cmd.Run()
	if lw != nil {
		lw.flush() // surface a trailing line with no newline
	}
	if err != nil {
		return stdout.Bytes(), &Error{Args: args, Stderr: stderr.String(), Err: err}
	}
	return stdout.Bytes(), nil
}

// run captures stdout without interpreting it.
func (t *Terraform) run(ctx context.Context, args ...string) ([]byte, error) {
	return t.exec(ctx, false, args...)
}

// Init runs terraform init. Backend initialization is always skipped —
// Vishwakarma authors configuration and never touches state.
//
// This is the one command whose stdout is streamed to Log: a cold provider
// download takes tens of seconds and the caller needs something to show.
func (t *Terraform) Init(ctx context.Context) error {
	_, err := t.exec(ctx, true, "init", "-backend=false", "-input=false", "-no-color")
	return err
}

// InitJSON runs init with machine-readable output, one JSON object per line. The
// output is returned even when init fails, since it says why. Terraform versions
// without the flag produce no JSON.
func (t *Terraform) InitJSON(ctx context.Context) ([]byte, error) {
	return t.run(ctx, "init", "-backend=false", "-input=false", "-json")
}

// Get downloads the modules a configuration uses, but not its providers.
func (t *Terraform) Get(ctx context.Context) error {
	_, err := t.exec(ctx, true, "get", "-no-color")
	return err
}

// ProvidersSchema returns the raw output of `terraform providers schema -json`.
//
// This command exits 0 with an almost-empty document when the directory has not
// been initialized, so callers must check that provider schemas are actually
// present rather than trusting the exit code.
func (t *Terraform) ProvidersSchema(ctx context.Context) ([]byte, error) {
	return t.run(ctx, "providers", "schema", "-json")
}

// VersionInfo is the decoded output of `terraform version -json`.
type VersionInfo struct {
	Version string `json:"terraform_version"`
	// ProviderSelections maps a provider's full registry address to the exact
	// version init resolved, which is what schema caching keys on.
	ProviderSelections map[string]string `json:"provider_selections"`
}

// Version reports the terraform version and, after init, the exact provider
// versions selected in this directory.
func (t *Terraform) Version(ctx context.Context) (*VersionInfo, error) {
	out, err := t.run(ctx, "version", "-json")
	if err != nil {
		return nil, err
	}
	var v VersionInfo
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("decoding terraform version output: %w", err)
	}
	return &v, nil
}

// Validate runs terraform validate and returns the raw JSON diagnostics. A
// configuration with errors is a successful invocation that reports them, so a
// non-zero exit is not treated as a failure here.
func (t *Terraform) Validate(ctx context.Context) ([]byte, error) {
	out, err := t.run(ctx, "validate", "-json", "-no-color")
	if len(out) > 0 {
		return out, nil
	}
	return nil, err
}

// Fmt rewrites files in the working directory into canonical style.
func (t *Terraform) Fmt(ctx context.Context) error {
	_, err := t.run(ctx, "fmt", "-no-color")
	return err
}
