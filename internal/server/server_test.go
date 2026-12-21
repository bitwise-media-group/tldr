// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/auth"
	"github.com/bitwise-media-group/tldr/internal/publish"
	"github.com/bitwise-media-group/tldr/internal/site"
)

const deploy = "20260101000000-abc1234"

func put(t *testing.T, b *blob.Bucket, key, body string) {
	t.Helper()
	if err := b.WriteAll(context.Background(), key, []byte(body), nil); err != nil {
		t.Fatal(err)
	}
}

func pointAt(t *testing.T, b *blob.Bucket, name, id, title string) {
	t.Helper()
	m := &site.Meta{
		Deploy: id, Title: title, Description: title + " docs",
		Updated: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if err := site.WriteMeta(context.Background(), b, name, m); err != nil {
		t.Fatal(err)
	}
}

// fixture is one site, "docs", live at deploy, plus a site with no pointer.
func fixture(t *testing.T) *blob.Bucket {
	t.Helper()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = b.Close() })
	root := site.DeployPrefix("docs", deploy)
	for key, body := range map[string]string{
		"index.html":                  "root index",
		"guide/index.html":            "guide index",
		"guide/install/index.html":    "install index",
		"about.html":                  "about page",
		"assets/app.0123abcd.min.js":  "js",
		"assets/style.css":            "css",
		"exact":                       "exact object",
		"exact/index.html":            "shadowed dir",
		"404.html":                    "site 404",
		"data/report.json":            "{}",
		"fonts/body.woff2":            "font",
		"deep/a/b/c.html":             "deep c",
		"with space/index.html":       "spaced",
		"..hidden/index.html":         "dotdot-prefixed name",
		"guide/install/extra.html":    "extra",
		"guide/install/extra/x.html":  "x",
		"guide/install/extra/y/z.txt": "z",
	} {
		put(t, b, root+key, body)
	}
	pointAt(t, b, "docs", deploy, "Docs")
	// an orphaned deploy with no pointer must never be served
	put(t, b, site.DeployPrefix("orphan", deploy)+"index.html", "orphan")
	return b
}

func newServer(b *blob.Bucket) *Server {
	return New(Options{Bucket: b, PointerTTL: time.Minute})
}

