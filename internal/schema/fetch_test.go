package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The scratch workspace is the only thing that makes `terraform providers
// schema -json` return anything at all, so its contents have to be right.
func TestWriteRequiredProviders(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		version string
		want    []string
		absent  []string
	}{
		{
			name:    "pinned version",
			source:  "hashicorp/aws",
			version: "5.100.0",
			want:    []string{`aws = {`, `source = "hashicorp/aws"`, `version = "5.100.0"`},
		},
		{
			name:    "constraint",
			source:  "hashicorp/azurerm",
			version: "~> 4.0",
			want:    []string{`azurerm = {`, `source = "hashicorp/azurerm"`, `version = "~> 4.0"`},
		},
		{
			name:   "no version means latest",
			source: "hashicorp/google",
			want:   []string{`google = {`, `source = "hashicorp/google"`},
			absent: []string{"version ="},
		},
		{
			name:   "hyphenated local name",
			source: "hashicorp/google-beta",
			want:   []string{`google-beta = {`},
		},
		{
			name:   "third party provider",
			source: "integrations/github",
			want:   []string{`github = {`, `source = "integrations/github"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := writeRequiredProviders(dir, tc.source, tc.version); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "versions.tf"))
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in:\n%s", want, got)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(got, absent) {
					t.Errorf("unexpected %q in:\n%s", absent, got)
				}
			}
		})
	}
}

// Only an exact version may be served from cache. A constraint has to go back
// to terraform every time, because what it resolves to changes as the registry
// publishes new releases.
func TestFetchCacheEligibility(t *testing.T) {
	cases := []struct {
		version   string
		cacheable bool
	}{
		{"5.100.0", true},
		{"6.0.0-beta1", true},
		{"~> 5.0", false},
		{">= 5.0.0", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsExactVersion(tc.version); got != tc.cacheable {
			t.Errorf("IsExactVersion(%q) = %v, want %v", tc.version, got, tc.cacheable)
		}
	}
}

func TestLoadUncachedProvider(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &Fetcher{Cache: cache}
	if _, err := f.Load("aws"); err == nil {
		t.Error("Load on an empty cache succeeded, want ErrNotCached")
	}
}

// Load with no version picks the most recently fetched one.
func TestLoadPicksNewestCachedVersion(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	older := testSchema("hashicorp/aws", "5.100.0", "aws_vpc")
	newer := testSchema("hashicorp/aws", "6.0.0", "aws_vpc", "aws_subnet")
	newer.FetchedAt = older.FetchedAt.Add(time.Hour)
	for _, ps := range []*ProviderSchema{older, newer} {
		if err := cache.Put(ps); err != nil {
			t.Fatal(err)
		}
	}

	f := &Fetcher{Cache: cache}
	got, err := f.Load("aws")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "6.0.0" {
		t.Errorf("Load picked %s, want the most recently fetched (6.0.0)", got.Version)
	}

	// An explicit version still wins.
	pinned, err := f.Load("aws@5.100.0")
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Version != "5.100.0" {
		t.Errorf("Load(aws@5.100.0) returned %s", pinned.Version)
	}
}
