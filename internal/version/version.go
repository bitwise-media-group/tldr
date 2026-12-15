// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package version carries the build metadata stamped in with -ldflags -X: by
// goreleaser (.goreleaser.yaml) for releases, by scripts/images-context.sh for
// edge images, and by the go archetype's build script for local builds.
package version

// Version, Commit and BuildDate are overwritten at link time; the defaults
// mark a build from a plain `go build` or `go run`.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)
