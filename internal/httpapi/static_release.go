//go:build release

package httpapi

import (
	"io/fs"
	"net/http"

	"ks-agent/internal/embedded"
)

// staticFS serves the frontend bundled into the binary (release builds).
func staticFS() http.FileSystem {
	sub, err := fs.Sub(embedded.Dist, embedded.DistDirRoot)
	if err != nil {
		return nil
	}
	return http.FS(sub)
}
