#!/bin/sh
# Copyright 2026 BitWise Media Group Ltd
# SPDX-License-Identifier: MIT
#
# Cross-compile the binary the Dockerfile copies in, into the build context
# patchy.yaml's image entry uses: dist/images/linux/<arch>/tldr, the
# $TARGETPLATFORM/<binary> layout of goreleaser's dockers_v2 context, so the
# same Dockerfile serves both. Same ldflags contract as .goreleaser.yaml.
#
# In an edge build (the patchy-publish action's prepare step, CHANNEL=edge)
# the binary reports the version its image is tagged with, from the same
# VERSION, PATCHY_TIMESTAMP and GIT_COMMIT the tag template expands:
# <VERSION>-edge.<PATCHY_TIMESTAMP>.g<short commit>. Otherwise VERSION (or
# git describe) is used as-is.
set -eu

out=dist/images
module=$(go list -m)
commit=${GIT_COMMIT:-$(git rev-parse HEAD)}
short=$(printf '%.7s' "$commit")
if [ "${CHANNEL:-}" = edge ]; then
  version="${VERSION:?VERSION is the next release}-edge.${PATCHY_TIMESTAMP:?}.g${short}"
else
  version=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
fi
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
date=$(date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$epoch" +%Y-%m-%dT%H:%M:%SZ)
ldflags="-s -w \
  -X $module/internal/version.Version=$version \
  -X $module/internal/version.Commit=$short \
  -X $module/internal/version.BuildDate=$date"

rm -rf "$out"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$ldflags" \
    -o "$out/linux/$arch/tldr" ./cmd/tldr
done
echo "images-context: $version into $out/"
