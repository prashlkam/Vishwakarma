package export

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/codegen"
)

func files(kv ...string) []codegen.File {
	var out []codegen.File
	for i := 0; i < len(kv); i += 2 {
		out = append(out, codegen.File{Name: kv[i], Content: []byte(kv[i+1])})
	}
	return out
}

func write(t *testing.T, dir, name, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func statuses(t *testing.T, dir string, fs []codegen.File) string {
	t.Helper()
	changes, err := Plan(dir, fs)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range changes {
		out = append(out, c.Name+":"+string(c.Status))
	}
	return strings.Join(out, " ")
}

func TestLifecycleOfAnExport(t *testing.T) {
	dir := t.TempDir()
	v1 := files("a.tf", "a1\n", "b.tf", "b1\n")
	if got := statuses(t, dir, v1); got != "a.tf:new b.tf:new" {
		t.Fatal(got)
	}
	if _, err := Apply(dir, v1, Options{}); err != nil {
		t.Fatal(err)
	}

	// Nothing changed, so nothing is touched.
	info := func(name string) os.FileInfo { i, _ := os.Stat(filepath.Join(dir, name)); return i }
	a, m := info("a.tf"), info(ManifestName)
	if _, err := Apply(dir, v1, Options{}); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(a, info("a.tf")) || !os.SameFile(m, info(ManifestName)) {
		t.Error("an unchanged export rewrote files")
	}

	// b is gone and a changed: both are still as generated, so go ahead.
	v2 := files("a.tf", "a2\n")
	if got := statuses(t, dir, v2); got != "a.tf:changed b.tf:stale" {
		t.Fatal(got)
	}
	if _, err := Apply(dir, v2, Options{}); err != nil {
		t.Fatal(err)
	}
	if read(dir, "a.tf") != "a2\n" || read(dir, "b.tf") != "<missing>" {
		t.Error("export did not update a.tf and remove b.tf")
	}
}

func TestHandEditsAreNeverLostSilently(t *testing.T) {
	dir := t.TempDir()
	if _, err := Apply(dir, files("a.tf", "a\n", "gone.tf", "g\n"), Options{}); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.tf", "mine\n")
	write(t, dir, "gone.tf", "also mine\n")
	write(t, dir, "b.tf", "never exported\n")
	next := files("a.tf", "a2\n", "b.tf", "b\n", "c.tf", "c\n")
	if got := statuses(t, dir, next); got != "a.tf:edited b.tf:edited c.tf:new gone.tf:stale-edited" {
		t.Fatal(got)
	}

	var confirm *ConfirmError
	_, err := Apply(dir, next, Options{})
	if !errors.As(err, &confirm) || len(confirm.Files) != 3 {
		t.Fatalf("want 3 files to confirm, got %v", err)
	}
	if read(dir, "c.tf") != "<missing>" || read(dir, "a.tf") != "mine\n" {
		t.Error("something was written although confirmation was needed")
	}

	// A confirmation covers what was reviewed, not what came after.
	reviewed := map[string]string{}
	for _, c := range confirm.Files {
		reviewed[c.Name] = c.DiskHash
	}
	write(t, dir, "a.tf", "mine, later\n")
	if _, err := Apply(dir, next, Options{Confirmed: reviewed}); !errors.As(err, &confirm) || len(confirm.Files) != 1 {
		t.Fatalf("an outdated confirmation was accepted: %v", err)
	}
	reviewed["a.tf"] = confirm.Files[0].DiskHash
	if _, err := Apply(dir, next, Options{Confirmed: reviewed}); err != nil {
		t.Fatal(err)
	}
	if read(dir, "a.tf") != "a2\n" || read(dir, "gone.tf") != "<missing>" {
		t.Error("confirmed export was not carried out")
	}
}

func TestImportedFilesNeedConfirmation(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "versions.tf", "v\n")
	if err := RecordImported(dir, map[string][]byte{"versions.tf": []byte("v\n")}); err != nil {
		t.Fatal(err)
	}
	// Its contents now live in providers.tf; leaving it would define them twice.
	if got := statuses(t, dir, files("providers.tf", "v\n")); got != "providers.tf:new versions.tf:stale-edited" {
		t.Error(got)
	}
}

func TestExportStaysInside(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	if _, err := Apply(dir, files("../x.tf", "x"), Options{Force: true}); err == nil {
		t.Error("wrote outside the directory")
	}
	secret := filepath.Join(filepath.Dir(dir), "secret")
	write(t, filepath.Dir(dir), "secret", "s")
	if err := os.Symlink(secret, filepath.Join(dir, "link.tf")); err != nil {
		t.Skip(err)
	}
	if _, err := Plan(dir, files("link.tf", "x")); err == nil {
		t.Error("followed a link out of the directory")
	}
	// A manifest is just a file, so its names are not to be trusted either.
	write(t, dir, ManifestName, `{"version":1,"files":{"../secret":{"sha256":"`+hash([]byte("s"))+`"}}}`)
	os.Remove(filepath.Join(dir, "link.tf"))
	if _, err := Apply(dir, files("a.tf", "a"), Options{Force: true}); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Dir(dir), "secret") != "s" {
		t.Error("removed a file outside the directory")
	}
}

func TestDiff(t *testing.T) {
	from := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"
	to := "1\n2x\n3\n4\n5\n6\n7\n8\n9\n10\n12\n13"
	want := `--- a/f.tf
+++ b/f.tf
@@ -1,5 +1,5 @@
 1
-2
+2x
 3
 4
 5
@@ -8,5 +8,5 @@
 8
 9
 10
-11
 12
+13
\ No newline at end of file
`
	if got := Diff("f.tf", []byte(from), []byte(to)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := Diff("f.tf", nil, []byte("a\n")); got != "--- /dev/null\n+++ b/f.tf\n@@ -0,0 +1,1 @@\n+a\n" {
		t.Errorf("new file:\n%s", got)
	}
}
