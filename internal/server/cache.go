// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"gocloud.dev/blob"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// metaCache holds site pointers and the index for ttl, so a request costs no
// pointer read and a publish still shows up within ttl. Missing sites are
// cached too (negatively), so a stream of requests for a site that does not
// exist cannot turn into a stream of bucket reads.
type metaCache struct {
	bucket *blob.Bucket
	ttl    time.Duration
	now    func() time.Time

	mu    sync.Mutex
	sites map[string]metaEntry
	index *indexEntry
}

type metaEntry struct {
	meta    *site.Meta // nil: no such site
	fetched time.Time
}

type indexEntry struct {
	sites   []Listing
	fetched time.Time
}

// Listing is one site as the index (and /_/sites.json) shows it.
type Listing struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	RepoURL     string    `json:"repo_url,omitempty"`
	Updated     time.Time `json:"updated"`
	Path        string    `json:"path"`
	// Deploy is the live deploy id, <yyyymmddhhmmss>-<commit>.
	Deploy string `json:"deploy"`
}

func newMetaCache(b *blob.Bucket, ttl time.Duration, now func() time.Time) *metaCache {
	return &metaCache{bucket: b, ttl: ttl, now: now, sites: map[string]metaEntry{}}
}

// get returns a site's pointer, or nil for a site that does not exist.
func (c *metaCache) get(ctx context.Context, name string) (*site.Meta, error) {
	c.mu.Lock()
	e, ok := c.sites[name]
	c.mu.Unlock()
	if ok && c.now().Sub(e.fetched) < c.ttl {
		return e.meta, nil
	}
	m, err := site.ReadMeta(ctx, c.bucket, name)
	if err != nil && !errors.Is(err, site.ErrNoSite) {
		return nil, err
	}
	c.mu.Lock()
	c.sites[name] = metaEntry{meta: m, fetched: c.now()}
	c.mu.Unlock()
	return m, nil
}

// list returns every published site, sorted by title.
func (c *metaCache) list(ctx context.Context) ([]Listing, error) {
	c.mu.Lock()
	e := c.index
	c.mu.Unlock()
	if e != nil && c.now().Sub(e.fetched) < c.ttl {
		return e.sites, nil
	}
	names, err := site.ListSites(ctx, c.bucket)
	if err != nil {
		return nil, err
	}
	out := make([]Listing, 0, len(names))
	for _, n := range names {
		m, err := c.get(ctx, n)
		if err != nil {
			return nil, err
		}
		if m == nil {
			continue
		}
		out = append(out, Listing{
			Name: n, Title: m.Title, Description: m.Description, RepoURL: m.RepoURL,
			Updated: m.Updated, Path: "/" + n + "/", Deploy: m.Deploy,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	c.mu.Lock()
	c.index = &indexEntry{sites: out, fetched: c.now()}
	c.mu.Unlock()
	return out, nil
}
