// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package ui

// Fuzzing the strings tldr's pages show that it doesn't control: a site's
// title, description and repository URL (site.json, written by whoever can
// publish), the Host header, the email the identity provider returns, and
// the path a reader asked for (which the Sign in link carries back). Whatever they hold, a page must keep the
// structure its template gives it (no injected element or attribute) and no
// link may run script.
//
//	make fuzz FUZZ=FuzzRenderIndex FUZZ_PKG=./internal/ui FUZZTIME=1m

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

var xssSeeds = []string{
	"", "Docs", "<script>alert(1)</script>", `"><img src=x onerror=alert(1)>`, "javascript:alert(1)",
	" JaVaScRiPt:alert(1)", "\tjavascript:alert(1)", "data:text/html,<script>alert(1)</script>",
	"https://github.com/o/r", "</textarea><svg/onload=alert(1)>", "{{.}}", "&lt;b&gt;", "'-alert(1)-'",
	"<!--", "]]>", "\x00", " ", "<wbr>", "vbscript:msgbox(1)",
}

// shape is a document's element structure: each tag and its attribute
// names, in order. Text and attribute values are left out: they are what
// the inputs may change.
func shape(t *testing.T, doc []byte) ([]string, []string) {
	t.Helper()
	var tags, hrefs []string
	z := html.NewTokenizer(bytes.NewReader(doc))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return tags, hrefs
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			tok := z.Token()
			var attrs []string
			for _, a := range tok.Attr {
				attrs = append(attrs, a.Key)
				if a.Key == "href" || a.Key == "src" || a.Key == "action" || a.Key == "formaction" {
					hrefs = append(hrefs, a.Val)
				}
			}
			tags = append(tags, fmt.Sprintf("%v %s %v", tok.Type, tok.Data, attrs))
		}
	}
}

// scriptable reports whether a URL would run script when followed (callers
// skip the template's own links, such as its data: favicon), read
// the way a browser does: leading whitespace and control bytes, and tabs or
// newlines anywhere, are dropped before the scheme.
func scriptable(u string) bool {
	u = strings.TrimLeftFunc(u, func(r rune) bool { return r <= ' ' })
	u = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, u)
	u = strings.ToLower(u)
	return strings.HasPrefix(u, "javascript:") || strings.HasPrefix(u, "vbscript:") || strings.HasPrefix(u, "data:")
}

// benign is v with its content replaced, keeping whether it is empty (the
// templates branch on that).
func benign(v string) string {
	if v == "" {
		return ""
	}
	return "x"
}

// chrome is a fuzzed page's header: signed in as email, or, with a signIn
// link, an anonymous reader offered one.
func chrome(host, email, signIn string) Chrome {
	return Chrome{Host: host, SignedIn: signIn == "", Email: email, SignIn: signIn, Bucket: "gs://b", Reader: true}
}

func renderIndex(title, desc, repo, host, email, signIn string) []byte {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	RenderIndex(w, r, Index{
		Chrome: chrome(host, email, signIn),
		Sites: []Site{{Name: "docs", Title: title, Description: desc, RepoURL: repo, Path: "/docs/",
			Deploy: "20260101000000-abc1234", Updated: now.Add(-time.Hour)}},
		Now: now,
	})
	return w.Body.Bytes()
}

func FuzzRenderIndex(f *testing.F) {
	for i, s := range xssSeeds {
		f.Add(s, xssSeeds[(i+1)%len(xssSeeds)], xssSeeds[(i+4)%len(xssSeeds)], "docs.example.com", "u@example.com",
			xssSeeds[(i+5)%len(xssSeeds)])
	}
	f.Fuzz(func(t *testing.T, title, desc, repo, host, email, signIn string) {
		got := renderIndex(title, desc, repo, host, email, signIn)
		gotTags, hrefs := shape(t, got)
		// An empty title files under "#" rather than a letter: same shape.
		wantTags, fixed := shape(t, renderIndex(benign(title), benign(desc), benign(repo), benign(host), benign(email),
			benign(signIn)))
		if !slices.Equal(gotTags, wantTags) {
			t.Fatalf("title %q desc %q repo %q host %q email %q sign-in %q changed the page's structure:\n%s",
				title, desc, repo, host, email, signIn, diff(gotTags, wantTags))
		}
		for _, h := range hrefs {
			if scriptable(h) && !slices.Contains(fixed, h) {
				t.Fatalf("repo %q or sign-in %q rendered a scriptable link %q", repo, signIn, h)
			}
		}
	})
}

func renderNotice(path, miss, arg, host, email, signIn string) []byte {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	RenderNotice(w, r, Notice{
		Chrome: chrome(host, email, signIn),
		Status: http.StatusNotFound, Path: path, Miss: miss, Title: "No site is called " + arg,
		Message: Textf("Did you mean %s? %s", Link("/"+arg+"/", arg), arg),
		Detail:  Textf("Signed in as %s.", Code(email)),
		Actions: []Action{{Text: "Open " + arg, Href: "/" + arg + "/", Primary: true}},
	})
	return w.Body.Bytes()
}

func FuzzRenderNotice(f *testing.F) {
	for i, s := range xssSeeds {
		f.Add(s+"/a/", xssSeeds[(i+2)%len(xssSeeds)], s, "docs.example.com", xssSeeds[(i+3)%len(xssSeeds)],
			xssSeeds[(i+6)%len(xssSeeds)])
	}
	f.Fuzz(func(t *testing.T, path, miss, arg, host, email, signIn string) {
		got := renderNotice(path, miss, arg, host, email, signIn)
		gotTags, hrefs := shape(t, got)
		// Slashes adds a <wbr> per slash: the benign path keeps them.
		keep := func(v string) string {
			return strings.Map(func(r rune) rune {
				if r == '/' {
					return r
				}
				return 'x'
			}, v)
		}
		wantTags, fixed := shape(t, renderNotice(keep(path), keep(miss), benign(arg), benign(host), benign(email),
			benign(signIn)))
		if !slices.Equal(gotTags, wantTags) {
			t.Fatalf("path %q miss %q arg %q host %q email %q sign-in %q changed the page's structure:\n%s",
				path, miss, arg, host, email, signIn, diff(gotTags, wantTags))
		}
		for _, h := range hrefs {
			if scriptable(h) && !slices.Contains(fixed, h) {
				t.Fatalf("arg %q or sign-in %q rendered a scriptable link %q", arg, signIn, h)
			}
		}
	})
}

func FuzzSlashes(f *testing.F) {
	for _, s := range xssSeeds {
		f.Add(s + "/a//b/")
	}
	f.Fuzz(func(t *testing.T, p string) {
		got := string(Slashes(p))
		if strings.ReplaceAll(got, "/<wbr>", "/") != stdhtml.EscapeString(p) {
			t.Fatalf("Slashes(%q) = %q: not the escaped path with <wbr> after each slash", p, got)
		}
	})
}

// diff shows the first place two shapes part.
func diff(got, want []string) string {
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			return fmt.Sprintf("at tag %d: got %s, want %s", i, got[i], want[i])
		}
	}
	return fmt.Sprintf("got %d tags, want %d", len(got), len(want))
}
