// Package web embeds the browser application.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

// Static is the root of served files.
func Static() fs.FS {
	f, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	return f
}