// authServer is a server with an Authenticator whose issuer is never
// contacted (New doesn't, and none of these requests starts a sign-in):
// Require, or Identify when anonymous.
func authServer(t *testing.T, b *blob.Bucket, anonymous bool) *Server {
	t.Helper()
	a, err := auth.New(auth.Config{
		Issuer: "https://issuer.invalid", ClientID: "tldr", ClientSecret: "s3cret",
		ExternalURL: "https://docs.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(Options{Bucket: b, PointerTTL: time.Minute, Auth: a, Anonymous: anonymous})
}

// modes are a server for every --auth mode.
func modes(t *testing.T, b *blob.Bucket) map[string]*Server {
	t.Helper()
	return map[string]*Server{
		"required": authServer(t, b, false), "optional": authServer(t, b, true), "none": newServer(b),
	}
}

func do(h http.Handler, method, target string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestResolve(t *testing.T) {
	s := newServer(fixture(t))
	tests := []struct {
		path     string
		status   int
		body     string
		location string
	}{
		{"/docs", 301, "", "/docs/"},
		{"/docs?x=1", 301, "", "/docs/?x=1"},
		{"/docs/", 200, "root index", ""},
		{"/docs/index.html", 200, "root index", ""},
		{"/docs/guide/", 200, "guide index", ""},
		{"/docs/guide", 301, "", "/docs/guide/"},
		{"/docs/guide?q=a", 301, "", "/docs/guide/?q=a"},
		{"/docs/guide/install/", 200, "install index", ""},
		{"/docs/guide/install", 301, "", "/docs/guide/install/"},
		{"/docs/about", 200, "about page", ""},
		{"/docs/about.html", 200, "about page", ""},
		{"/docs/about/", 404, "site 404", ""},
		{"/docs/exact", 200, "exact object", ""},
		{"/docs/exact/", 200, "shadowed dir", ""},
		{"/docs/deep/a/b/c", 200, "deep c", ""},
		{"/docs/deep/a/", 404, "site 404", ""},
		{"/docs/with%20space/", 200, "spaced", ""},
		{"/docs/..hidden/", 200, "dotdot-prefixed name", ""},
		{"/docs/guide//install/", 200, "install index", ""},
		{"/docs/missing", 404, "site 404", ""},
		{"/docs/guide/install/extra", 200, "extra", ""},
		{"/docs/guide/install/extra/y/z.txt", 200, "z", ""},
		{"/nosuchsite/", 404, "No site is called nosuchsite", ""},
		{"/nosuchsite", 404, "No site is called nosuchsite", ""},
		{"/orphan/", 404, "No site is called orphan", ""},
		{"/Docs/", 404, "Not found", ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			w := do(s, http.MethodGet, tt.path)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d (body %q)", w.Code, tt.status, w.Body.String())
			}
			if tt.body != "" && !strings.Contains(w.Body.String(), tt.body) {
				t.Errorf("body = %q, want it to contain %q", w.Body.String(), tt.body)
			}
			if got := w.Header().Get("Location"); got != tt.location {
				t.Errorf("Location = %q, want %q", got, tt.location)
			}
		})
	}
}

func TestTraversalAndReserved(t *testing.T) {
	b := fixture(t)
	// a secret beside the deploys that traversal would reach
	put(t, b, "secret.txt", "top secret")
	s := newServer(b)
	for _, p := range []string{
		"/docs/../secret.txt",
		"/docs/guide/../../secret.txt",
		"/docs/./index.html",
		"/..",
		"/docs/..",
		"/docs/a\\..\\b",
		"/docs/\x00",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.URL.Path = p // bypass the client-side normalisation curl and browsers do
		r.URL.RawPath = ""
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%q: status = %d, want 400", p, w.Code)
		}
		if strings.Contains(w.Body.String(), "top secret") {
			t.Errorf("%q: leaked an object outside the deploy", p)
		}
	}
	// percent-encoded NUL, backslash and dot-dot arrive decoded; so do bytes
	// that are not UTF-8, which no bucket takes as a key (found by FuzzServe:
	// they were a 502 and an error log)
	for _, p := range []string{"/docs/%00", "/docs/a%5Cb", "/docs/%2E%2E/secret.txt", "/docs/%E2", "/%FF/"} {
		if w := do(s, http.MethodGet, p); w.Code != http.StatusBadRequest {
			t.Errorf("%q: status = %d, want 400", p, w.Code)
		}
	}
	// reserved and invalid site names never reach the bucket
	for _, p := range []string{"/_/", "/_foo/", "/_/nothing", "/.git/", "/-x/"} {
		if w := do(s, http.MethodGet, p); w.Code != http.StatusNotFound {
			t.Errorf("%q: status = %d, want 404", p, w.Code)
		}
	}
	// the server never serves the bucket's own bookkeeping
	for _, p := range []string{"/docs/site.json", "/docs/deploys/" + deploy + "/index.html", "/sites/docs/site.json"} {
		if w := do(s, http.MethodGet, p); w.Code != http.StatusNotFound {
			t.Errorf("%q: status = %d, want 404", p, w.Code)
		}
	}
}

func TestMethods(t *testing.T) {
	s := newServer(fixture(t))
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		w := do(s, m, "/docs/")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: status = %d Allow = %q", m, w.Code, w.Header().Get("Allow"))
		}
	}
	w := do(s, http.MethodHead, "/docs/about")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "10" {
		t.Errorf("HEAD: status = %d body = %d bytes Content-Length = %q",
			w.Code, w.Body.Len(), w.Header().Get("Content-Length"))
	}
}

func TestHeaders(t *testing.T) {
	s := newServer(fixture(t))
	tests := []struct {
		path, ctype, cache string
	}{
		{"/docs/", "text/html; charset=utf-8", "private, no-cache"},
		{"/docs/assets/app.0123abcd.min.js", "text/javascript; charset=utf-8", "private, max-age=31536000, immutable"},
		{"/docs/assets/style.css", "text/css; charset=utf-8", "private, max-age=300"},
		{"/docs/data/report.json", "application/json", "private, max-age=300"},
		{"/docs/fonts/body.woff2", "font/woff2", "private, max-age=300"},
	}
	for _, tt := range tests {
		w := do(s, http.MethodGet, tt.path)
		h := w.Header()
		if h.Get("Content-Type") != tt.ctype || h.Get("Cache-Control") != tt.cache {
			t.Errorf("%s: Content-Type %q Cache-Control %q, want %q %q",
				tt.path, h.Get("Content-Type"), h.Get("Cache-Control"), tt.ctype, tt.cache)
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") == "" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors") {
			t.Errorf("%s: missing security headers: %v", tt.path, h)
		}
	}
	// the site's 404 page is served with status 404 and never cached
	w := do(s, http.MethodGet, "/docs/nope")
	if w.Code != 404 || w.Header().Get("Cache-Control") != "private, no-cache" || w.Header().Get("ETag") != "" {
		t.Errorf("404: status %d headers %v", w.Code, w.Header())
	}
}

