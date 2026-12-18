#!/bin/sh
# Copyright 2026 BitWise Media Group Ltd
# SPDX-License-Identifier: MIT
#
# Fuzz every target in the module for FUZZTIME each (default 30s), one after
# another: `go test -fuzz` takes a single target in a single package. A
# failing input lands in <pkg>/testdata/fuzz/<target>/; commit it, and it
# runs with the unit tests from then on. The seed corpora already run with
# every `make test`.
set -eu

fuzztime="${FUZZTIME:-30s}"
for pkg in $(go list ./...); do
  for target in $(go test -list '^Fuzz' "$pkg" | grep '^Fuzz' || true); do
    echo "==> $target ($pkg, $fuzztime)"
    go test -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime" "$pkg"
  done
done
