//go:build !release

package config

// embeddedEngineBinImpl returns ok=false for non-release builds: the engine
// is located on disk via candidates in FromEnv.
func embeddedEngineBinImpl() (string, bool) { return "", false }
