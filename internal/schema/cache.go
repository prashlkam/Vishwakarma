package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ErrNotCached reports that a provider schema is not present in the cache.
var ErrNotCached = errors.New("provider schema not cached")

// Metadata is the small descriptor stored next to each cached schema.
//
// It exists so listing the cache does not mean parsing every schema — the AWS
// provider's schema alone is tens of megabytes of JSON.
type Metadata struct {
	Source           string    `json:"source"`
	Address          string    `json:"address"`
	Version          string    `json:"version"`
	TerraformVersion string    `json:"terraformVersion,omitempty"`
	FetchedAt        time.Time `json:"fetchedAt"`
	ResourceCount    int       `json:"resourceCount"`
	DataSourceCount  int       `json:"dataSourceCount"`
	SizeBytes        int64     `json:"sizeBytes"`
}

// Cache stores normalized provider schemas on disk, keyed by exact version.
type Cache struct {
	Dir string

	// loaded keeps schemas that have been read. A big provider takes a good
	// part of a second to parse, which adds up when serving the canvas.
	// Schemas are never modified once loaded.
	mu     sync.Mutex
	loaded map[string]loadedSchema
}

type loadedSchema struct {
	modified time.Time
	schema   *ProviderSchema
}

// DefaultCacheDir returns the schema cache location, honouring XDG_CACHE_HOME.
func DefaultCacheDir() (string, error) {
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "vishwakarma", "schemas"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "vishwakarma", "schemas"), nil
}

// NewCache opens the cache at dir, creating it if needed. An empty dir uses the
// default location.
func NewCache(dir string) (*Cache, error) {
	if dir == "" {
		var err error
		if dir, err = DefaultCacheDir(); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating schema cache: %w", err)
	}
	return &Cache{Dir: dir}, nil
}

// entryDir is the directory holding one provider version's files. Keying on the
// fully qualified address keeps providers from different registries apart.
func (c *Cache) entryDir(address, version string) string {
	return filepath.Join(c.Dir, filepath.FromSlash(address), version)
}

// Has reports whether an exact version is cached.
func (c *Cache) Has(address, version string) bool {
	if version == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(c.entryDir(address, version), "schema.json"))
	return err == nil
}

// Get loads a cached schema.
func (c *Cache) Get(address, version string) (*ProviderSchema, error) {
	path := filepath.Join(c.entryDir(address, version), "schema.json")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s@%s", ErrNotCached, address, version)
		}
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.loaded[path]; ok && l.modified.Equal(info.ModTime()) {
		return l.schema, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ps ProviderSchema
	if err := json.Unmarshal(data, &ps); err != nil {
		return nil, fmt.Errorf("reading cached schema %s@%s: %w", address, version, err)
	}
	if c.loaded == nil {
		c.loaded = map[string]loadedSchema{}
	}
	c.loaded[path] = loadedSchema{modified: info.ModTime(), schema: &ps}
	return &ps, nil
}

// Put stores a schema. The version must be exact — caching a constraint would
// silently serve stale schemas once the constraint resolved differently.
func (c *Cache) Put(ps *ProviderSchema) error {
	if ps.Version == "" {
		return fmt.Errorf("refusing to cache %s with no resolved version", ps.Address)
	}
	dir := c.entryDir(ps.Address, ps.Version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	data, err := json.Marshal(ps)
	if err != nil {
		return fmt.Errorf("encoding schema: %w", err)
	}
	// Write through a temp file so an interrupted run cannot leave a truncated
	// schema that later loads as valid-but-incomplete.
	if err := writeAtomic(filepath.Join(dir, "schema.json"), data); err != nil {
		return err
	}

	meta := Metadata{
		Source:           ps.Source,
		Address:          ps.Address,
		Version:          ps.Version,
		TerraformVersion: ps.TerraformVersion,
		FetchedAt:        ps.FetchedAt,
		ResourceCount:    len(ps.Resources),
		DataSourceCount:  len(ps.DataSources),
		SizeBytes:        int64(len(data)),
	}
	metaData, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "meta.json"), metaData)
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// List returns metadata for every cached schema, newest first.
func (c *Cache) List() ([]Metadata, error) {
	var out []Metadata
	err := filepath.WalkDir(c.Dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != "meta.json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var m Metadata
		if err := json.Unmarshal(data, &m); err != nil {
			// A corrupt entry should not make the whole listing fail.
			return nil
		}
		out = append(out, m)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FetchedAt.After(out[j].FetchedAt) })
	return out, nil
}

// Remove deletes a cached schema version.
func (c *Cache) Remove(address, version string) error {
	return os.RemoveAll(c.entryDir(address, version))
}

// Versions lists the cached versions of a provider, newest-cached first.
func (c *Cache) Versions(address string) ([]string, error) {
	all, err := c.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range all {
		if m.Address == address {
			out = append(out, m.Version)
		}
	}
	return out, nil
}
