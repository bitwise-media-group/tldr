// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package ui

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
)

// StaleAfter is how long a site can go without a publish before the
// directory marks it stale, in amber.
const StaleAfter = 90 * 24 * time.Hour

// recentCount is how many sites the "Recently published" line names.
const recentCount = 5

// Site is one row of the directory.
type Site struct {
	Name        string
	Title       string
	Description string
	RepoURL     string
	Path        string
	// Deploy is the live deploy id, <yyyymmddhhmmss>-<commit>.
	Deploy  string
	Updated time.Time
}

// Index is the directory at /.
type Index struct {
	Chrome
	// Sites, sorted by title.
	Sites []Site
	Now   time.Time
}

type indexPage struct {
	head
	Chrome
	JS     template.JS
	Count  int
	Stale  int
	Recent []row
	Groups []group
}

type group struct {
	Key  string
	Rows []row
}

// row is a Site with what the template shows of its times.
type row struct {
	Site
	Commit string
	Stale  bool
	ISO    string
	Date   string
	Time   string
	Ago    string
	// Unix is the publish time in milliseconds, for the script's ordering.
	Unix int64
	// Search is what the address search matches against.
	Search string
}

// RenderIndex writes the directory.
func RenderIndex(w http.ResponseWriter, r *http.Request, ix Index) {
	now := ix.Now
	if now.IsZero() {
		now = time.Now()
	}
	p := indexPage{head: newHead("Documentation"), Chrome: ix.Chrome, JS: indexJS, Count: len(ix.Sites)}
	rows := make([]row, len(ix.Sites))
	for i, s := range ix.Sites {
		rows[i] = newRow(s, now)
		if rows[i].Stale {
			p.Stale++
		}
	}
	// A to Z under each title's first letter; the script regroups by time.
	for _, rw := range rows {
		k := letter(rw.Title)
		if n := len(p.Groups); n == 0 || p.Groups[n-1].Key != k {
			p.Groups = append(p.Groups, group{Key: k})
		}
		g := &p.Groups[len(p.Groups)-1]
		g.Rows = append(g.Rows, rw)
	}
	recent := append([]row(nil), rows...)
	sortByUpdated(recent)
	if len(recent) > recentCount {
		recent = recent[:recentCount]
	}
	p.Recent = recent
	// At 1000 sites the page is 1.8 MB of HTML and gzip makes it 60 KiB.
	write(w, r, "index.html.tmpl", http.StatusOK, "private, no-cache", true, p)
}

func newRow(s Site, now time.Time) row {
	u := s.Updated.UTC()
	_, commit, _ := strings.Cut(s.Deploy, "-")
	return row{
		Site:   s,
		Commit: commit,
		Stale:  now.Sub(u) > StaleAfter,
		ISO:    u.Format(time.RFC3339),
		Date:   u.Format("2 Jan 2006"),
		Time:   u.Format("15:04 UTC"),
		Ago:    Ago(now, u),
		Unix:   u.UnixMilli(),
		Search: strings.ToLower(s.Name + " " + s.Title + " " + s.Description),
	}
}

// letter is the directory key a title files under: its first letter, or #.
func letter(title string) string {
	if title != "" {
		if c := rune(title[0]); c < unicode.MaxASCII && unicode.IsLetter(c) {
			return string(unicode.ToUpper(c))
		}
	}
	return "#"
}

func sortByUpdated(rows []row) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Unix > rows[j].Unix })
}

// Ago says how long before now t was, in the directory's words: "12 min
// ago", "3 hours ago", "yesterday", "5 days ago", "3 weeks ago", "4 months
// ago".
func Ago(now, t time.Time) string {
	s := now.Sub(t).Seconds()
	if s < 60 {
		return "just now"
	}
	m := math.Round(s / 60)
	if m < 60 {
		return fmt.Sprintf("%d min ago", int(m))
	}
	h := math.Round(m / 60)
	if h < 24 {
		return plural(int(h), "hour") + " ago"
	}
	d := math.Round(h / 24)
	switch {
	case d == 1:
		return "yesterday"
	case d < 14:
		return plural(int(d), "day") + " ago"
	case d < 60:
		return plural(int(math.Round(d/7)), "week") + " ago"
	default:
		return plural(int(math.Round(d/30)), "month") + " ago"
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
