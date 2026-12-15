---
title: tldr
template: home.html
hide:
  - navigation
  - toc
---

<!--
  The home page is rendered entirely by overrides/home.html (the landing).
  This body only provides the page title and meta description for the <head>.
-->

tldr, a private documentation host: every project's static docs site served from a GCS or S3 bucket behind an OIDC
sign-in, with GitHub Pages semantics, an index generated at `/`, atomic publishes and pruned deploys. One Go binary for
the server and the publishing CLI, shipped as release archives, a Homebrew cask, a signed container image and a Helm
chart.
