package schema

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/prashanth/vishwakarma/internal/tfexec"
)

// exactVersionRE matches a concrete version rather than a constraint. Only an
// exact version can be answered from cache: "~> 5.0" resolves differently over
// time, so it always has to go back to terraform.
var exactVersionRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// IsExactVersion reports whether v pins a single version.
func IsExactVersion(v string) bool { return exactVersionRE.MatchString(v) }

// Fetcher obtains provider schemas from terraform, caching them by version.
type Fetcher struct {
	Cache *Cache
	// TerraformPath overrides the terraform binary; empty means look in PATH.
	TerraformPath string
	// Log, if set, receives progress lines. Fetching a cold provider takes
	// tens of seconds, almost all of it downloading.
	Log func(line string)
}

// NewFetcher builds a Fetcher over the default cache location.
func NewFetcher() (*Fetcher, error) {
	cache, err := NewCache("")
	if err != nil {
		return nil, err
	}
	return &Fetcher{Cache: cache}, nil
}

func (f *Fetcher) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log(fmt.Sprintf(format, args...))
	}
}

// FetchOptions controls a fetch.
type FetchOptions struct {
	// Force re-fetches even when an exact version is already cached.
	Force bool
}

// Fetch resolves a provider reference such as "aws", "hashicorp/aws@5.100.0",
// or "hashicorp/aws@~> 5.0" into a normalized schema.
//
// The sequence exists because `terraform providers schema -json` only reports
// providers that are installed in an initialized working directory: there is no
// way to ask terraform about a provider without first creating a workspace that
// requires it.
func (f *Fetcher) Fetch(ctx context.Context, ref string, opts FetchOptions) (*ProviderSchema, error) {
	rawSource, version := ParseRef(ref)
	if rawSource == "" {
		return nil, fmt.Errorf("no provider given")
	}
	source, address := NormalizeSource(rawSource)

	if !opts.Force && IsExactVersion(version) && f.Cache.Has(address, version) {
		f.logf("using cached schema for %s@%s", source, version)
		return f.Cache.Get(address, version)
	}

	workDir, err := os.MkdirTemp("", "vishwakarma-schema-")
	if err != nil {
		return nil, fmt.Errorf("creating scratch workspace: %w", err)
	}
	defer os.RemoveAll(workDir)

	if err := writeRequiredProviders(workDir, source, version); err != nil {
		return nil, err
	}

	// No plugin cache is configured here on purpose. Provider binaries are
	// enormous — a single one ran to 845 MB in testing and filled the disk —
	// and caching them would only help when fetching a second version of a
	// provider already fetched, since anything else is answered from the schema
	// cache without running terraform at all. The download lands in the scratch
	// directory and is discarded with it. A user who wants the binaries kept
	// can set TF_PLUGIN_CACHE_DIR themselves; it is inherited from here.
	tf := &tfexec.Terraform{ExecPath: f.TerraformPath, Dir: workDir, Log: f.Log}

	f.logf("initializing scratch workspace for %s", displayRef(source, version))
	if err := tf.Init(ctx); err != nil {
		return nil, fmt.Errorf("initializing %s: %w", displayRef(source, version), err)
	}

	// init has now resolved the constraint, so ask terraform which version it
	// actually selected rather than guessing from the constraint.
	resolved, terraformVersion, err := resolveVersion(ctx, tf, address)
	if err != nil {
		return nil, err
	}
	f.logf("resolved %s to %s", source, resolved)

	if !opts.Force && f.Cache.Has(address, resolved) {
		f.logf("using cached schema for %s@%s", source, resolved)
		return f.Cache.Get(address, resolved)
	}

	f.logf("reading provider schema")
	raw, err := tf.ProvidersSchema(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading schema for %s: %w", source, err)
	}

	schemas, err := ParseProvidersSchema(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}

	ps, ok := schemas[address]
	if !ok {
		return nil, fmt.Errorf("terraform returned no schema for %s (got: %s)", address, strings.Join(addressesOf(schemas), ", "))
	}
	ps.Source = source
	ps.Address = address
	ps.Version = resolved
	ps.TerraformVersion = terraformVersion
	ps.FetchedAt = time.Now().UTC()

	if err := f.Cache.Put(ps); err != nil {
		return nil, fmt.Errorf("caching schema: %w", err)
	}
	f.logf("cached %d resources and %d data sources for %s@%s",
		len(ps.Resources), len(ps.DataSources), source, resolved)
	return ps, nil
}

// Load returns a cached schema without touching the network.
func (f *Fetcher) Load(ref string) (*ProviderSchema, error) {
	rawSource, version := ParseRef(ref)
	_, address := NormalizeSource(rawSource)

	if version == "" {
		versions, err := f.Cache.Versions(address)
		if err != nil {
			return nil, err
		}
		if len(versions) == 0 {
			return nil, fmt.Errorf("%w: %s", ErrNotCached, address)
		}
		version = versions[0]
	}
	return f.Cache.Get(address, version)
}

// resolveVersion reports the exact provider version init selected.
func resolveVersion(ctx context.Context, tf *tfexec.Terraform, address string) (providerVersion, terraformVersion string, err error) {
	info, err := tf.Version(ctx)
	if err != nil {
		return "", "", fmt.Errorf("reading terraform version: %w", err)
	}
	v, ok := info.ProviderSelections[address]
	if !ok {
		return "", "", fmt.Errorf("terraform did not select provider %s after init (selected: %s)",
			address, strings.Join(sortedMapKeys(info.ProviderSelections), ", "))
	}
	return v, info.Version, nil
}

// writeRequiredProviders creates the minimal configuration that makes terraform
// install the provider we want to inspect.
func writeRequiredProviders(dir, source, version string) error {
	localName := source
	if i := strings.LastIndex(source, "/"); i >= 0 {
		localName = source[i+1:]
	}

	var b strings.Builder
	b.WriteString("terraform {\n  required_providers {\n")
	fmt.Fprintf(&b, "    %s = {\n", localName)
	fmt.Fprintf(&b, "      source = %q\n", source)
	if version != "" {
		fmt.Fprintf(&b, "      version = %q\n", version)
	}
	b.WriteString("    }\n  }\n}\n")

	path := filepath.Join(dir, "versions.tf")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

func displayRef(source, version string) string {
	if version == "" {
		return source
	}
	return source + "@" + version
}

func addressesOf(schemas map[string]*ProviderSchema) []string {
	out := make([]string, 0, len(schemas))
	for a := range schemas {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func sortedMapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
