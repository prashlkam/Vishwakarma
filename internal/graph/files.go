package graph

import (
	"fmt"
	"regexp"
	"strings"
)

// Standard output file names, matching conventional module layout.
const (
	FileMain      = "main.tf"
	FileProviders = "providers.tf"
	FileVariables = "variables.tf"
	FileOutputs   = "outputs.tf"
	FileLocals    = "locals.tf"
)

// fileNameRE matches a bare Terraform file name. Documents can come from
// anywhere, so a name must never be able to carry a path: no separators, and no
// leading dot (which Terraform would ignore anyway).
var fileNameRE = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*\.tf$`)

// ValidFileName reports whether name is a bare .tf file name.
func ValidFileName(name string) bool { return fileNameRE.MatchString(name) }

// GroupFileError explains why a group cannot use a file name, or returns nil.
func GroupFileError(name string) error {
	if err := checkFileName(name); err != nil {
		return err
	}
	if strings.EqualFold(name, FileMain) && name != FileMain {
		return fmt.Errorf("%q differs from %q only by case", name, FileMain)
	}
	return nil
}

// FileName is the output file the group's nodes are written to.
func (g Group) FileName() string {
	if g.File != "" {
		return g.File
	}
	return sanitizeFileName(g.Name) + ".tf"
}

// checkFileName reports why a group cannot be written to a file name.
//
// Comparisons ignore case because macOS and Windows file systems usually do:
// there, "Outputs.tf" and "outputs.tf" are the same file.
func checkFileName(name string) error {
	if !fileNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a plain .tf file name", name)
	}
	switch lower := strings.ToLower(name); {
	case lower == FileProviders, lower == FileVariables, lower == FileOutputs, lower == FileLocals:
		return fmt.Errorf("%s is reserved; choose another file name", lower)
	case lower == "override.tf", strings.HasSuffix(lower, "_override.tf"):
		return fmt.Errorf("%q would be treated by terraform as an override file", name)
	}
	return nil
}

// sanitizeFileName turns a group name into a safe file stem.
func sanitizeFileName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		case r == ' ', r == '/', r == '.':
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "group"
	}
	return b.String()
}
