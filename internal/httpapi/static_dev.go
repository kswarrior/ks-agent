//go:build !release

package httpapi

import "net/http"

// staticFS returns nil for dev builds: the frontend is served from dist/ on
// disk by Server.static.
func staticFS() http.FileSystem {
	return nil
}
