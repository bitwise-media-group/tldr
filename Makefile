# Copyright 2026 BitWise Media Group Ltd
# SPDX-License-Identifier: MIT
#
# tldr - everything lives in mise tasks: the go archetype (build/lint/test/
# release machinery) and the common tasks (license, prose, workflow, container,
# helm and shell lint) come from the shared toolchain submodule at .mise/,
# selected in the root mise.toml; tasks.toml carries the repo-local tasks
# (images-context, test-chart). This Makefile is only the thin forwarding shim:
# `make <task>` == `mise run <task>`.
include .mise/archetypes/go/include.mk