func TestConditional(t *testing.T) {
	s := newServer(fixture(t))
	w := do(s, http.MethodGet, "/docs/about")
	etag, mod := w.Header().Get("ETag"), w.Header().Get("Last-Modified")
	if etag == "" || mod == "" {
		t.Fatalf("no validators: %v", w.Header())
	}
	for _, hdr := range [][]string{
		{"If-None-Match", etag},
		{"If-None-Match", `"other", ` + etag},
		{"If-None-Match", "W/" + etag},
		{"If-None-Match", "*"},
		{"If-Modified-Since", mod},
	} {
		w := do(s, http.MethodGet, "/docs/about", hdr...)
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Errorf("%v: status = %d, want 304", hdr, w.Code)
		}
	}
	if w := do(s, http.MethodGet, "/docs/about", "If-None-Match", `"stale"`); w.Code != 200 {
		t.Errorf("stale ETag: status = %d, want 200", w.Code)
	}
	// If-None-Match wins over If-Modified-Since
	if w := do(s, http.MethodGet, "/docs/about", "If-None-Match", `"stale"`, "If-Modified-Since", mod); w.Code != 200 {
		t.Errorf("stale ETag + fresh date: status = %d, want 200", w.Code)
	}
}

func TestProbes(t *testing.T) {
	for mode, s := range modes(t, fixture(t)) {
		for _, p := range []string{"/_/healthz", "/_/readyz"} {
			if w := do(s, http.MethodGet, p, "Sec-Fetch-Mode", "no-cors"); w.Code != 200 {
				t.Errorf("%s %s: status = %d", mode, p, w.Code)
			}
		}
	}
	// without an Authenticator the auth endpoints do not exist
	s := newServer(fixture(t))
	for _, p := range []string{auth.LoginPath + "?return=/", auth.CallbackPath, auth.LogoutPath} {
		if w := do(s, http.MethodGet, p); w.Code != 404 {
			t.Errorf("%s without auth: status = %d", p, w.Code)
		}
	}
}

func TestAuthModes(t *testing.T) {
	b := fixture(t)
	const signIn = `<a class="tldr-top__out" href="/_/auth/login?return=%2F">Sign in</a>`

	// optional: anyone reads, and the index offers a sign-in back to it
	opt := authServer(t, b, true)
	w := do(opt, http.MethodGet, "/")
	if w.Code != 200 || !strings.Contains(w.Body.String(), signIn) {
		t.Errorf("optional index: %d, Sign in link present: %v", w.Code, strings.Contains(w.Body.String(), signIn))
	}
	if strings.Contains(w.Body.String(), "Sign out") {
		t.Error("optional index offers an anonymous reader a sign-out")
	}
	w = do(opt, http.MethodGet, "/nosuchsite/")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "return=%2Fnosuchsite%2F") {
		t.Errorf("optional 404: %d, want a sign-in back to the page", w.Code)
	}
	for _, p := range []string{"/docs/", "/_/sites.json", "/_/sites/docs/deploys.json"} {
		if w := do(opt, http.MethodGet, p, "Sec-Fetch-Mode", "cors"); w.Code != 200 {
			t.Errorf("optional %s: status = %d, want an anonymous 200", p, w.Code)
		}
	}
	if w := do(opt, http.MethodGet, "/docs/"); w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("optional site page: Cache-Control %q", w.Header().Get("Cache-Control"))
	}

	// none: anyone reads, and there is nothing to sign in or out of
	w = do(newServer(b), http.MethodGet, "/")
	if w.Code != 200 || strings.Contains(w.Body.String(), "Sign in") || strings.Contains(w.Body.String(), "Sign out") {
		t.Errorf("none index: %d, with a sign-in or sign-out link", w.Code)
	}

	// required: nothing without a session, and a fetch gets a bare 401
	req := authServer(t, b, false)
	for _, p := range []string{"/", "/docs/", "/_/sites.json"} {
		if w := do(req, http.MethodGet, p, "Sec-Fetch-Mode", "cors"); w.Code != http.StatusUnauthorized {
			t.Errorf("required %s fetch: status = %d, want 401", p, w.Code)
		}
	}
}

