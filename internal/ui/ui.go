// Package ui holds the built canvas, embedded so the program is one file.
//
// The files in dist are produced by `npm run build` in web/ and are not checked
// in. Without them the program still builds and says what is missing.
package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// Files returns the built canvas, and false if it was not built.
func Files() (fs.FS, bool) {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, false
	}
	_, err = fs.Stat(dist, "index.html")
	return dist, err == nil
}
