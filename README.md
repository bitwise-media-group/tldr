# tldr

**tldr** is a private documentation host. It serves every project's static docs site from a GCS or S3 bucket, behind an
OIDC sign-in, at `https://<host>/<site>/` with GitHub Pages semantics. It generates an index of every site at `/`,
publishes are atomic, and old deploys are pruned.

It is one Go binary with a subcommand per role:

- `tldr serve` answers requests from the bucket, behind the sign-in (in the cluster).
- `tldr publish` uploads a built site as a new deploy, then makes it live (in CI, or on a workstation).
- `tldr cleanup` prunes superseded and abandoned deploys (a CronJob in the cluster).

The documentation site is at <https://oss.bitwisemedia.uk/tldr/>.

## Install

| What           | Where                                                                                       |
| -------------- | ------------------------------------------------------------------------------------------- |
| CLI (Homebrew) | `brew install --cask bitwise-media-group/tap/tldr`                                          |
| CLI (archives) | [GitHub releases][releases]: linux, darwin and windows × amd64 and arm64                    |
| Image          | `ghcr.io/bitwise-media-group/tldr:vX.Y.Z`: distroless static, non-root, linux/amd64 + arm64 |
| Helm chart     | `oci://ghcr.io/bitwise-media-group/tldr/charts/tldr`, version `X.Y.Z`                       |

Homebrew core has an unrelated `tldr` formula (the [tldr-pages] client) that installs a binary of the same name, so
always use the fully-qualified cask name, and uninstall that formula first if you have it.

## Quick start

You need a bucket, cloud identities for the chart's two ServiceAccounts (read for the server, delete for cleanup), and
an OIDC client whose redirect URI is `<externalURL>/_/auth/callback`, stored in a Secret with `issuer`, `clientID` and
`clientSecret` keys. With [dex-client-controller], `dexClient.enabled=true` creates it for you.

```sh
helm install tldr oci://ghcr.io/bitwise-media-group/tldr/charts/tldr --version X.Y.Z \
  --namespace tldr --create-namespace \
  --set bucket=gs://my-docs \
  --set server.externalURL=https://docs.example.com \
  --set server.oidc.secretName=tldr-oidc \
  --set httpRoute.enabled=true \
  --set-json 'httpRoute.parentRefs=[{"name":"platform","namespace":"gateway"}]'
```

Then, from a checkout with a built site and credentials that can write to the bucket:

```sh
zensical build   # or any static site generator: --dir is the built tree
tldr publish --bucket gs://my-docs --dir site
```

`--site` defaults to the last path segment of `site_url`, `repo_url` or `repo_name`, and `--title`, `--description` and
`--repo-url` to `site_name`, `site_description` and `repo_url`, all in `./zensical.toml`. The site is live at
`https://docs.example.com/my-repo/` within 30 seconds. See [Deploy with Helm][helm] and [Publish a site][publish] for
the details.

## Verify

Release images are signed keyless by the org's reusable release workflow, edge images (`vX.Y.Z-edge.<ts>.g<sha>`, one
per push to `main`) by this repository's `release.yaml`, and charts by its `helm.yaml`. Everything is
provenance-attested.

```sh
cosign verify ghcr.io/bitwise-media-group/tldr:vX.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/bitwise-media-group/github-workflows/' \
  --certificate-github-workflow-repository bitwise-media-group/tldr

cosign verify ghcr.io/bitwise-media-group/tldr/charts/tldr:X.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/bitwise-media-group/tldr/\.github/workflows/helm\.yaml@'

gh attestation verify oci://ghcr.io/bitwise-media-group/tldr:vX.Y.Z --owner bitwise-media-group
gh attestation verify tldr_X.Y.Z_linux_amd64.tar.gz --owner bitwise-media-group
```

[Releases & channels][releases-docs] covers edge builds, binary signatures and the rest.

## Developing

```sh
make test       # go test -race, then helm lint --strict + every chart option rendered
make lint       # license headers, golangci-lint + govulncheck, containers, helm, shell, workflows, prose
make build      # ./tldr, version-stamped
make snapshot   # goreleaser --snapshot: every archive and image in dist/, nothing published
make serve      # the documentation site on localhost:8008

# the server against a local directory, without sign-in (loopback only)
./tldr publish --bucket "file://$PWD/.build/bucket?create_dir=true" --site demo --dir site
./tldr serve --bucket "file://$PWD/.build/bucket" --insecure-no-auth --listen 127.0.0.1:8080
```

Every task is a [mise] task from the shared toolchain at `.mise/`; `make <task>` only forwards. See [Tasks][tasks].

## Running it on the platform clusters

BitWise Media Group's own clusters run tldr from [technical-docs-app-manifests]: a Flux `OCIRepository` and
`HelmRelease` of this chart, plus the per-cloud terraform modules that create the bucket and its grants.

[releases]: https://github.com/bitwise-media-group/tldr/releases
[tldr-pages]: https://tldr.sh
[dex-client-controller]: https://github.com/bitwise-media-group/dex-client-controller
[helm]: https://oss.bitwisemedia.uk/tldr/getting-started/helm/
[publish]: https://oss.bitwisemedia.uk/tldr/getting-started/publish/
[releases-docs]: https://oss.bitwisemedia.uk/tldr/concepts/releases/
[tasks]: https://oss.bitwisemedia.uk/tldr/reference/tasks/
[mise]: https://mise.jdx.dev
[technical-docs-app-manifests]: https://github.com/bitwise-media-group/technical-docs-app-manifests
