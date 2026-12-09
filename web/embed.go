package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// DistFS returns the embedded React production build filesystem.
func DistFS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
