package httpapi

import (
	"io/fs"
	"os"
)

// Methods used by the SPA handler without importing os at every call site.
type dirFS string

func (d dirFS) Open(name string) (fs.File, error) { return os.Open(string(d) + "/" + name) }

func osDir(dir string) fs.FS { return dirFS(dir) }

