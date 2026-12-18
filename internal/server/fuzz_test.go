// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

// Fuzzing the request path, the input every reader controls. Seeds run with
// the unit tests; to explore:
//
//	make fuzz FUZZ=FuzzServe FUZZ_PKG=./internal/server FUZZTIME=1m

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// secret marks every object a request must never reach: beside the sites,
// in another deploy of the served site, and in a site with no pointer.
const secret = "TLDR-FUZZ-SECRET"

func FuzzServe(f *testing.F) {
	b := memblob.OpenBucket(nil)
	f.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	live := site.DeployPrefix("docs", deploy)
	for k, v := range map[string]string{
		live + "index.html":         "home",
		live + "guide/index.html":   "guide",
		live + "about.html":         "about",
		live + "assets/app.css":     "css",
		live + "with space/a.html":  "spaced",
		live + "404.html":           "site 404",
		"secret.txt":                secret,
		"sites/secret.txt":          secret,
		"sites/docs/secret.txt":     secret,
		"sites/docs/deploys/x.html": secret,
		site.DeployPrefix("docs", "20250101000000-old0000") + "index.html": secret,
		site.DeployPrefix("orphan", deploy) + "index.html":                 secret,
	} {
		// Past gzipMin, so the gzipped path serves them too.
		v = strings.Repeat(v+"\n", 2*gzipMin/(len(v)+1)+1)
		if err := b.WriteAll(ctx, k, []byte(v), nil); err != nil {
			f.Fatal(err)
		}
	}
	if err := site.WriteMeta(ctx, b, "docs", &site.Meta{Deploy: deploy, Title: "Docs"}); err != nil {
		f.Fatal(err)
	}
	s := New(Options{Bucket: b, PointerTTL: time.Hour, GzipCache: 1 << 20})

	for _, seed := range []struct{ path, query, inm string }{
		{"/", "", ""},
		{"/docs", "a=b", ""},
		{"/docs/", "", `"x"`},
		{"/docs/guide", "q=%2F%2Fevil.example", ""},
		{"/docs/about", "", "*"},
		{"/docs/../secret.txt", "", ""},
		{"/docs/%2e%2e/secret.txt", "", ""},
		{"/docs/..%2fsecret.txt", "", ""},
		{"/docs/guide/..", "", ""},
		{"/docs/\\..\\secret.txt", "", ""},
		{"/docs/x\x00y", "", ""},
		{"//evil.example/", "", ""},
		{"/docs//evil.example/", "", ""},
		{"/docs/with space/a", "", ""},
		{"/orphan/", "", ""},
		{"/_/sites/docs/deploys.json", "", ""},
		{"/_/sites/../deploys.json", "", ""},
		{"/_/sites.json", "", ""},
		{"/_/auth/callback", "code=x&state=y", ""},
		{"/docs/deploys/x", "", ""},
		{"/docs/" + strings.Repeat("a/", 200), "", ""},
	} {
		f.Add(seed.path, seed.query, seed.inm)
	}

	f.Fuzz(func(t *testing.T, path, query, inm string) {
		// The request a server sees after net/http has parsed one: an
		// arbitrary decoded path (percent-escapes can carry any byte), and a
		// raw query and header net/http would accept: it refuses control
		// bytes in the request target before any handler runs.
		if strings.ContainsFunc(query, func(c rune) bool { return c < 0x20 || c == 0x7f || c == ' ' }) {
			t.Skip()
		}
		r := httptest.NewRequest(http.MethodGet, "http://docs.example.com/", nil)
		r.URL = &url.URL{Path: path, RawQuery: query}
		r.RequestURI = r.URL.RequestURI()
		if inm != "" && !strings.ContainsAny(inm, "\r\n\x00") {
			r.Header.Set("If-None-Match", inm)
		}
		if len(path)%2 == 0 { // half the requests take gzip, as browsers do
			r.Header.Set("Accept-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Header().Get("Content-Encoding") == "gzip" && r.Method == http.MethodGet && w.Body.Len() > 0 {
			zr, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatalf("%q: gzip: %v", path, err)
			}
			p, err := io.ReadAll(zr)
			if err != nil {
				t.Fatalf("%q: gzip: %v", path, err)
			}
			body = string(p)
		}

		switch w.Code {
		case 200, 301, 304, 400, 404:
		default:
			t.Fatalf("%q?%q: status %d", path, query, w.Code)
		}
		if strings.Contains(body, secret) {
			t.Fatalf("%q?%q served an object outside the live deploy: %q", path, query, body)
		}
		if w.Code == http.StatusMovedPermanently {
			checkLocation(t, path, w.Header().Get("Location"))
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%q: security headers missing", path)
		}
	})
}

// checkLocation fails unless loc stays on the origin, as a browser would
// resolve it: a path, never //host, /\host or a scheme.
func checkLocation(t *testing.T, path, loc string) {
	t.Helper()
	// Browsers read a backslash as a slash in the path (/\\host is //host),
	// not in the query.
	locPath, _, _ := strings.Cut(loc, "?")
	if !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") || strings.Contains(locPath, "\\") {
		t.Fatalf("%q redirected off the origin: Location %q", path, loc)
	}
	// The prefix rules above decide the origin; Go's parser is stricter
	// than a browser's about the rest (a stray % in a query), so resolve
	// only what it parses.
	base, _ := url.Parse("https://docs.example.com/docs/")
	u, err := url.Parse(loc)
	if err != nil {
		return
	}
	if got := base.ResolveReference(u); got.Host != base.Host || got.Scheme != base.Scheme {
		t.Fatalf("%q: Location %q resolves to %s", path, loc, got)
	}
}
