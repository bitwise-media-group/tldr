// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/bitwise-media-group/tldr/internal/auth"
	"github.com/bitwise-media-group/tldr/internal/site"
	"github.com/bitwise-media-group/tldr/internal/ui"
)

// chrome is what a page's header and footer show for r. A reader with no
// session is offered a sign-in that comes back to this page; that happens only
// with --auth=optional, since under Require every page has a session.
func (s *Server) chrome(r *http.Request) ui.Chrome {
	c := ui.Chrome{Host: r.Host, Bucket: s.bucketName, Reader: true}
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		c.SignedIn = true
		c.Email = sess.Email
	} else if s.auth != nil {
		c.SignIn = auth.LoginURL(r.URL.RequestURI())
	}
	return c
}

func (s *Server) renderIndex(w http.ResponseWriter, r *http.Request, sites []Listing) {
	rows := make([]ui.Site, len(sites))
	for i, l := range sites {
		rows[i] = ui.Site{
			Name: l.Name, Title: l.Title, Description: l.Description, RepoURL: l.RepoURL,
			Path: l.Path, Deploy: l.Deploy, Updated: l.Updated,
		}
	}
	ui.RenderIndex(w, r, ui.Index{Chrome: s.chrome(r), Sites: rows, Now: s.now()})
}

var toIndex = ui.Action{Text: "Documentation index", Href: "/"}

const noCache = "private, no-cache"

// renderNoPage is the 404 for a path inside a site that has no 404.html of
// its own: the site resolved, the rest of the path did not.
func (s *Server) renderNoPage(w http.ResponseWriter, r *http.Request, name string, meta *site.Meta) {
	rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"), name+"/")
	ui.RenderNotice(w, r, ui.Notice{
		Chrome: s.chrome(r), Status: http.StatusNotFound, CacheControl: noCache,
		Path: name + "/", Miss: rest,
		Title: "Not found",
		Message: ui.Textf("Nothing is published at this path in %s’s live deploy. "+
			"The page may have moved when the site was last published, %s.",
			meta.Title, ui.Ago(s.now(), meta.Updated)),
		Actions: []ui.Action{{Text: "Open " + meta.Title, Href: "/" + name + "/", Primary: true}, toIndex},
	})
}

// renderNoSite is the 404 for a path whose first segment is not a published
// site, with the nearest site's name when one is close.
func (s *Server) renderNoSite(w http.ResponseWriter, r *http.Request, name string) {
	n := ui.Notice{
		Chrome: s.chrome(r), Status: http.StatusNotFound, CacheControl: noCache,
		Miss:  strings.TrimPrefix(r.URL.Path, "/"),
		Title: "Not found",
		Message: ui.Textf("Nothing is published here. The %s lists every published site.",
			ui.Link("/", "documentation index")),
		Actions: []ui.Action{{Text: "Documentation index", Href: "/", Primary: true}},
	}
	if site.ValidName(name) == nil {
		if sites, err := s.cache.list(r.Context()); err == nil {
			n.Miss = name + "/"
			n.Title = "No site is called " + name
			n.Message = ui.Textf("The %s lists all %d published sites.", ui.Link("/", "documentation index"), len(sites))
			if near := nearest(name, sites); near != nil {
				n.Message = ui.Textf("Did you mean %s? The documentation index lists all %d published sites.",
					ui.Link(near.Path, near.Name), len(sites))
				n.Actions = []ui.Action{{Text: "Open " + near.Name, Href: near.Path, Primary: true}, toIndex}
			}
		}
	}
	ui.RenderNotice(w, r, n)
}

// renderUnavailable is the page for a navigation the bucket failed: a reader
// sees why, an operator where to look.
func (s *Server) renderUnavailable(w http.ResponseWriter, r *http.Request, status int) {
	ui.RenderNotice(w, r, ui.Notice{
		Chrome: s.chrome(r), Status: status,
		Path:  strings.TrimPrefix(r.URL.Path, "/"),
		Title: "Documentation is unavailable",
		Message: ui.Textf("The server couldn’t read this page from the bucket that holds every site. " +
			"Nothing has been unpublished: pages come back as soon as the bucket answers."),
		Detail: ui.Textf("Operators: %s reports whether the bucket is reachable, and the server log has the error.",
			ui.Code(readyzPath)),
		Actions: []ui.Action{{Text: "Reload", Href: r.URL.RequestURI(), Primary: true}},
	})
}

// nearest is the published site whose name is closest to name: one that
// starts with it, or one within a couple of edits. Nil when none is close.
func nearest(name string, sites []Listing) *Listing {
	var best *Listing
	bestD := 3
	if len(name) <= 4 {
		bestD = 2
	}
	for i := range sites {
		l := &sites[i]
		d := distance(name, l.Name)
		if len(name) >= 3 && strings.HasPrefix(l.Name, name) {
			d = min(d, 1)
		}
		if d < bestD {
			best, bestD = l, d
		}
	}
	return best
}

// distance is the Levenshtein distance between a and b (site names are
// ASCII).
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// bucketName is how pages name the bucket: its URL without the query (an S3
// region, a local directory's options).
func bucketName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimSuffix(u.String(), "/")
}
