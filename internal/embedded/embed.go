// Package embedded holds the React frontend and Rust engine bundled into the
// ks-agent binary so a release is a single executable file.
//
//go:build release

package embedded

import "embed"

//go:embed _assets/dist/*
var Dist embed.FS

//go:embed _assets/ks-engine
var Engine []byte

// DistDirRoot is the embed path containing the built frontend assets
// (_assets/dist/, matching the //go:embed pattern above).
const DistDirRoot = "_assets/dist"
