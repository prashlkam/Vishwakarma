// Package export writes generated files into a project directory without ever
// silently discarding something a person wrote there.
//
// Generated files are ordinary Terraform and people are expected to edit them,
// so before replacing a file it has to be known whether it still is what was
// last generated. A small manifest of hashes records that.
package export

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/graph"
)

// ManifestName is the file recording what was last written.
const ManifestName = ".vishwakarma-export.json"

// Status is how a file on disk relates to what would be written.
type Status string

const (
	New       Status = "new"
	Unchanged Status = "unchanged"
	// Changed files are exactly as last generated, so replacing them loses
	// nothing.
	Changed Status = "changed"
	// Edited files hold something that did not come from the last export.
	Edited Status = "edited"
	// Stale files are as last generated but are no longer part of the project.
	// Leaving one behind would define its resources twice.
	Stale Status = "stale"
	// StaleEdited files are stale and hold something else as well.
	StaleEdited Status = "stale-edited"
)

// Change is what exporting would do to one file.
type Change struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	// NeedsConfirm is set when going ahead would discard someone's work.
	NeedsConfirm bool `json:"needsConfirm"`
	// DiskHash identifies the content on disk a confirmation applies to.
	DiskHash string `json:"diskHash,omitempty"`
	Diff     string `json:"diff,omitempty"`
}

// ConfirmError lists files that need confirmation before anything is written.
type ConfirmError struct{ Files []Change }

func (e *ConfirmError) Error() string {
	msg := "these files were edited since they were last generated, so nothing was written:"
	for _, c := range e.Files {
		msg += "\n  " + c.Name
		if c.Status == StaleEdited {
			msg += " (no longer part of the project; would be deleted)"
		}
	}
	return msg
}

type manifest struct {
	Version int                      `json:"version"`
	Files   map[string]manifestEntry `json:"files"`
}

type manifestEntry struct {
	SHA256 string `json:"sha256"`
	// Imported files were written by hand and then read into the project. They
	// belong to it, but replacing one always needs confirmation.
	Imported bool `json:"imported,omitempty"`
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Plan reports what exporting files to dir would do, without changing anything.
func Plan(dir string, files []codegen.File) ([]Change, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		var out []Change
		for _, f := range files {
			out = append(out, Change{Name: f.Name, Status: New, Diff: Diff(f.Name, nil, f.Content)})
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return plan(root, files)
}

func plan(root *os.Root, files []codegen.File) ([]Change, error) {
	m, err := readManifest(root)
	if err != nil {
		return nil, err
	}
	out := []Change{}
	generated := map[string]bool{}
	for _, f := range files {
		if !graph.ValidFileName(f.Name) {
			return nil, fmt.Errorf("refusing to write %q", f.Name)
		}
		generated[f.Name] = true
		disk, err := root.ReadFile(f.Name)
		if errors.Is(err, fs.ErrNotExist) {
			out = append(out, Change{Name: f.Name, Status: New, Diff: Diff(f.Name, nil, f.Content)})
			continue
		}
		if err != nil {
			return nil, err
		}
		c := Change{Name: f.Name, DiskHash: hash(disk)}
		entry, known := m.Files[f.Name]
		switch {
		case bytes.Equal(disk, f.Content):
			c.Status = Unchanged
		case known && !entry.Imported && entry.SHA256 == c.DiskHash:
			c.Status = Changed
		default:
			c.Status, c.NeedsConfirm = Edited, true
		}
		c.Diff = Diff(f.Name, disk, f.Content)
		out = append(out, c)
	}

	for name, entry := range m.Files {
		if generated[name] || !graph.ValidFileName(name) {
			continue
		}
		disk, err := root.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c := Change{Name: name, Status: Stale, DiskHash: hash(disk), Diff: Diff(name, disk, nil)}
		if entry.Imported || entry.SHA256 != c.DiskHash {
			c.Status, c.NeedsConfirm = StaleEdited, true
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Options says what may be overwritten.
type Options struct {
	// Confirmed maps file names to the DiskHash that was reviewed. If the file
	// has changed again since, the confirmation no longer counts.
	Confirmed map[string]string
	// Force overwrites everything.
	Force bool
}

// Apply writes files to dir and removes stale ones. If anything needs a
// confirmation it does not have, it returns a ConfirmError and writes nothing.
func Apply(dir string, files []codegen.File, opts Options) ([]Change, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	changes, err := plan(root, files)
	if err != nil {
		return nil, err
	}
	var blocked []Change
	for _, c := range changes {
		if c.NeedsConfirm && !opts.Force && opts.Confirmed[c.Name] != c.DiskHash {
			blocked = append(blocked, c)
		}
	}
	if len(blocked) > 0 {
		return changes, &ConfirmError{Files: blocked}
	}

	contents := map[string][]byte{}
	m := manifest{Version: 1, Files: map[string]manifestEntry{}}
	for _, f := range files {
		contents[f.Name] = f.Content
		m.Files[f.Name] = manifestEntry{SHA256: hash(f.Content)}
	}
	for _, c := range changes {
		switch c.Status {
		case Unchanged:
		case Stale, StaleEdited:
			if err := root.Remove(c.Name); err != nil {
				return nil, err
			}
		default:
			if err := writeAtomic(root, c.Name, contents[c.Name]); err != nil {
				return nil, err
			}
		}
	}
	return changes, writeManifest(root, m)
}

// RecordImported notes that hand-written files in dir have been read into the
// project, so that an export can offer to replace them, or to remove the ones
// whose contents moved to another file.
func RecordImported(dir string, contents map[string][]byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	m, err := readManifest(root)
	if err != nil {
		return err
	}
	for name, content := range contents {
		h := hash(content)
		if old, ok := m.Files[name]; ok && !old.Imported && old.SHA256 == h {
			continue // still exactly what was generated
		}
		m.Files[name] = manifestEntry{SHA256: h, Imported: true}
	}
	return writeManifest(root, m)
}

func readManifest(root *os.Root) (manifest, error) {
	m := manifest{Version: 1, Files: map[string]manifestEntry{}}
	data, err := root.ReadFile(ManifestName)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("reading %s: %w", ManifestName, err)
	}
	if m.Files == nil {
		m.Files = map[string]manifestEntry{}
	}
	return m, nil
}

func writeManifest(root *os.Root, m manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if old, err := root.ReadFile(ManifestName); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return writeAtomic(root, ManifestName, data)
}

func writeAtomic(root *os.Root, name string, data []byte) error {
	tmp := name + ".vk-tmp"
	if err := root.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		root.Remove(tmp)
		return err
	}
	return nil
}
