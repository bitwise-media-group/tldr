// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package ui renders the pages tldr serves itself: the directory of sites at
// / and the notices (a 404, the sign-in pages, an outage). The server and the
// authenticator share it, so every page tldr draws has the same header,
// footer and stylesheet.
//
// Every page is one self-contained document: the stylesheet and scripts are
// inlined and nothing is fetched, so a page renders even while the bucket or
// the identity provider is down.
package ui

import (
	"bytes"
	"embed"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/bitwise-media-group/tldr/internal/version"
)

//go:embed assets
var assets embed.FS

var (
	css      = template.CSS(mustRead("assets/style.css"))
	themeJS  = template.JS(mustRead("assets/theme.js"))
	indexJS  = template.JS(mustRead("assets/index.js"))
	pageTmpl = template.Must(template.New("").Funcs(template.FuncMap{
		"slashes": Slashes,
	}).ParseFS(assets, "assets/*.tmpl"))
)

func mustRead(name string) string {
	b, err := assets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Chrome is what the header and footer show.
type Chrome struct {
	// Host is the origin's host, set before every path the page shows.
	Host string
	// SignedIn shows the account and the sign-out link.
	SignedIn bool
	// Email is the signed-in account, when the session carries one.
	Email string
	// SignIn is the href of a "Sign in" link, shown in place of the
	// sign-out link; empty hides it.
	SignIn string
	// Bucket is the bucket, as the footer and the rollback commands name it
	// (no query string); empty leaves it out.
	Bucket string
	// Reader is set on the pages the server renders for someone allowed to
	// read, who can also fetch /_/sites.json: the footer links to it. The
	// authenticator's own pages leave it unset.
	Reader bool
}

// head is what every page's <head> and footer need beyond the Chrome.
type head struct {
	PageTitle string
	CSS       template.CSS
	ThemeJS   template.JS
	Version   string
}

func newHead(title string) head {
	return head{PageTitle: title, CSS: css, ThemeJS: themeJS, Version: version.Version}
}

// Action is a button on a notice.
type Action struct {
	Text    string
	Href    string
	Primary bool
}

// Notice is a page that explains why there is nothing to show: a 404, a
// sign-in page, an outage. It leads with the path that was asked for, the
// part that failed (Miss) underlined.
type Notice struct {
	Chrome
	Status int
	// Path is the part of the requested path that resolved, and Miss the
	// rest, which did not. Both start after the host's "/".
	Path, Miss string
	Title      string
	// Message and Detail are HTML: build them with Textf, so only the format
	// is trusted.
	Message template.HTML
	Detail  template.HTML
	Actions []Action
	// CacheControl defaults to "no-store".
	CacheControl string
}

// Textf formats trusted HTML, escaping every argument that is not already
// template.HTML or a number.
func Textf(format string, args ...any) template.HTML {
	safe := make([]any, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case template.HTML:
			safe[i] = string(v)
		case int, int64, uint, uint64, float64:
			safe[i] = v // numbers keep their verbs (%d) and need no escaping
		default:
			safe[i] = html.EscapeString(fmt.Sprint(v))
		}
	}
	return template.HTML(fmt.Sprintf(format, safe...)) //nolint:gosec // every argument is escaped above
}

// Code sets s as code.
func Code(s string) template.HTML { return Textf("<code>%s</code>", s) }

// Link is a link to href.
func Link(href, text string) template.HTML {
	return Textf(`<a href="%s">%s</a>`, href, text)
}

// Slashes escapes a path and lets it wrap only after a slash, never inside a
// segment.
func Slashes(p string) template.HTML {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = html.EscapeString(s)
	}
	return template.HTML(strings.Join(parts, "/<wbr>")) //nolint:gosec // every part is escaped above
}

type noticePage struct {
	head
	Notice
}

// RenderNotice writes n with its status.
func RenderNotice(w http.ResponseWriter, r *http.Request, n Notice) {
	cc := n.CacheControl
	if cc == "" {
		cc = "no-store"
	}
	write(w, r, "notice.html.tmpl", n.Status, cc, false, noticePage{head: newHead(n.Title), Notice: n})
}

// write renders a page; compress sends it gzipped to clients that accept
// that.
func write(w http.ResponseWriter, r *http.Request, name string, status int, cacheControl string, compress bool,
	data any) {
	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", cacheControl)
	body := buf.Bytes()
	if compress && negotiate(w, r) {
		if r.Method == http.MethodHead {
			// The length is the compressed one, unknown without
			// compressing; a HEAD may leave it out.
			w.WriteHeader(status)
			return
		}
		body = gzipped(body)
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
