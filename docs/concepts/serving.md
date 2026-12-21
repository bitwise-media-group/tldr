# Serving & sign-in

`tldr serve` answers every request from the bucket. It reads a site's pointer, `sites/<site>/site.json`, to find the
live deploy, then the requested object under `sites/<site>/deploys/<deploy>/`.

## Path resolution

GitHub Pages semantics, so a site built for `https://<org>.github.io/<repo>/` serves unchanged:

| Request                        | Served                                                                                       |
| ------------------------------ | -------------------------------------------------------------------------------------------- |
| `/`                            | the index of every site with a `site.json`, sorted by title                                  |
| `/_/sites.json`                | the same, as JSON                                                                            |
| `/_/sites/<site>/deploys.json` | the site's deploys, for the index's deploy history                                           |
| `/<site>`                      | 301 to `/<site>/` (the query string is kept)                                                 |
| `/<site>/a/b/`                 | `a/b/index.html`                                                                             |
| `/<site>/a/b`                  | the object `a/b`; else 301 to `a/b/` when `a/b/index.html` exists; else `a/b.html`; else 404 |
| anything missing               | the site's own `404.html` with status 404; else a built-in 404 page                          |
| `/_/healthz`                   | 200 while the process is up; no sign-in                                                      |
| `/_/readyz`                    | 200 once the bucket answers; no sign-in                                                      |

Requests other than `GET` and `HEAD` get a 405. A path with a `.` or `..` segment, a backslash, a control byte (NUL
included, encoded or not) or bytes that aren't UTF-8 gets a 400 before it reaches the bucket. A site name must match
`^[a-z0-9][a-z0-9._-]{0,99}$`, so `_` and every name starting with it stay reserved for the server's own `/_/` paths.

## The index

`/` lists every site under a large letter, A to Z, with its path, description, live commit and when it was last
published. A site not republished in 90 days is marked stale. The search at the top is the address itself: type a site's
name or anything it covers, and Enter opens the top match (`/` focuses it from anywhere). The order switches to recently
published, grouped by age, and a filter shows only the stale sites.

Browsers that accept gzip get the index gzipped, so at 1000 sites a visit transfers 60 KiB rather than 1.8 MB of HTML.

Each site's **History** lists its deploys from `/_/sites/<site>/deploys.json`, newest first: the one `site.json` points
at, the ones the cleanup job keeps, and the ones it deletes next, as `--cleanup-keep` tells the server (the chart passes
`cleanup.keep`). For an older deploy it writes out the commands that point `site.json` back at it; it never moves a
pointer itself.

The server's own pages say what was asked for and what failed: a 404 underlines the part of the path that didn't resolve
and names the nearest site for a near miss, and a bucket error is a page, not a bare 502, that says nothing was
unpublished.

## Response headers

- **Content-Type** comes from the file extension (a built-in table, independent of the host's `mime.types`), falling
  back to the object's own type.
- **Content-Encoding**: browsers that accept gzip get HTML, CSS, JavaScript, JSON, XML and SVG of 1 KiB to 4 MiB
  gzipped, with `Vary: Accept-Encoding`. Images, fonts and files stored with an encoding of their own go as stored.
- **ETag** and **Last-Modified** pass through from the bucket; a gzipped response's ETag gains `-gzip` (`"abc"` becomes
  `"abc-gzip"`), since it names a different representation. `If-None-Match` (or `If-Modified-Since` without it)
  answers 304.
- **Cache-Control** is always `private`, so no shared cache keeps a copy: in `required` mode every page sits behind a
  sign-in, in `optional` mode the pages tldr draws differ by reader, and in `none` mode a shared cache would serve pages
  past the network boundary that decides who reads. HTML is `no-cache`, so a publish shows on the next navigation.
  Fingerprinted assets (`bundle.1a2b3c4d.min.js`) are cached for a year as `immutable`. Anything else is cached for five
  minutes.
- **Security headers**: `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`,
  `Content-Security-Policy: frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN`.

## Caching pointers

Each replica caches site pointers and the index for `--pointer-ttl` (30 seconds), including negative answers for sites
that don't exist. A publish is visible within that window, and a stream of requests costs object reads only.

A refresh is shared: however many requests find an entry expired at once, the replica makes one bucket read for it, and
one index rebuild (a list, then the expired pointers, 32 at a time). At 1000 sites the index rebuild is most of what the
server costs in bucket calls; [Capacity & cost](capacity.md) has the numbers and what `--pointer-ttl` saves.

