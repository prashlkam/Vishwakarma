package tfexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLineWriterSplitsLines(t *testing.T) {
	var got []string
	w := &lineWriter{emit: func(s string) { got = append(got, s) }}

	// Writes need not align with line boundaries.
	w.Write([]byte("Initializing prov"))
	w.Write([]byte("ider plugins...\n- Finding hashi"))
	w.Write([]byte("corp/aws versions...\n"))
	w.Write([]byte("  \n")) // blank lines are dropped
	w.Write([]byte("trailing without newline"))
	w.flush()

	want := []string{
		"Initializing provider plugins...",
		"- Finding hashicorp/aws versions...",
		"trailing without newline",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// This is the regression test for a deadlock that actually happened: streaming
// stdout through a bufio.Scanner made terraform hang forever on `providers
// schema -json`, whose output is a single line of well over a hundred
// megabytes. The scanner hit its token limit, stopped draining the pipe, and
// the child process blocked on a full pipe.
//
// A huge line must be handled without blocking and without unbounded buffering.
func TestLineWriterSurvivesEnormousLine(t *testing.T) {
	var got []string
	w := &lineWriter{emit: func(s string) { got = append(got, s) }}

	const chunk = 1 << 20
	huge := strings.Repeat("x", chunk)
	for i := 0; i < 64; i++ { // 64 MB on one line
		n, err := w.Write([]byte(huge))
		if err != nil {
			t.Fatalf("Write returned %v", err)
		}
		if n != chunk {
			t.Fatalf("Write reported %d bytes, want %d — a short write would stall the child", n, chunk)
		}
	}
	if len(w.buf) > maxLoggedLine {
		t.Errorf("buffer grew to %d bytes, want at most %d", len(w.buf), maxLoggedLine)
	}

	w.Write([]byte("\n"))
	if len(got) != 1 {
		t.Fatalf("emitted %d lines, want 1", len(got))
	}
	if !strings.HasSuffix(got[0], "…") {
		t.Error("truncated line should be marked as such")
	}
	if len(got[0]) > maxLoggedLine+8 {
		t.Errorf("emitted line is %d bytes, want it truncated", len(got[0]))
	}

	// The writer must keep working after truncation.
	w.Write([]byte("next line\n"))
	if got[len(got)-1] != "next line" {
		t.Errorf("last line = %q, want %q", got[len(got)-1], "next line")
	}
}

// Write must always report the full length it was handed. Reporting less makes
// io.MultiWriter return ErrShortWrite, which fails the whole command.
func TestLineWriterAlwaysReportsFullWrite(t *testing.T) {
	w := &lineWriter{emit: func(string) {}}
	for _, in := range [][]byte{
		[]byte(""),
		[]byte("\n"),
		[]byte("a\nb\nc\n"),
		[]byte(strings.Repeat("y", maxLoggedLine*3)),
		[]byte("\n\n\n"),
	} {
		n, err := w.Write(in)
		if err != nil {
			t.Fatalf("Write(%d bytes) returned %v", len(in), err)
		}
		if n != len(in) {
			t.Errorf("Write reported %d, want %d", n, len(in))
		}
	}
}

func TestLookupReportsMissingBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if _, err := Lookup(); err != ErrNotFound {
		t.Errorf("Lookup() error = %v, want ErrNotFound", err)
	}
}

// The user's own terraform always wins over the downloaded one.
func TestLookupPrefersPath(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	own, err := ownPath()
	if err != nil {
		t.Fatal(err)
	}
	theirs := filepath.Join(bin, filepath.Base(own))
	for _, path := range []string{own, theirs} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := Lookup(); err != nil || got != path {
			t.Errorf("Lookup() = %q, %v, want %q", got, err, path)
		}
	}
}

func TestErrorIncludesStderr(t *testing.T) {
	err := &Error{
		Args:   []string{"init", "-backend=false"},
		Stderr: "Error: Invalid provider registry host",
	}
	msg := err.Error()
	for _, want := range []string{"init -backend=false", "Invalid provider registry host"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message %q missing %q", msg, want)
		}
	}
}
