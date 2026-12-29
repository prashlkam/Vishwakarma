package schema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/prashanth/vishwakarma/internal/tfexec"
	"github.com/zclconf/go-cty/cty"
)

// unversioned stands in for the version of a module that has none, such as one
// from a repository. Its source, with any ?ref=, is all that identifies it.
const unversioned = "unversioned"

// moduleDir holds the cached versions of one module. A source can be any URL,
// so its hash is what makes a safe directory name.
func (c *Cache) moduleDir(source string) string {
	sum := sha256.Sum256([]byte(source))
	return filepath.Join(c.Dir, "modules", hex.EncodeToString(sum[:]))
}

// Module returns what a module accepts and returns. A local one is read from
// disk, relative to baseDir; any other has to have been fetched. It never
// touches the network.
func (c *Cache) Module(source, constraint, baseDir string) (*ModuleSchema, error) {
	if IsLocalModule(source) {
		dir := filepath.Join(baseDir, filepath.FromSlash(source))
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("module directory %s does not exist", dir)
		}
		m, err := ReadModule(dir)
		if err != nil {
			return nil, err
		}
		m.Source = source
		return m, nil
	}

	entries, err := os.ReadDir(c.moduleDir(source))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	version := unversioned
	if IsRegistryModule(source) {
		var versions []string
		for _, e := range entries {
			versions = append(versions, e.Name())
		}
		if version, err = newestMatching(versions, constraint); err != nil {
			return nil, err
		}
	} else if len(entries) == 0 {
		version = ""
	}
	if version == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotCached, displayRef(source, constraint))
	}
	data, err := os.ReadFile(filepath.Join(c.moduleDir(source), version, "module.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotCached, displayRef(source, constraint))
	}
	if err != nil {
		return nil, err
	}
	var m ModuleSchema
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("reading cached module %s: %w", source, err)
	}
	return &m, nil
}

func (c *Cache) putModule(m *ModuleSchema) error {
	version := m.Version
	if version == "" {
		version = unversioned
	}
	dir := filepath.Join(c.moduleDir(m.Source), version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "module.json"), data)
}

// FetchModule downloads a module, by the same rules as terraform init, and
// caches its inputs and outputs. The module's providers are not needed.
func (f *Fetcher) FetchModule(ctx context.Context, source, constraint string) (*ModuleSchema, error) {
	switch {
	case source == "":
		return nil, fmt.Errorf("no module source given")
	case IsLocalModule(source):
		return nil, fmt.Errorf("%s is a local module, which is read from disk and never fetched", source)
	case constraint != "" && !IsRegistryModule(source):
		return nil, fmt.Errorf("only modules from a registry have versions; pin %s in its source instead, for example with ?ref=", source)
	}

	workDir, err := os.MkdirTemp("", "vishwakarma-module-")
	if err != nil {
		return nil, fmt.Errorf("creating scratch workspace: %w", err)
	}
	defer os.RemoveAll(workDir)

	const name = "fetched"
	file := hclwrite.NewEmptyFile()
	block := file.Body().AppendNewBlock("module", []string{name}).Body()
	block.SetAttributeValue("source", cty.StringVal(source))
	if constraint != "" {
		block.SetAttributeValue("version", cty.StringVal(constraint))
	}
	if err := os.WriteFile(filepath.Join(workDir, "main.tf"), file.Bytes(), 0o644); err != nil {
		return nil, err
	}

	// TF_DATA_DIR would put the download somewhere else than looked for below.
	tf := &tfexec.Terraform{ExecPath: f.TerraformPath, Dir: workDir, Log: f.Log, Env: []string{"TF_DATA_DIR=.terraform"}}
	f.logf("downloading module %s", displayRef(source, constraint))
	if err := tf.Get(ctx); err != nil {
		return nil, fmt.Errorf("downloading module %s: %w", displayRef(source, constraint), err)
	}

	data, err := os.ReadFile(filepath.Join(workDir, ".terraform", "modules", "modules.json"))
	if err != nil {
		return nil, fmt.Errorf("finding the downloaded module: %w", err)
	}
	var manifest struct {
		Modules []struct{ Key, Version, Dir string }
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("reading terraform's module list: %w", err)
	}
	for _, entry := range manifest.Modules {
		if entry.Key != name {
			continue
		}
		dir := filepath.FromSlash(entry.Dir)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(workDir, dir)
		}
		m, err := ReadModule(dir)
		if err != nil {
			// The scratch directory means nothing to anyone.
			return nil, fmt.Errorf("module %s: %s", source, strings.ReplaceAll(err.Error(), workDir+string(filepath.Separator), ""))
		}
		m.Source, m.Version = source, entry.Version
		if err := f.Cache.putModule(m); err != nil {
			return nil, fmt.Errorf("caching module: %w", err)
		}
		f.logf("read %d inputs and %d outputs of %s", len(m.Settable())-1, len(m.Outputs), m)
		return m, nil
	}
	return nil, fmt.Errorf("terraform did not say where it put module %s", source)
}
