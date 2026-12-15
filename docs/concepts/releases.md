# Releases & channels

tldr ships on two channels. Every version tag is immutable; only the image's `latest` moves, to each new release.

| Channel     | Cut by                        | Image tag                                | Chart version                           |
| ----------- | ----------------------------- | ---------------------------------------- | --------------------------------------- |
| **release** | merging the release-please PR | `vX.Y.Z`, and `latest`                   | `X.Y.Z`                                 |
| **edge**    | every other push to `main`    | `vX.Y.Z-edge.<yyyymmddhhmmss>.g<commit>` | `X.Y.Z-edge.<yyyymmddhhmmss>.g<commit>` |

```mermaid
flowchart LR
  main["push to main"] --> rp{"release cut?"}
  rp -- "no" --> edge["patchy: image<br/>vX.Y.Z-edge.&lt;ts&gt;.g&lt;sha&gt;"] --> echart["helm.yaml: chart<br/>X.Y.Z-edge.&lt;ts&gt;.g&lt;sha&gt;"]
  rp -- "yes" --> gr["goreleaser: archives, cask,<br/>image vX.Y.Z + latest"] --> chart["helm.yaml: chart<br/>X.Y.Z"]
```

## Releases

[release-please](https://github.com/googleapis/release-please) keeps a release PR open from the Conventional Commit
history. Merging it cuts `vX.Y.Z` and stamps the version into `helm/tldr/Chart.yaml` (both `version` and `appVersion`),
and the org's reusable release workflow runs [GoReleaser](https://goreleaser.com) (`.goreleaser.yaml`) against a draft
release. It publishes the release only once every step below has landed:

- **Archives** for `linux`, `darwin` and `windows` × `amd64` and `arm64`, with `checksums.txt` and an SPDX SBOM per
  archive. The darwin binaries are Developer ID-signed and notarized.
- **A cosign bundle per binary**, `tldr_<os>_<arch>.sigstore.json`, signed keyless after notarization, so it verifies
  against the binary that ships.
- **The image**, `ghcr.io/bitwise-media-group/tldr:vX.Y.Z` and `:latest`: a `linux/amd64` + `linux/arm64` manifest on
  distroless static, running as `nonroot` (65532). Nothing is compiled in Docker; the Dockerfile copies in the binary
  GoReleaser built.
- **Build-provenance attestations** over every file in `checksums.txt` and over the image digest.
- **The Homebrew cask**, as a pull request to
  [bitwise-media-group/homebrew-tap](https://github.com/bitwise-media-group/homebrew-tap), merged only after the release
  is published, so the tap never points at assets that don't exist yet.

Then this repository's `helm` job packages `helm/tldr` at the release tag and pushes it to
`oci://ghcr.io/bitwise-media-group/tldr/charts/tldr`, signed and attested. The chart's default image tag is
`v<appVersion>`, so chart `X.Y.Z` runs image `vX.Y.Z`.

## Edge builds

A push to `main` that cuts no release publishes an edge build instead, through the org's
[`patchy-publish`](https://oss.bitwisemedia.uk/github-workflows/actions/patchy-publish/) action and `patchy.yaml`:
`mise run images-context` cross-compiles the binary into `dist/images/`, stamped with the edge version, and patchy
builds the same Dockerfile, scans it with grype (failing on fixable high and critical findings), pushes it and signs it.
The `edge-chart` job then publishes the chart at the same version, so its default image tag names that image.

An edge version is based on the **next** version, the open release PR's, so versions sort the way they were built:
`0.1.0` < `0.2.0-edge.*` < `0.2.0`. Edge builds are pre-releases: a plain range such as `>=0.1.0 <1.0.0` never admits
one, and a pre-release range such as `>=0.1.0-0 <1.0.0-0` admits both channels. Edge builds publish no archives and no
cask.

Releases are rebuilt by GoReleaser, not promoted from edge.

## Verifying

Every image and chart is signed keyless through GitHub Actions OIDC; cosign v3 stores each signature as a sigstore
bundle through the OCI referrers API. The certificate identity names the workflow that signed it:

| Artifact      | Signed by                                                                                       |
| ------------- | ----------------------------------------------------------------------------------------------- |
| release image | `https://github.com/bitwise-media-group/github-workflows/…` (the org reusable release workflow) |
| edge image    | `https://github.com/bitwise-media-group/tldr/.github/workflows/release.yaml@refs/heads/main`    |
| chart (both)  | `https://github.com/bitwise-media-group/tldr/.github/workflows/helm.yaml@refs/heads/main`       |

=== "Release image"

    ```sh
    cosign verify ghcr.io/bitwise-media-group/tldr:vX.Y.Z \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      --certificate-identity-regexp '^https://github.com/bitwise-media-group/github-workflows/' \
      --certificate-github-workflow-repository bitwise-media-group/tldr

    gh attestation verify oci://ghcr.io/bitwise-media-group/tldr:vX.Y.Z --owner bitwise-media-group
    ```

    The reusable workflow signs for every repository that calls it, so
    `--certificate-github-workflow-repository` is what pins the signature to this one.

=== "Edge image"

    ```sh
    cosign verify ghcr.io/bitwise-media-group/tldr:vX.Y.Z-edge.<ts>.g<sha> \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      --certificate-identity https://github.com/bitwise-media-group/tldr/.github/workflows/release.yaml@refs/heads/main
    ```

=== "Chart"

    ```sh
    cosign verify ghcr.io/bitwise-media-group/tldr/charts/tldr:X.Y.Z \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      --certificate-identity-regexp '^https://github.com/bitwise-media-group/tldr/\.github/workflows/helm\.yaml@'

    gh attestation verify oci://ghcr.io/bitwise-media-group/tldr/charts/tldr:X.Y.Z --owner bitwise-media-group
    ```

=== "Release archives"

    ```sh
    gh attestation verify tldr_X.Y.Z_linux_amd64.tar.gz --owner bitwise-media-group
    cosign verify-blob tldr --bundle tldr_linux_amd64.sigstore.json \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      --certificate-identity-regexp '^https://github.com/bitwise-media-group/github-workflows/' \
      --certificate-github-workflow-repository bitwise-media-group/tldr
    ```

A cluster admission policy (Kyverno, sigstore policy-controller) or a Flux `OCIRepository` `verify` block holds the
image and chart to the same identities. A cluster that follows both channels trusts both image identities.

## This site

The release workflow's docs job builds this site at each release tag and publishes it to GitHub Pages; CI builds it on
every pull request. See [Working on the docs](../reference/docs.md).
