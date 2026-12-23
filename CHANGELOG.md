# Changelog

## [0.1.1](https://github.com/bitwise-media-group/tldr/compare/v0.1.0...v0.1.1) (2026-12-23)


### Bug Fixes

* **deps:** update module gocloud.dev to v0.51.0 ([#25](https://github.com/bitwise-media-group/tldr/issues/25)) ([c5a754e](https://github.com/bitwise-media-group/tldr/commit/c5a754edf1f808b52ebf27db60cfe352d4b1e078))
* **publish:** report the failed upload, not context canceled ([6fb12a4](https://github.com/bitwise-media-group/tldr/commit/6fb12a490611b79183e4a7f8498986b3d93d43b5))

## 0.1.0 (2026-12-22)


### ⚠ BREAKING CHANGES

* the server image moves from <platform registry>/images/tldr (patchy, KMS/keyless signed as this repository's release workflow) to ghcr.io/bitwise-media-group/tldr, signed keyless by the org's reusable release workflow (edge builds by this repository's release.yaml).
* the manifests artifact (manifests/tldr) and the terraform modules are no longer built from this repository; consume them from bitwise-media-group/technical-docs-app-manifests.

### Features

* **chart:** configure OpenTelemetry through telemetry values ([130a995](https://github.com/bitwise-media-group/tldr/commit/130a995784aa2330a9d05536d9fcf982493c6448))
* export OpenTelemetry traces, metrics and logs ([794d906](https://github.com/bitwise-media-group/tldr/commit/794d906f5727354aacbdda84cfc9fd5af42f7794))
* **manifests:** ship tldr as an application image ([a9ec757](https://github.com/bitwise-media-group/tldr/commit/a9ec757ce235cd42fd85598c6ef5aa14c01b93de))
* **modules:** install tldr on GKE and EKS ([99f42df](https://github.com/bitwise-media-group/tldr/commit/99f42dffccfd95000ac79f48c460fda4312839c7))
* **publish:** default --site from site_url, repo_url or repo_name ([7a8689e](https://github.com/bitwise-media-group/tldr/commit/7a8689e6310c1e61520481125ba65d2a38975745)), closes [#23](https://github.com/bitwise-media-group/tldr/issues/23)
* release tldr with goreleaser, a distroless image and a helm chart ([062f70f](https://github.com/bitwise-media-group/tldr/commit/062f70f4b5cbeadd9cec9a09c41992d9817ddf0c))
* serve readers anonymously with --auth=optional|none ([46355d0](https://github.com/bitwise-media-group/tldr/commit/46355d005d02210584e67fc4d6d95debf304c5e1)), closes [#20](https://github.com/bitwise-media-group/tldr/issues/20)
* **server:** gzip the index and the sites' text files ([de7c851](https://github.com/bitwise-media-group/tldr/commit/de7c8512a915a5795f8c5c14e9199cdd52e436cb))
* **server:** redesign the index and the server's own pages ([c6e131e](https://github.com/bitwise-media-group/tldr/commit/c6e131e4b1479bbebd42138348cc85095e3e25fc))
* **server:** serve, publish and prune documentation sites from a bucket ([3c15452](https://github.com/bitwise-media-group/tldr/commit/3c1545257b09cba80398b6f53bb73aeb3ffe4715))


### Bug Fixes

* **auth:** open sealed cookies under one base64 spelling only ([625b076](https://github.com/bitwise-media-group/tldr/commit/625b076ee98218d624e3ab3ded1e69f8df5e6d85))
* **deps:** pin the cluster modules to tagged releases ([8e1c242](https://github.com/bitwise-media-group/tldr/commit/8e1c242ed818e3dae724b17826f5d568253b532e))
* **deps:** source the cluster modules from the Terraform registry ([2e2be02](https://github.com/bitwise-media-group/tldr/commit/2e2be02c45f92a00094aab08680d7efd09523d39))
* **deps:** update module github.com/coreos/go-oidc/v3 to v3.22.0 ([#10](https://github.com/bitwise-media-group/tldr/issues/10)) ([c3188df](https://github.com/bitwise-media-group/tldr/commit/c3188df4989bba383d6924ff832d1ac360a8fdd8))
* **deps:** update module github.com/go-jose/go-jose/v4 to v4.1.9 ([#4](https://github.com/bitwise-media-group/tldr/issues/4)) ([28f94a0](https://github.com/bitwise-media-group/tldr/commit/28f94a0850e2711d4d427123bca5c74b0570fa1b))
* **deps:** update module gocloud.dev to v0.50.0 ([#7](https://github.com/bitwise-media-group/tldr/issues/7)) ([240f39b](https://github.com/bitwise-media-group/tldr/commit/240f39bd411fa9d25ec806eb048744a83b59d26a))
* **deps:** upgrade Go to 1.27.5 and golang.org/x/net to v0.65.0 ([80781c6](https://github.com/bitwise-media-group/tldr/commit/80781c6c3c4d0654bb8118ff3bf11c49fe0cd43b))
* **server:** reject paths that are not UTF-8 ([794d906](https://github.com/bitwise-media-group/tldr/commit/794d906f5727354aacbdda84cfc9fd5af42f7794))
* **server:** share cache refreshes and read pointers in parallel ([794d906](https://github.com/bitwise-media-group/tldr/commit/794d906f5727354aacbdda84cfc9fd5af42f7794))


### Performance Improvements

* **server:** copy responses through a pooled 32 KiB buffer ([794d906](https://github.com/bitwise-media-group/tldr/commit/794d906f5727354aacbdda84cfc9fd5af42f7794))


### Code Refactoring

* move the cluster manifests and modules out of this repository ([5f3d7b9](https://github.com/bitwise-media-group/tldr/commit/5f3d7b992c46160890826d120b0eaad07bce4054))