Gzipped site files are kept too, in `--gzip-cache` (32 MiB; the chart's `server.gzipCacheMiB`) of memory per replica, by
object and ETag: a file never changes under its ETag, so each is compressed once and then served without reading the
bucket, at one call (its attributes) per request rather than two. The least recently used files make room for new ones.
`--gzip-cache=0` serves every site file as stored.

## Sign-in

`--auth` (the chart's `server.auth.mode`) decides who can read:

| Mode                 | Who reads                             | Sign-in                                                                     |
| -------------------- | ------------------------------------- | --------------------------------------------------------------------------- |
| `required` (default) | signed-in users in `--allowed-groups` | every page needs one                                                        |
| `optional`           | anyone                                | offered from the index's header; `--allowed-groups` decides who may sign in |
| `none`               | anyone who can reach the server       | none: no OIDC client, no session                                            |

`/_/healthz`, `/_/readyz` and the auth endpoints under `/_/auth/` never need a session.

### Required

Every other path needs a session.

1. A request without one is redirected to the OIDC provider: the authorization code flow with PKCE, a `state` and a
   `nonce`. These ride in a short-lived sealed cookie scoped to `/_/auth/callback`. Only navigations start a sign-in:
   `/_/sites.json`, and any request a browser marks as something else (`Sec-Fetch-Mode` other than `navigate`: a fetch,
   an image, a script), gets a 401. Otherwise each would start a sign-in of its own and overwrite the login cookie of
   the navigation that is signing in.
2. The provider returns to `/_/auth/callback`. The server checks the state, redeems the code with the PKCE verifier,
   verifies the ID token and its nonce, and checks its `groups` claim against `--allowed-groups`. An account outside
   every allowed group gets an "Access denied" page and no session.
3. The session is an AES-GCM sealed cookie (`HttpOnly`, `Secure`, `SameSite=Lax`) carrying `sub`, `email`, the allowed
   groups the user holds and an expiry. The sealing key is derived with HKDF from the OIDC client secret, so every
   replica shares it with no extra Secret, and rotating the client secret signs everyone out.
4. After `--session-ttl` (an hour) the next request signs in again. The provider's own session makes that silent.

### Optional

Anyone reads every page, and nothing redirects to the provider on its own. The header of the pages tldr draws itself
(the index and its notices, such as a 404) has a **Sign in** link to `/_/auth/login?return=<this page>`, which runs the
same flow as above and comes back to the page it started on. A reader who is already signed in goes straight back. A
site's own pages have no tldr header, so a reader signs in from the index.

`--allowed-groups` decides who may sign in, not who may read: an account outside every allowed group gets the "Access
denied" page at the callback, and goes on reading without a session. A session that the allow-list no longer admits
reads anonymously too. Today a session changes only the header, which shows the reader's email; it is the groundwork for
admin actions that will need to know who is asking.

### None

There is no sign-in at all: no OIDC client is read (`--oidc-dir` is ignored), the `/_/auth/` endpoints are 404, and
anyone who can reach the server reads every site. The server logs a warning saying so when it starts. `--allowed-groups`
is refused, since nothing would check it, and the chart refuses `dexClient.enabled` and `server.allowedGroups` alongside
it.

Use it only where the network already decides who can connect: a zero-trust proxy that authenticates every request
before it reaches tldr, or a network only readers can reach. Anything that can reach the Service reads everything, pods
in the cluster included.

### Redirects and the client

The return path is checked before every redirect: only same-origin paths outside `/_/auth/` survive, so
`//evil.example.com`, `https://…` and `/_/auth/logout` become `/`. `/_/auth/logout` clears the session.

In `required` and `optional` modes the server reads the OIDC client from three files in `--oidc-dir` (`/etc/tldr/oidc`):
`issuer`, `clientID` and `clientSecret`, and exits when it can't. The chart mounts them from a Secret: the one
dex-client-controller writes for the chart's `DexClient`, or your own (`server.oidc.secretName`). It requests the
`openid`, `email`, `profile` and `groups` scopes, and the redirect URI is `--external-url` plus `/_/auth/callback`. An
empty `--allowed-groups` admits every user the provider signs in.

## Local runs

```sh
tldr serve --bucket "file://$PWD/.build/bucket" --insecure-no-auth --listen 127.0.0.1:8080
```

`--insecure-no-auth` is `--auth=none` for development: it needs no `--external-url`, and the server refuses it on
anything but a loopback listener. Every flag is in the [CLI reference](../reference/cli.md#tldr-serve).
