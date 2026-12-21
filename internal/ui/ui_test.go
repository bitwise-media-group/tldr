// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package ui

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTextfEscapes(t *testing.T) {
	got := Textf("Did you mean %s? %s, all %d", Link("/a/", "<a>"), "<script>", 8)
	want := template.HTML(`Did you mean <a href="/a/">&lt;a&gt;</a>? &lt;script&gt;, all 8`)
	if got != want {
		t.Errorf("Textf = %q, want %q", got, want)
	}
}

func TestSlashes(t *testing.T) {
	if got := Slashes("a<b/c/"); got != "a&lt;b/<wbr>c/<wbr>" {
		t.Errorf("Slashes = %q", got)
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		20 * time.Second:     "just now",
		12 * time.Minute:     "12 min ago",
		3 * time.Hour:        "3 hours ago",
		time.Hour:            "1 hour ago",
		30 * time.Hour:       "yesterday",
		5 * 24 * time.Hour:   "5 days ago",
		21 * 24 * time.Hour:  "3 weeks ago",
		120 * 24 * time.Hour: "4 months ago",
	} {
		if got := Ago(now, now.Add(-d)); got != want {
			t.Errorf("Ago(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestRenderIndex(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	w := httptest.NewRecorder()
	RenderIndex(w, httptest.NewRequest(http.MethodGet, "/", nil), Index{
		Host: "docs.example.com", SignedIn: true, Email: "a@example.com", Bucket: "gs://b",
		Now: now,
		Sites: []Site{
			{
				Name: "auto-dj", Title: "auto-dj", Path: "/auto-dj/", Deploy: "20261215090000-1a2b3c4",
				Updated: now.Add(-time.Hour),
			},
			{
				Name: "old", Title: "Old", Path: "/old/", Deploy: "20250101000000-0000000",
				Updated: now.Add(-200 * 24 * time.Hour),
			},
		},
	})
	body := w.Body.String()
	for _, want := range []string{
		"docs.example.com/", "a@example.com", "<code>gs://b</code>", "Stale (1)",
		`<span class="tldr-live__sha">1a2b3c4</span>`, "1 hour ago", "Last published 29 May 2026",
		`<h2 class="tldr-group__key">A</h2>`, `<h2 class="tldr-group__key">O</h2>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
}

func TestSignInLink(t *testing.T) {
	const link = `<a class="tldr-top__out" href="/_/auth/login?return=%2Fdocs%2F">Sign in</a>`
	render := func(c Chrome) string {
		w := httptest.NewRecorder()
		RenderNotice(w, httptest.NewRequest(http.MethodGet, "/docs/x", nil), Notice{
			Chrome: c, Status: http.StatusNotFound, Title: "Not found",
		})
		return w.Body.String()
	}
	anon := render(Chrome{Host: "docs.example.com", SignIn: "/_/auth/login?return=%2Fdocs%2F", Reader: true})
	if !strings.Contains(anon, link) || strings.Contains(anon, "Sign out") {
		t.Errorf("anonymous reader: want the Sign in link alone, got\n%s", anon)
	}
	// a signed-in reader is offered a sign-out, never both
	in := render(Chrome{Host: "docs.example.com", SignedIn: true, Email: "a@example.com", SignIn: "/_/auth/login"})
	if strings.Contains(in, "Sign in") || !strings.Contains(in, "Sign out") {
		t.Error("signed-in reader: want Sign out alone")
	}
	if none := render(Chrome{Host: "docs.example.com"}); strings.Contains(none, "Sign in") ||
		strings.Contains(none, "Sign out") {
		t.Error("no sign-in: want neither link")
	}
}
