package schema

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testSchema(source, version string, resources ...string) *ProviderSchema {
	_, address := NormalizeSource(source)
	ps := &ProviderSchema{
		Source:      source,
		Address:     address,
		Version:     version,
		FetchedAt:   time.Now().UTC(),
		Resources:   map[string]*ResourceSchema{},
		DataSources: map[string]*ResourceSchema{},
	}
	for _, r := range resources {
		ps.Resources[r] = &ResourceSchema{
			Type: r,
			Block: &Block{Attributes: []Attribute{
				{Name: "name", Type: &Type{Kind: TypeString}, Required: true},
				{Name: "id", Type: &Type{Kind: TypeString}, Computed: true},
			}},
		}
	}
	return ps
}

func TestCachePutAndGet(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := testSchema("hashicorp/aws", "5.100.0", "aws_vpc", "aws_subnet")
	if err := c.Put(want); err != nil {
		t.Fatal(err)
	}

	if !c.Has(want.Address, "5.100.0") {
		t.Error("Has() = false after Put")
	}
	got, err := c.Get(want.Address, "5.100.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != want.Source || got.Version != want.Version {
		t.Errorf("got %s@%s, want %s@%s", got.Source, got.Version, want.Source, want.Version)
	}
	if len(got.Resources) != 2 {
		t.Errorf("got %d resources, want 2", len(got.Resources))
	}
	// The decoded type has to survive the cache round trip, since forms are
	// built from it after a reload.
	attr, ok := got.Resources["aws_vpc"].Block.AttributeByName("name")
	if !ok || attr.Type.Kind != TypeString || !attr.Required {
		t.Errorf("attribute lost detail through the cache: %+v", attr)
	}
}

func TestCacheMissIsTyped(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get("registry.terraform.io/hashicorp/aws", "5.100.0")
	if !errors.Is(err, ErrNotCached) {
		t.Errorf("got %v, want ErrNotCached", err)
	}
	if c.Has("registry.terraform.io/hashicorp/aws", "5.100.0") {
		t.Error("Has() = true for empty cache")
	}
	// An empty version can never be a hit: only exact versions are cacheable.
	if c.Has("registry.terraform.io/hashicorp/aws", "") {
		t.Error("Has() = true for empty version")
	}
}

// Caching a constraint would serve a stale schema once the constraint resolved
// to a different version, so it has to be refused outright.
func TestCacheRefusesUnresolvedVersion(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ps := testSchema("hashicorp/aws", "", "aws_vpc")
	if err := c.Put(ps); err == nil {
		t.Error("Put with no version succeeded, want error")
	}
}

func TestCacheListAndVersions(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, ps := range []*ProviderSchema{
		testSchema("hashicorp/aws", "5.100.0", "aws_vpc"),
		testSchema("hashicorp/aws", "6.0.0", "aws_vpc", "aws_subnet"),
		testSchema("hashicorp/azurerm", "4.0.0", "azurerm_resource_group"),
	} {
		// Distinct timestamps so the newest-first ordering is observable.
		ps.FetchedAt = time.Now().UTC().Add(time.Duration(len(ps.Resources)) * time.Second)
		if err := c.Put(ps); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("List() returned %d entries, want 3", len(entries))
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].FetchedAt.Before(entries[i].FetchedAt) {
			t.Error("List() is not newest-first")
		}
	}
	// Listing must not require parsing the schemas themselves.
	for _, e := range entries {
		if e.SizeBytes == 0 || e.ResourceCount == 0 {
			t.Errorf("metadata incomplete: %+v", e)
		}
	}

	_, awsAddr := NormalizeSource("hashicorp/aws")
	versions, err := c.Versions(awsAddr)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Errorf("Versions(aws) = %v, want 2 entries", versions)
	}
}

// Two versions of the same provider must coexist — that is the whole point of
// keying the cache on the exact version.
func TestCacheKeepsVersionsApart(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Put(testSchema("hashicorp/aws", "5.100.0", "aws_vpc")); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(testSchema("hashicorp/aws", "6.0.0", "aws_vpc", "aws_subnet")); err != nil {
		t.Fatal(err)
	}

	_, address := NormalizeSource("hashicorp/aws")
	old, err := c.Get(address, "5.100.0")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := c.Get(address, "6.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(old.Resources) != 1 || len(fresh.Resources) != 2 {
		t.Errorf("versions collided: %d and %d resources", len(old.Resources), len(fresh.Resources))
	}
}

func TestCacheRemove(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	ps := testSchema("hashicorp/aws", "5.100.0", "aws_vpc")
	if err := c.Put(ps); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ps.Address, "5.100.0"); err != nil {
		t.Fatal(err)
	}
	if c.Has(ps.Address, "5.100.0") {
		t.Error("Has() = true after Remove")
	}
}

// A truncated write must not survive as a readable-but-wrong schema.
func TestCacheWritesAtomically(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	ps := testSchema("hashicorp/aws", "5.100.0", "aws_vpc")
	if err := c.Put(ps); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(c.entryDir(ps.Address, "5.100.0"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Errorf("temp file %q left behind", e.Name())
		}
	}
}

func TestDefaultCacheDirHonoursXDG(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/custom/cache")
	dir, err := DefaultCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/custom/cache", "vishwakarma", "schemas"); dir != want {
		t.Errorf("DefaultCacheDir() = %q, want %q", dir, want)
	}
}
