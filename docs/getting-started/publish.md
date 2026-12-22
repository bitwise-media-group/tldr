# Publish a site

Any static site generator works: `tldr publish` uploads a built tree. From a checkout with a built site, holding
credentials that can write to the bucket:

```sh
zensical build   # or mkdocs build, hugo, …: --dir is the built tree
tldr publish --bucket gs://my-docs --dir site
```

```text
published my-repo deploy 20261215141500-1a2b3c4 (212 files, 4818327 bytes): /my-repo/
```

The site is on the index, at `https://docs.example.com/my-repo/`, within the server's pointer TTL (30 seconds).

## What goes on the index

`--site` defaults to the lowercased last path segment of `site_url`, `repo_url` or `repo_name` (the first that is a
valid site name), and `--title`, `--description` and `--repo-url` default to `site_name`, `site_description` and
`repo_url`, all from the `[project]` table of `./zensical.toml` (`--config` names another file; a missing one is fine,
but then `--site` is required). Any other generator, or any override, passes them as flags:

```sh
tldr publish --bucket gs://my-docs --site my-repo --dir public \
  --title "My repo" --description "What it does" --repo-url https://github.com/acme/my-repo
```

`--commit` names the deploy, and defaults to `$GITHUB_SHA`.

## Bucket URLs and credentials

| `--bucket`                      | Credentials                                                               |
| ------------------------------- | ------------------------------------------------------------------------- |
| `gs://<bucket>`                 | Application Default Credentials (`gcloud auth application-default login`) |
| `s3://<bucket>?region=<region>` | the default AWS chain (environment, profile, SSO, instance or pod role)   |
| `file:///<dir>`                 | none: a local directory, for development                                  |

The publisher needs to list the bucket and write objects: `roles/storage.objectUser` on GCS, `s3:ListBucket` and
`s3:PutObject` on S3. It never deletes; that is the cleanup job's.

## From GitHub Actions

Give the job a cloud identity through OIDC, install the CLI, and publish:

```yaml
permissions:
  contents: read
  id-token: write

steps:
  - uses: actions/checkout@v7
  - uses: google-github-actions/auth@v3
    with:
      workload_identity_provider: ${{ vars.GOOGLE_WORKLOAD_IDENTITY_PROVIDER }}
  - name: Install tldr
    env:
      GH_TOKEN: ${{ github.token }}
      TLDR_VERSION: X.Y.Z
    run: |
      gh release download "v${TLDR_VERSION}" --repo bitwise-media-group/tldr \
        --pattern "tldr_${TLDR_VERSION}_linux_amd64.tar.gz" --output - | tar -xz -C "$RUNNER_TEMP" tldr
      echo "$RUNNER_TEMP" >>"$GITHUB_PATH"
  - run: zensical build # however the site is built
  - run: tldr publish --bucket gs://my-docs --dir site
```

On AWS, swap the auth step for `aws-actions/configure-aws-credentials` with `role-to-assume`, and pass
`s3://my-docs?region=<region>`. Pin the actions to commit SHAs in a real workflow.

## Try it locally

No cloud, no sign-in: publish into a directory and serve it on loopback.

```sh
tldr publish --bucket "file://$PWD/.build/bucket?create_dir=true" --site demo --dir site
tldr serve --bucket "file://$PWD/.build/bucket" --insecure-no-auth --listen 127.0.0.1:8080
```

`--insecure-no-auth` is refused on anything but a loopback listener.

## Retiring a site

Delete its pointer, `sites/<site>/site.json`. The site leaves the index within the pointer TTL, and the cleanup job
removes its deploys once they are a week old. See [Publishing & cleanup](../concepts/publishing.md).
