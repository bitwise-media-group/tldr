# Working on the docs

This site is [Zensical](https://zensical.org), built with uv through the toolchain's docs tasks. Its look comes from the
[flux-containers site](https://oss.bitwisemedia.uk/flux-containers/): the same `docs/stylesheets/extra.css` tokens and
header partials, with a landing page in `overrides/home.html`.

```sh
make serve        # http://localhost:8008, live reload for docs/ edits
make docs-build   # render into site/
```

## Pages that embed live files

The [Helm chart values](helm-values.md) page ends with `helm/tldr/values.yaml`, included verbatim with
`--8<-- "helm/tldr/values.yaml"`, and the [Tasks](tasks.md) page embeds `tasks.toml` the same way. The tables above them
are written by hand: a change to `values.yaml` or a CLI flag updates [Helm chart values](helm-values.md) or
[CLI](cli.md) in the same pull request.

Snippet paths resolve against `docs/` and the repository root (`base_path` in `zensical.toml`). `pymdownx.snippets` runs
with `check_paths`, so a page that includes a file that doesn't exist fails the build loudly.

## The landing page

`overrides/home.html` renders the home page: the hero, the feature grid, the artifact cards and the three steps are
plain HTML there. The header and drawer wordmark are `overrides/partials/header.html` and `nav.html`.

## Linting

Prose under `docs/` follows the house prettier and markdownlint rules (`make lint`). `docs/.markdownlint.yaml` relaxes
the fenced-code rule, because admonition and tab bodies need indentation. `site/` is excluded.

## Publishing

The release workflow's docs job builds the site at each release tag and deploys it to GitHub Pages at
<https://oss.bitwisemedia.uk/tldr/>. CI builds it on every pull request (`make docs-build`), so a broken page fails the
PR. Pages must be set to **Settings → Pages → Source → GitHub Actions**.
