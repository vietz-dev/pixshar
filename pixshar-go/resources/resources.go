package resources

import (
	"embed"
	"io/fs"
)

//go:embed views public
var files embed.FS

var Views, _ = fs.Sub(files, "views")
var Public, _ = fs.Sub(files, "public")
