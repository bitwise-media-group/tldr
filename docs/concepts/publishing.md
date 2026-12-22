# Publishing & cleanup

## The bucket layout

```text
sites/<site>/deploys/<deploy-id>/**   one immutable upload of a site's built tree
sites/<site>/site.json                {"deploy", "title", "description", "repo_url", "updated"}
```

A deploy ID is `<UTC yyyymmddhhmmss>-<commit, 7 characters>`, so IDs sort by upload time. `site.json` is the only object
that changes: it names the live deploy and carries what the index shows.

## Publishing

```sh
tldr publish --bucket <url> [--site <name>] --dir site [--title … --description … --repo-url … --commit …]
```

1. The command reads the `[project]` table of `./zensical.toml` (`--config`) for its defaults: `--site` is the
   lowercased last path segment of `site_url`, `repo_url` or `repo_name` (the first that is a valid site name), and
   `--title`, `--description` and `--repo-url` are `site_name`, `site_description` and `repo_url`. `--commit` defaults
   to `$GITHUB_SHA`, or `local`.
2. It uploads every regular file under `--dir` to `sites/<site>/deploys/<new id>/`, 16 at a time, with its Content-Type
   set. Symlinks are skipped, never followed.
3. Only then does it write `sites/<site>/site.json`.

A single object write is atomic on GCS and S3, so readers move from the old deploy to the new one in one step. If the
upload fails part-way, the old deploy stays live and the partial one is left for cleanup.

`--bucket` takes `gs://<bucket>` (Application Default Credentials), `s3://<bucket>?region=<region>` (the default AWS
chain) or `file:///<dir>` (local). The caller needs to list the bucket and write objects, but never to delete them.

## Cleanup

The chart's CronJob (`tldr-cleanup` for a release named `tldr`) runs `tldr cleanup` on `cleanup.schedule`
(`17 3 * * *`), with `--keep` from `cleanup.keep`. Other flags go in `cleanup.extraArgs`; set `cleanup.enabled=false` to
prune some other way.

- **A site with a `site.json`** keeps its live deploy and the newest `--keep` (3) others, as rollback targets. Older
  deploys are deleted once they're `--min-age` (an hour) old.
- **A site without a `site.json`** (its first publish failed, or it was retired by deleting the pointer) keeps every
  deploy for `--abandoned-after` (7 days), then loses them all.
- **A site whose `site.json` can't be read** is left alone. Deleting on a guess could remove the live deploy.

A deploy's age is its **newest object's**, not the time in its ID, so a slow upload that is still writing is never
removed. `--dry-run` reports what it would delete.

## Rolling back

Point `site.json` at an older deploy. Cleanup always keeps the live deploy, whatever its age:

```sh
gcloud storage cat gs://<bucket>/sites/<site>/site.json          # the live deploy
gcloud storage ls gs://<bucket>/sites/<site>/deploys/            # the kept ones

aws s3 cp s3://<bucket>/sites/<site>/site.json -                 # the same on S3
aws s3 ls s3://<bucket>/sites/<site>/deploys/
```

Edit `deploy` and write it back. The servers pick it up within the pointer TTL.

## Versioning

tldr never needs bucket versioning, but it is worth turning on, with a lifecycle rule that expires noncurrent versions
after a week or so. An overwritten `site.json` or a pruned deploy can then be restored until the rule removes it.
