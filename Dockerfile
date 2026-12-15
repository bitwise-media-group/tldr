# Copyright 2026 BitWise Media Group Ltd
# SPDX-License-Identifier: MIT

# The tldr image. Nothing is compiled here: the binary is built outside docker
# and this file only assembles the runtime layer around it, copying
# $TARGETPLATFORM/tldr (e.g. linux/amd64/tldr) out of the build context.
#   releases  goreleaser's dockers_v2 (.goreleaser.yaml) hands it a context
#             holding only the binaries it compiled
#   edge      patchy build (patchy.yaml) builds it from dist/images, which
#             `mise run images-context` cross-compiles
# Either way the version is already stamped into internal/version by -ldflags,
# and one buildx run produces the linux/amd64 + linux/arm64 manifest. It cannot
# be `docker build`-ed straight from the repository root.
#
# distroless static is the whole runtime: pure Go, CGO off, nothing is exec'd,
# and the server needs only CA roots (bundled) to reach the OIDC issuer and the
# bucket. Runs as uid 65532 ("nonroot") and works under
# readOnlyRootFilesystem. The workload supplies the subcommand: the chart's
# Deployment runs `serve`, its CronJob `cleanup`.

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

ARG TARGETPLATFORM
COPY ${TARGETPLATFORM}/tldr /usr/local/bin/tldr

USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/tldr"]
