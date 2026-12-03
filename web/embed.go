// Package web embeds the built frontend into the Go binary.
//
// The build directory is produced by `npm run build` (or `make build`), so
// the frontend must be built before the Go code compiles.
package web

import (
	"embed"
	"io/fs"
)

// The "all:" prefix keeps files starting with "_" (SvelteKit's _app folder).
//
//go:embed all:build
var build embed.FS

// Build returns the built frontend, rooted at the build directory.
func Build() fs.FS {
	sub, err := fs.Sub(build, "build")
	if err != nil {
		panic(err) // unreachable: "build" is a valid path
	}
	return sub
}
