# Install the CLI

You need the `tldr` binary wherever a site is published from: a workstation or a CI runner. The server itself runs from
the [container image](helm.md), so a cluster never needs the CLI.

## Homebrew (macOS, Linux)

```sh
brew install --cask bitwise-media-group/tap/tldr
```

!!! warning "Always use the fully-qualified name"

    Homebrew core has an unrelated `tldr` formula, the [tldr-pages](https://tldr.sh) client, and both install a binary
    called `tldr`. A bare `brew install tldr` installs that one, not this. If you already have it, remove it first
    (`brew uninstall --formula tldr`), because the two can't be linked side by side.

Upgrade with `brew upgrade --cask bitwise-media-group/tap/tldr`. The darwin binaries are Developer ID-signed and
notarized, so Gatekeeper runs them without a quarantine workaround.

## Release archives

Every [release](https://github.com/bitwise-media-group/tldr/releases) carries an archive per platform, named
`tldr_<version>_<os>_<arch>`: `linux`, `darwin` and `windows`, each for `amd64` and `arm64`. Windows archives are
`.zip`, the rest `.tar.gz`. Beside them are `checksums.txt`, an SPDX SBOM per archive, and a cosign bundle per binary.

```sh
version=X.Y.Z   # without the v
gh release download "v${version}" --repo bitwise-media-group/tldr \
  --pattern "tldr_${version}_linux_amd64.tar.gz" --pattern checksums.txt
sha256sum --ignore-missing -c checksums.txt
tar -xzf "tldr_${version}_linux_amd64.tar.gz" tldr
sudo install tldr /usr/local/bin/
tldr version
```

Without `gh`, the same files are at `https://github.com/bitwise-media-group/tldr/releases/download/vX.Y.Z/<file>`.

## From source

```sh
go install github.com/bitwise-media-group/tldr/cmd/tldr@latest
```

A `go install` build is unstamped: `tldr version` reports `dev`. Use a release for anything you need to trace.

## Verify what you downloaded

Every release artifact is covered twice: a GitHub build-provenance attestation over every file in `checksums.txt`, and a
keyless cosign signature over each binary. Both were made by the organisation's reusable release workflow,
[github-workflows](https://github.com/bitwise-media-group/github-workflows), running for this repository.

```sh
# the archive's provenance
gh attestation verify "tldr_${version}_linux_amd64.tar.gz" --owner bitwise-media-group

# the binary's signature (the bundle is per binary, not per archive)
gh release download "v${version}" --repo bitwise-media-group/tldr --pattern tldr_linux_amd64.sigstore.json
cosign verify-blob tldr --bundle tldr_linux_amd64.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/bitwise-media-group/github-workflows/' \
  --certificate-github-workflow-repository bitwise-media-group/tldr
```

The image and the chart are verified the same way; see [Releases & channels](../concepts/releases.md#verifying).

Next: [Deploy with Helm](helm.md).
