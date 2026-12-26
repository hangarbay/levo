//go:build desktop

package desktopui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var assets embed.FS

// FS returns the built desktop shell assets embedded in the binary.
func FS() (fs.FS, error) { return fs.Sub(assets, "dist") }
