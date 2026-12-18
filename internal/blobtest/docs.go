// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package blobtest

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"gocloud.dev/blob"
	"golang.org/x/sync/errgroup"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// Deploy is the deploy id every generated site is live at.
const Deploy = "20260101000000-abc1234"

// Docs describes a bucket of generated sites, each the shape a zensical
// (mkdocs-material) build has: directory-URL pages, fingerprinted CSS and
// JavaScript, an unfingerprinted image, a search index, a 404 page and a
// sitemap.
type Docs struct {
	// Sites is how many sites to publish (site-0000, site-0001, ...).
	Sites int
	// Pages is the page count of each site beside its home page.
	Pages int
	// PageBytes is each HTML page's size; other objects are 1 KiB.
	PageBytes int
}

// Paths a generated site serves, relative to /<site>/.
const (
	CSS         = "assets/stylesheets/main.0123abcd.min.css"
	JS          = "assets/javascripts/bundle.89abcdef.min.js"
	Image       = "assets/images/logo.png"
	SearchIndex = "search/search_index.json"
)

// Name is the i-th site's name.
func Name(i int) string { return fmt.Sprintf("site-%04d", i) }

// Page is the URL path of a site's j-th page, relative to /<site>/: "" is
// the home page.
func Page(j int) string {
	if j == 0 {
		return ""
	}
	return fmt.Sprintf("section-%d/page-%d/", j%5, j)
}

// Populate publishes d into b: every object of every site, then its
// site.json, as tldr publish would.
func (d Docs) Populate(ctx context.Context, b *blob.Bucket) error {
	if d.PageBytes <= 0 {
		d.PageBytes = 4 << 10
	}
	html := bytes.Repeat([]byte("<p>tldr</p>\n"), d.PageBytes/12+1)[:d.PageBytes]
	small := bytes.Repeat([]byte{'x'}, 1<<10)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(64)
	for i := range d.Sites {
		g.Go(func() error {
			name := Name(i)
			root := site.DeployPrefix(name, Deploy)
			put := func(key string, body []byte) error {
				return b.WriteAll(gctx, root+key, body, nil)
			}
			for j := 0; j <= d.Pages; j++ {
				if err := put(Page(j)+"index.html", html); err != nil {
					return err
				}
			}
			for _, k := range []string{CSS, JS, Image, SearchIndex, "sitemap.xml"} {
				if err := put(k, small); err != nil {
					return err
				}
			}
			if err := put("404.html", html); err != nil {
				return err
			}
			return site.WriteMeta(gctx, b, name, &site.Meta{
				Deploy: Deploy, Title: fmt.Sprintf("Project %04d", i),
				Description: "Generated documentation for benchmarks.",
				RepoURL:     "https://github.com/example/" + name,
				Updated:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			})
		})
	}
	return g.Wait()
}
