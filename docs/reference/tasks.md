# Tasks

Every verb is a [mise](https://mise.jdx.dev) task. The shared [toolchain](https://oss.bitwisemedia.uk/toolchain/),
mounted at `.mise/`, provides the pinned tools, the common lint contract and the docs-site tasks; the go archetype adds
the Go gates and the GoReleaser tasks; the repository's `tasks.toml` adds the image build context and the chart renders.
The `Makefile` only forwards: `make <task>` is `mise run <task>`.

| Task                  | What it does                                                                                                                                  |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `make test`           | `go test -race` with coverage (through gotestsum, into `coverage/`) on the host OS, a compile-only pass for the other GOOS, then `test-chart` |
| `make test-chart`     | `helm lint --strict`, then `helm template` across every combination the chart's templates branch on                                           |
| `make lint`           | license headers, golangci-lint + govulncheck per GOOS, hadolint + grype, helm lint + kubescape, shellcheck, actionlint + zizmor, prose        |
| `make fmt`            | `go fmt` + `golangci-lint --fix`, prose format, license headers                                                                               |
| `make tidy`           | `go mod tidy`                                                                                                                                 |
| `make build`          | the `tldr` binary at the repository root, version-stamped from `git describe`                                                                 |
| `make snapshot`       | `goreleaser release --snapshot`: every archive and the per-arch images in `dist/`, no signing, notarization or publish                        |
| `make images-context` | cross-compiles the linux binaries into `dist/images/` for `patchy build --all --dry-run` (the edge image)                                     |
| `make docs-build`     | `zensical build` of this site into `site/`                                                                                                    |
| `make serve`          | this site on <http://localhost:8008>, with live reload                                                                                        |
| `make ci`             | `lint`, `test`, `build` and `docs-build`: what the reusable CI workflow runs                                                                  |
| `make pr`             | `tidy`, `fmt`, `lint`, `test`, `build` and `docs-build`, then `./commit.sh` if present                                                        |
| `make help`           | every task                                                                                                                                    |

The Go toolchain and govulncheck are pinned in the root `mise.toml`; `goos` there is `linux darwin windows`, because the
CLI ships for every desktop OS even though the server only runs on linux. `make release` is the release workflow's, run
with the signing material in its environment; locally, `make snapshot` is the closest thing.

## Running the server locally

```sh
make build
./tldr publish --bucket "file://$PWD/.build/bucket?create_dir=true" --site demo --dir site
./tldr serve --bucket "file://$PWD/.build/bucket" --insecure-no-auth --listen 127.0.0.1:8080
```

`make docs-build` first gives `--dir site` something to publish: this site.

## The server tests

`make test` covers:

- **the resolver**, table-driven on an in-memory bucket: directories, trailing slashes, `.html` fallbacks, the site's
  `404.html`, unknown and orphaned sites;
- **traversal and reserved paths**: `..`, `.`, backslashes and NUL (raw and percent-encoded) get a 400, and reserved
  names never reach the bucket;
- **headers**: types, cache classes, security headers, ETag and `If-None-Match` / `If-Modified-Since`;
- **the index**, its HTML escaping and `/_/sites.json`;
- **atomicity**: a site published twice through `publish`, read mid-publish and after;
- **auth**, against an in-process fake OIDC issuer: the full PKCE flow, cookie tampering and forgery, expiry, group
  denial, state and nonce mismatches, and open redirects;
- **cleanup retention** on a file-backed bucket with controlled object ages: keep counts, the live deploy, in-flight
  uploads, abandoned sites and dry runs.

## The chart renders

`scripts/test-chart.sh` sets the two required values (`bucket`, `server.externalURL`) and renders the chart with each
option the templates branch on: the `DexClient`, a bring-your-own OIDC Secret, `allowedGroups` as a string and as a
list, bring-your-own ServiceAccounts, a digest-pinned image, the HTTPRoute, the Ingress with and without TLS, the GKE
and Cilium extras, and the PDB and topology spread switched off. A broken combination fails here instead of at install
time. `make lint` lints and kubescans the default render, with accepted findings in `.kubescape/exceptions.json`.

## The task file

```toml
--8<-- "tasks.toml"
```