func TestIndex(t *testing.T) {
	b := fixture(t)
	pointAt(t, b, "alpha", deploy, "Alpha <script>")
	put(t, b, site.DeployPrefix("alpha", deploy)+"index.html", "alpha")
	s := newServer(b)

	w := do(s, http.MethodGet, "/")
	body := w.Body.String()
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("index: status %d type %q", w.Code, w.Header().Get("Content-Type"))
	}
	for _, want := range []string{
		`href="/docs/"`, `href="/alpha/"`, "Docs docs", "Alpha &lt;script&gt;", "2 sites", "2 Jan 2026",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if strings.Contains(body, "orphan") {
		t.Error("index lists a site with no site.json")
	}
	if strings.Index(body, "/alpha/") > strings.Index(body, "/docs/") {
		t.Error("index is not sorted by title")
	}

	w = do(s, http.MethodGet, "/_/sites.json")
	var got struct{ Sites []Listing }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	docs := got.Sites[len(got.Sites)-1]
	if len(got.Sites) != 2 || docs.Name != "docs" || docs.Path != "/docs/" || docs.Title != "Docs" {
		t.Errorf("sites.json = %+v", got.Sites)
	}

	empty := newServer(memblob.OpenBucket(nil))
	w = do(empty, http.MethodGet, "/")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Nothing is published yet") {
		t.Errorf("empty index: %d %q", w.Code, w.Body.String())
	}
}

func TestPointerTTL(t *testing.T) {
	b := fixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := New(Options{Bucket: b, PointerTTL: 30 * time.Second, Now: clock})
	if w := do(s, http.MethodGet, "/docs/"); !strings.Contains(w.Body.String(), "root index") {
		t.Fatal("first read")
	}
	next := "20260102000000-def5678"
	put(t, b, site.DeployPrefix("docs", next)+"index.html", "new deploy")
	pointAt(t, b, "docs", next, "Docs")
	if w := do(s, http.MethodGet, "/docs/"); !strings.Contains(w.Body.String(), "root index") {
		t.Error("pointer re-read before the TTL")
	}
	mu.Lock()
	now = now.Add(31 * time.Second)
	mu.Unlock()
	if w := do(s, http.MethodGet, "/docs/"); !strings.Contains(w.Body.String(), "new deploy") {
		t.Error("pointer not re-read after the TTL")
	}
}

// TestPublishThenServe publishes a site twice through the real publish path
// and checks a reader only ever sees one whole deploy: the first publish's
// tree until the second's pointer lands, then the second's.
func TestPublishThenServe(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	s := New(Options{Bucket: b, PointerTTL: time.Nanosecond})

	write := func(dir string, files map[string]string) {
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	v1 := t.TempDir()
	write(v1, map[string]string{"index.html": "v1 home", "page/index.html": "v1 page", "gone.html": "v1 only"})
	t0 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	opts := publish.Options{Bucket: b, Site: "proj", Dir: v1, Commit: "1111111aaaa", Now: func() time.Time { return t0 }}
	if _, err := publish.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if w := do(s, http.MethodGet, "/proj/page/"); w.Body.String() != "v1 page" {
		t.Fatalf("v1 page = %q", w.Body.String())
	}

	// Stage the second deploy's files without its pointer - a publish caught
	// mid-upload. Readers still see v1, whole.
	v2 := site.DeployPrefix("proj", "20260301120100-2222222")
	put(t, b, v2+"index.html", "v2 home")
	put(t, b, v2+"page/index.html", "v2 page")
	for path, want := range map[string]string{"/proj/": "v1 home", "/proj/page/": "v1 page", "/proj/gone": "v1 only"} {
		if w := do(s, http.MethodGet, path); w.Body.String() != want {
			t.Errorf("mid-publish %s = %q, want %q", path, w.Body.String(), want)
		}
	}

	dir2 := t.TempDir()
	write(dir2, map[string]string{"index.html": "v2 home", "page/index.html": "v2 page"})
	t1 := t0.Add(time.Minute)
	opts = publish.Options{Bucket: b, Site: "proj", Dir: dir2, Commit: "2222222", Now: func() time.Time { return t1 }}
	if _, err := publish.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/proj/": 200, "/proj/page/": 200, "/proj/gone": 404} {
		if w := do(s, http.MethodGet, path); w.Code != want {
			t.Errorf("after publish %s: status %d, want %d", path, w.Code, want)
		}
	}
	if w := do(s, http.MethodGet, "/proj/"); w.Body.String() != "v2 home" {
		t.Errorf("after publish / = %q", w.Body.String())
	}
}

