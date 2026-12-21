# Overview

**tldr** is a private documentation host. It replaces GitHub Pages for sites that shouldn't be public: the same
path-based layout, `/<site>/` per project, but served from a GCS or S3 bucket on your own cluster, behind an OIDC
sign-in, with an index of every site generated at `/`. Anonymous reading is an option: where the network already decides
who can connect, readers can browse without signing in.

It is one Go binary, `tldr`, with a subcommand for each role:

| Subcommand     | Where it runs                        | What it does                                              |
| -------------- | ------------------------------------ | --------------------------------------------------------- |
| `tldr serve`   | the cluster (the chart's Deployment) | answers every request from the bucket, behind the sign-in |
| `tldr publish` | CI, or a workstation                 | uploads a built site as a new deploy, then makes it live  |
| `tldr cleanup` | the cluster (the chart's CronJob)    | prunes superseded and abandoned deploys                   |
| `tldr version` | anywhere                             | prints the build version                                  |

## What ships

- **The CLI**, for every desktop OS: release archives on GitHub and a Homebrew cask. See [Install the CLI](install.md).
- **The image**, `ghcr.io/bitwise-media-group/tldr`: distroless, non-root, multi-arch, cosign-signed and
  provenance-attested.
- **The Helm chart**, `oci://ghcr.io/bitwise-media-group/tldr/charts/tldr`: the server Deployment, its Service and
  route, the cleanup CronJob, and optional extras for dex, GKE and Cilium. See [Deploy with Helm](helm.md).

## What a reader gets

- **One index.** `/` lists every published site, with its title, description and when it was last published. The page is
  generated from the bucket, so nobody edits it by hand.
- **GitHub Pages URLs.** `/<site>/a/b/` serves `a/b/index.html`; `/<site>/a/b` serves the object, redirects to `a/b/`,
  or serves `a/b.html`; a missing page serves the site's own `404.html`. Sites built for `/<repo>/` on GitHub Pages
  serve unchanged.
- **One sign-in.** Any OIDC provider, dex included. A session lasts an hour, and the provider's own session makes the
  next sign-in silent. Or none: `server.auth.mode` can open reading to anyone and keep sign-in optional, or drop it.

## What a publisher gets

```sh
tldr publish --bucket gs://my-docs --site my-repo --dir site
```

The publish is atomic. Every file uploads under a new deploy ID before the site's pointer moves, so readers see the old
site or the new one, never a mix. A failed publish leaves the old site live. See
[Publishing & cleanup](../concepts/publishing.md).

## Where it sits

```mermaid
flowchart LR
  ci["CI<br/>tldr publish"]
  bucket[("bucket<br/>sites/&lt;site&gt;/…")]
  srv["tldr serve<br/>Deployment"]
  job["tldr cleanup<br/>CronJob"]
  idp["OIDC provider"]
  user(("reader"))
  ci -- "deploy, then site.json" --> bucket
  srv -- "reads" --> bucket
  job -- "prunes" --> bucket
  user -- "https://docs.example.com/" --> srv
  srv -. "sign-in" .-> idp
```

The chart installs the two workloads. The bucket, the cloud identities that reach it and the OIDC client are yours to
provide; [Deploy with Helm](helm.md) lists what each needs.

!!! info "BitWise Media Group's own clusters"

    The organisation's platform clusters run tldr from
    [technical-docs-app-manifests](https://github.com/bitwise-media-group/technical-docs-app-manifests): a Flux
    `OCIRepository` and `HelmRelease` of this chart, plus the per-cloud terraform modules that create the bucket and
    its grants. That repository documents its own contract; nothing here depends on it.

Next: [Install the CLI](install.md).
