package tfexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hashicorp/hc-install/product"
	"github.com/hashicorp/hc-install/releases"
)

// CacheRoot is where everything the program can download again is kept,
// honouring XDG_CACHE_HOME.
func CacheRoot() (string, error) {
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "vishwakarma"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "vishwakarma"), nil
}

// ownPath is where Install puts terraform. It is not on the user's PATH, so it
// never stands in for a terraform they install themselves.
func ownPath() (string, error) {
	root, err := CacheRoot()
	if err != nil {
		return "", err
	}
	name := "terraform"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(root, "terraform", name), nil
}

// Install downloads the latest terraform from HashiCorp for Vishwakarma's own
// use, checking its signature and checksum, and returns where it is.
func Install(ctx context.Context) (string, error) {
	path, err := ownPath()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	// Unpacked beside its final place and then moved, so that an interrupted
	// download never leaves half a program behind.
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "terraform-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	latest := &releases.LatestVersion{Product: product.Terraform, InstallDir: tmp, Timeout: 10 * time.Minute}
	if _, err := latest.Install(ctx); err != nil {
		return "", fmt.Errorf("downloading terraform: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Another run may have finished first.
		if _, statErr := os.Stat(path); statErr != nil {
			return "", err
		}
	}
	return path, nil
}
