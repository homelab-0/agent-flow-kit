// Package webui holds the web app's built files (web/ in the repository
// is their source; npm run build in web/ writes them here). They are
// committed, so go build and go install need no Node, and a CI check
// rebuilds them and fails when they differ.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files are the web app's files, index.html at the root.
func Files() fs.FS {
	f, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return f
}
