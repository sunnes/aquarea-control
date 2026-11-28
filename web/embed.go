// Package web holds the built single-page app (web/dist), embedded into the
// server binary. Build output is never committed: web/dist holds only
// .gitkeep until `npm run build` runs, and the server then serves a "UI not
// built" page instead of the app.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist returns the built app rooted at web/dist.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // the directory is embedded at build time
	}
	return sub
}
