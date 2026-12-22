# CLI

```text
tldr [--log-level debug|info|warn|error] <command> [flags]
```

One binary for every role. Every subcommand works on the same bucket layout:

```text
sites/<site>/deploys/<deploy-id>/**   one upload of a site's tree (deploy-id = <UTC yyyymmddhhmmss>-<sha7>)
sites/<site>/site.json                which deploy is live, plus what the index shows (written last)
```

`--bucket` takes `gs://<bucket>` (Application Default Credentials: Workload Identity on GKE),
`s3://<bucket>?region=<region>` (the default AWS chain: Pod Identity or IRSA on EKS) or `file:///<dir>` (a local
directory). Logs are JSON on stderr, at `--log-level` (`info`). `tldr --help` and `tldr <command> --help` print the same
reference.

Every subcommand exports OpenTelemetry traces, metrics and logs when the standard `OTEL_*` environment asks for them:
`OTEL_EXPORTER_OTLP_ENDPOINT` turns all three on, `OTEL_<SIGNAL>_EXPORTER` one at a time. With neither, nothing is
exported. See [Observability](../concepts/observability.md).

## `tldr serve`

Serve every site in the bucket with GitHub Pages semantics, and an index of them at `/`, behind an OIDC sign-in or open
to readers. See [Serving & sign-in](../concepts/serving.md).

| Flag                 | Default          | Meaning                                                                                                                                                                                                                |
| -------------------- | ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--bucket`           |                  | the bucket URL                                                                                                                                                                                                         |
| `--listen`           | `:8080`          | listen address                                                                                                                                                                                                         |
| `--external-url`     |                  | the origin users reach tldr at, e.g. `https://docs.example.com`; the redirect URI is `<external-url>/_/auth/callback`                                                                                                  |
| `--auth`             | `required`       | who can read: `required` (every page needs a sign-in), `optional` (anyone reads, sign-in is offered) or `none` (no sign-in; only behind a network that controls access); see [Sign-in](../concepts/serving.md#sign-in) |
| `--oidc-dir`         | `/etc/tldr/oidc` | directory holding the OIDC client's `issuer`, `clientID` and `clientSecret` files; not read with `--auth=none`                                                                                                         |
| `--allowed-groups`   |                  | comma-separated groups allowed to sign in; empty allows every user the provider signs in. With `--auth=optional` they decide who may sign in, not who may read; refused with `--auth=none`                             |
| `--pointer-ttl`      | `30s`            | how long `site.json` and the index are cached                                                                                                                                                                          |
| `--gzip-cache`       | `32`             | MiB of memory for site files kept gzipped, compressed once and served to browsers that accept gzip; `0` serves them as stored                                                                                          |
| `--session-ttl`      | `1h`             | how long a sign-in lasts                                                                                                                                                                                               |
| `--cleanup-keep`     | `3`              | the `--keep` the cleanup job runs with, so the index's deploy history can say what it deletes; `-1` when cleanup runs some other way                                                                                   |
| `--insecure-no-auth` | `false`          | `--auth=none` for development, refused unless `--listen` is a loopback address; not with `--auth`                                                                                                                      |

`/_/healthz` and `/_/readyz` (the bucket is reachable) are unauthenticated. `SIGTERM` drains in-flight requests for up
to 20 seconds.

## `tldr publish`

Upload `--dir` as a new deploy of `--site`, then point the site at it with a single write of `sites/<site>/site.json`,
so readers never see a half-published site. See [Publishing & cleanup](../concepts/publishing.md).

```sh
tldr publish --bucket gs://my-docs --dir site
```

| Flag            | Default                                                    | Meaning                                                         |
| --------------- | ---------------------------------------------------------- | --------------------------------------------------------------- |
| `--bucket`      | required                                                   | the bucket URL                                                  |
| `--site`        | last path segment of `site_url`, `repo_url` or `repo_name` | site name, served at `/<site>/`; `^[a-z0-9][a-z0-9._-]{0,99}$`  |
| `--dir`         | `site`                                                     | the built site's directory                                      |
| `--config`      | `zensical.toml`                                            | the file to read the site, title, description and repo URL from |
| `--title`       | `site_name`                                                | the index title                                                 |
| `--description` | `site_description`                                         | the index description                                           |
| `--repo-url`    | `repo_url`                                                 | the source repository URL                                       |
| `--commit`      | `$GITHUB_SHA`                                              | the commit the site was built from; names the deploy            |
| `--parallel`    | `16`                                                       | concurrent uploads                                              |

The defaults for `--site`, `--title`, `--description` and `--repo-url` come from the `[project]` table of `--config`.
`--site` takes the lowercased last path segment of the first of `site_url`, `repo_url` and `repo_name` that is a valid
site name, so `https://docs.example.com/my-repo/` gives `my-repo`. A missing file leaves the others empty; a missing
file, or no valid name in any of the three, makes `--site` required.

## `tldr cleanup`

Delete deploys that can no longer be served. The chart runs it as a CronJob.

| Flag                | Default  | Meaning                                                      |
| ------------------- | -------- | ------------------------------------------------------------ |
| `--bucket`          | required | the bucket URL                                               |
| `--keep`            | `3`      | deploys to keep per site beside the live one                 |
| `--min-age`         | `1h`     | never delete a deploy younger than this                      |
| `--abandoned-after` | `168h`   | delete every deploy of a site with no `site.json` after this |
| `--dry-run`         | `false`  | report what would be deleted without deleting                |

A deploy's age is its newest object's, so an upload in flight is never removed. It prints
`deleted <n> deploys (<m> objects)`, or `would delete …` with `--dry-run`.

## `tldr version`

```console
$ tldr version
tldr X.Y.Z (1a2b3c4, built 2026-12-15T14:15:00Z)
```

A plain `go build` or `go install` prints `tldr dev (unknown, built unknown)`.

## `tldr completion`

`tldr completion bash|zsh|fish|powershell` prints a shell completion script; `tldr completion <shell> --help` says where
to put it.