func TestNotFoundPages(t *testing.T) {
	b := fixture(t)
	// "plain" has no 404.html of its own, so the server draws one.
	pointAt(t, b, "plain", deploy, "Plain")
	put(t, b, site.DeployPrefix("plain", deploy)+"index.html", "plain")
	s := newServer(b)

	for _, tt := range []struct{ path, want, not string }{
		// a near miss names the site it probably meant
		{"/doc/", `Did you mean <a href="/docs/">docs</a>? The documentation index lists all 2 published sites.`, "%!"},
		{"/plian/", `Did you mean <a href="/plain/">plain</a>?`, ""},
		// nothing close: no suggestion
		{"/zzzzzzzz/", "No site is called zzzzzzzz", "Did you mean"},
		// a missing page in a site without its own 404.html
		{"/plain/no/such/page", "Nothing is published at this path in Plain’s live deploy", ""},
	} {
		w := do(s, http.MethodGet, tt.path)
		body := w.Body.String()
		if w.Code != 404 || !strings.Contains(body, tt.want) {
			t.Errorf("%s: %d, want 404 containing %q", tt.path, w.Code, tt.want)
		}
		if tt.not != "" && strings.Contains(body, tt.not) {
			t.Errorf("%s: contains %q", tt.path, tt.not)
		}
	}
	// the part of the path that failed is the one underlined
	w := do(s, http.MethodGet, "/plain/no/such")
	if !strings.Contains(w.Body.String(), `plain/<wbr><span class="tldr-notice__miss">no/<wbr>such</span>`) {
		t.Errorf("miss not marked: %q", w.Body.String())
	}
}

func TestNearest(t *testing.T) {
	sites := []Listing{
		{Name: "patchy", Path: "/patchy/"}, {Name: "auto-dj", Path: "/auto-dj/"}, {Name: "tldr", Path: "/tldr/"},
	}
	for name, want := range map[string]string{
		"pachy": "patchy", "patchyy": "patchy", "pat": "patchy", "autodj": "auto-dj", "tldr2": "tldr",
		"helm": "", "x": "", "documentation": "",
	} {
		got := ""
		if l := nearest(name, sites); l != nil {
			got = l.Name
		}
		if got != want {
			t.Errorf("nearest(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDeploysJSON(t *testing.T) {
	b := fixture(t)
	// newest first: a failed upload newer than live, live, then five older
	ids := []string{
		"20260108000000-ffff000", deploy,
		"20251231000000-aaa0005", "20251230000000-aaa0004", "20251229000000-aaa0003",
		"20251228000000-aaa0002", "20251227000000-aaa0001",
	}
	for _, id := range ids {
		put(t, b, site.DeployPrefix("docs", id)+"index.html", id)
	}
	s := New(Options{Bucket: b, BucketURL: "gs://bucket?ignored=1", CleanupKeep: 3, PointerTTL: time.Minute})

	w := do(s, http.MethodGet, "/_/sites/docs/deploys.json")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("deploys.json: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	var got deployList
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	states := make([]string, 0, len(got.Deploys))
	for _, d := range got.Deploys {
		states = append(states, d.State)
	}
	// cleanup keeps live + 3 others, and the failed upload counts as one
	want := "partial live kept kept gone gone gone"
	if strings.Join(states, " ") != want {
		t.Errorf("states = %v, want %s", states, want)
	}
	if got.Live != deploy || got.Pointer.Title != "Docs" || got.Keep != 3 {
		t.Errorf("deploys.json = %+v", got)
	}
	key := "gs://bucket/sites/docs/site.json"
	if got.PointerKey != key || !strings.Contains(got.Rollback, "gcloud storage cp site.json "+key) {
		t.Errorf("pointer key %q, rollback %q", got.PointerKey, got.Rollback)
	}

	for path, status := range map[string]int{
		"/_/sites/nosuchsite/deploys.json": 404,
		"/_/sites/Bad/deploys.json":        404,
	} {
		if w := do(s, http.MethodGet, path); w.Code != status {
			t.Errorf("%s: %d, want %d", path, w.Code, status)
		}
	}

	// an unknown --cleanup-keep predicts nothing
	s = New(Options{Bucket: b, CleanupKeep: -1, PointerTTL: time.Minute})
	w = do(s, http.MethodGet, "/_/sites/docs/deploys.json")
	got = deployList{}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if d := got.Deploys[len(got.Deploys)-1]; d.State != "older" || !d.Rollback || got.Rollback != "" {
		t.Errorf("unknown keep: %+v, rollback %q", d, got.Rollback)
	}
}

func TestBucketName(t *testing.T) {
	for in, want := range map[string]string{
		"gs://b":                     "gs://b",
		"s3://b?region=eu-west-2":    "s3://b",
		"file:///tmp/x?create_dir=1": "file:///tmp/x",
		"":                           "",
	} {
		if got := bucketName(in); got != want {
			t.Errorf("bucketName(%q) = %q, want %q", in, got, want)
		}
	}
}
