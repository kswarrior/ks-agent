//go:build release

package config

import (
	"os"
	"path/filepath"
	"runtime"

	"ks-agent/internal/embedded"
)

// embeddedEngineBinImpl extracts the embedded Rust engine binary to a temp
// file (release builds only) and returns its path, or ok=false.
func embeddedEngineBinImpl() (string, bool) {
	if len(embedded.Engine) == 0 {
		return "", false
	}
	dir, err := os.MkdirTemp("", "ks-agent-engine-*")
	if err != nil {
		return "", false
	}
	path := filepath.Join(dir, "ks-engine")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if err := os.WriteFile(path, embedded.Engine, 0o755); err != nil {
		return "", false
	}
	return path, true
}
