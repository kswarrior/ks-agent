// Package embedded holds the React frontend and Rust engine bundled into the
// ks-agent binary so a release is a single executable file.
//
//go:build release

package embedded

import _ "embed"

//go:embed _assets/dist/*
var Dist embed.FS

//go:embed _assets/ks-engine
var Engine []byte

// DistDirRoot is the virtual root path used to strip when serving files.
const DistDirRoot = "dist"
