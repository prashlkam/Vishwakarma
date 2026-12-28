package tfcheck

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/schema"
)

const (
	dataDir    = ".terraform"
	lockName   = ".terraform.lock.hcl"
	modulesDir = ".vishwakarma-modules"
	// stampName, inside dataDir, records what init last succeeded for.
	stampName = "vishwakarma-init"
)

// workspace is a directory terraform runs in, kept between runs so providers
// are downloaded once.
//
// There is only ever one. Provider binaries run to hundreds of megabytes, so
// keeping a workspace per project would quietly fill the disk.
type workspace struct {
	dir string
	// reused is set when the installed providers were kept.
	reused bool
}

// openWorkspace returns the workspace, emptied of the previous run's files. Its
// providers are kept if it was last used with the same key.
func openWorkspace(root, key string) (*workspace, error) {
	ws := &workspace{dir: filepath.Join(root, "workspace")}
	keyPath := filepath.Join(root, "providers")

	previous, err := os.ReadFile(keyPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(ws.dir, dataDir)); err == nil && string(previous) == key {
		ws.reused = true
	} else if err := os.RemoveAll(ws.dir); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(ws.dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(key), 0o644); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(ws.dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Name() == dataDir || e.Name() == lockName {
			continue
		}
		// RemoveAll removes a symlink itself, never what it points to.
		if err := os.RemoveAll(filepath.Join(ws.dir, e.Name())); err != nil {
			return nil, err
		}
	}
	return ws, nil
}

// fill writes the generated files and links in everything they may refer to.
func (ws *workspace) fill(files []codegen.File, modules map[string]string, baseDir string) error {
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(ws.dir, f.Name), f.Content, 0o644); err != nil {
			return err
		}
	}

	if len(modules) > 0 {
		if err := os.Mkdir(filepath.Join(ws.dir, modulesDir), 0o755); err != nil {
			return err
		}
	}
	for link, target := range modules {
		if err := linkOrCopy(target, filepath.Join(ws.dir, modulesDir, link)); err != nil {
			return err
		}
	}

	// Functions such as file() and templatefile() are evaluated by validate, so
	// what they read has to be there. The project's own Terraform files are left
	// out: the generated ones take their place.
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if belongsToTerraform(e.Name()) {
			continue
		}
		if err := linkOrCopy(filepath.Join(baseDir, e.Name()), filepath.Join(ws.dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// symlink is replaced in tests.
var symlink = os.Symlink

// canLink reports whether symbolic links can be made in a directory.
func canLink(dir string) bool {
	probe := filepath.Join(dir, fmt.Sprintf(".link-probe-%d", os.Getpid()))
	if err := symlink(dir, probe); err != nil {
		return errors.Is(err, fs.ErrExist)
	}
	os.Remove(probe)
	return true
}

// linkOrCopy makes target available as path. Creating links needs special
// rights on Windows, so where that fails the content is copied. The workspace is
// emptied before each run, so copies do not go stale.
func linkOrCopy(target, path string) error {
	linkErr := symlink(target, path)
	if linkErr == nil {
		return nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return linkErr
	}
	if !info.IsDir() {
		return copyFile(target, path)
	}
	return filepath.WalkDir(target, func(from string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(target, from)
		if err != nil {
			return err
		}
		to := filepath.Join(path, rel)
		switch {
		case d.IsDir() && (d.Name() == ".git" || d.Name() == dataDir || d.Name() == "node_modules"):
			return filepath.SkipDir // large, and nothing terraform reads
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case !d.Type().IsRegular():
			return nil
		}
		return copyFile(from, to)
	})
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func belongsToTerraform(name string) bool {
	switch name {
	case dataDir, lockName, modulesDir:
		return true
	}
	for _, suffix := range []string{".tf", ".tf.json", ".tfvars", ".tfvars.json", ".tftest.hcl", ".tftest.json"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// providerKey identifies the provider pins a workspace was initialized for.
// Changing a pin starts afresh, which is also what removes old versions.
func providerKey(p *graph.Project) string {
	var pins []string
	for _, pc := range p.Providers {
		if pc.Source != "" {
			pins = append(pins, fmt.Sprintf("%s = %s %s", pc.Name, pc.Source, pc.Version))
		}
	}
	sort.Strings(pins)
	return strings.Join(pins, "\n") + "\n"
}

// initKey identifies everything terraform init acts on. Matching keys mean init
// has nothing to do, and skipping it matters: it contacts the registry every
// time, so it is slow and fails without a network connection.
//
// It is empty for projects with modules, whose files can change unseen.
func initKey(p *graph.Project) string {
	used := map[string]bool{}
	for _, n := range p.Nodes {
		if n.Kind == graph.KindModule {
			return ""
		}
		if name := schema.ProviderLocalName(n); name != "" {
			used["uses "+name] = true
		}
		if n.Mode == graph.ModeRaw {
			// A raw body can name a provider of its own.
			used[fmt.Sprintf("raw %q", n.Raw)] = true
		}
	}
	lines := make([]string, 0, len(used))
	for line := range used {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return providerKey(p) + strings.Join(lines, "\n")
}

func (ws *workspace) initialized(key string) bool {
	if key == "" || !ws.reused {
		return false
	}
	stamp, err := os.ReadFile(filepath.Join(ws.dir, dataDir, stampName))
	return err == nil && string(stamp) == key
}

func (ws *workspace) markInitialized(key string) error {
	dir := filepath.Join(ws.dir, dataDir)
	if _, err := os.Stat(dir); err != nil {
		return nil // init needed no providers or modules, so left nothing behind
	}
	return os.WriteFile(filepath.Join(dir, stampName), []byte(key), 0o644)
}

func isLocalSource(source string) bool {
	return strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
}

// linkLocalModules returns a copy of the project whose relative module sources
// point at links inside the workspace, plus those links and their targets. A
// source such as "../shared" would otherwise resolve against the workspace.
//
// A missing directory is reported here because terraform's own message for it
// does not say which module is at fault.
//
// If direct is set, links are not possible, and sources lead from that directory
// straight to the module instead. Terraform would write the longer path into
// its messages, so links are preferred. Only a module on another drive, which
// no relative path leads to, is left to be copied.
func linkLocalModules(p *graph.Project, baseDir, direct string) (*graph.Project, map[string]string, []Diagnostic) {
	out := *p
	out.Nodes = append([]graph.Node(nil), p.Nodes...)
	links := map[string]string{}
	var diags []Diagnostic
	for i := range out.Nodes {
		n := &out.Nodes[i]
		if n.Kind != graph.KindModule || !isLocalSource(n.Source) {
			continue
		}
		target := filepath.Join(baseDir, filepath.FromSlash(n.Source))
		if info, err := os.Stat(target); err != nil || !info.IsDir() {
			diags = append(diags, Diagnostic{
				NodeID: n.ID, Address: n.Address(), Severity: SeverityError,
				Summary: "Module directory not found",
				Detail:  fmt.Sprintf("The source %q refers to %s, which is not a directory.", n.Source, target),
			})
			continue
		}
		if direct != "" {
			if rel, err := filepath.Rel(direct, realPath(target)); err == nil && strings.HasPrefix(rel, "..") {
				n.Source = filepath.ToSlash(rel)
				continue
			}
		}
		name := moduleLink(i)
		links[name] = target
		n.Source = "./" + modulesDir + "/" + name
	}
	return &out, links, diags
}

// moduleLink names the link for the module at an index into the nodes.
func moduleLink(i int) string { return fmt.Sprintf("m%d", i) }
