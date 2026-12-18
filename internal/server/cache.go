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

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"gocloud.dev/blob"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// indexReadParallel bounds the pointer reads one index refresh has in
// flight. Read one after another, 1000 pointers at a bucket's ~25 ms a read
// take 25 s, past any gateway's timeout; 32 at a time take under a second.
const indexReadParallel = 32

// metaCache holds site pointers and the index for ttl, so a request costs no
// pointer read and a publish still shows up within ttl. Missing sites are
// cached too (negatively), so a stream of requests for a site that does not
// exist cannot turn into a stream of bucket reads.
//
// A refresh is shared: the requests that find an entry expired at the same
// moment wait on one bucket read (one index rebuild) instead of each making
// their own, so the bucket sees one refresh per ttl per replica whatever the
// traffic.
type metaCache struct {
	bucket *blob.Bucket
	ttl    time.Duration
	now    func() time.Time
	flight singleflight.Group
	m      *metrics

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

func newMetaCache(b *blob.Bucket, ttl time.Duration, now func() time.Time, m *metrics) *metaCache {
	return &metaCache{bucket: b, ttl: ttl, now: now, m: m, sites: map[string]metaEntry{}}
}

var (
	kindPointer = attribute.String("kind", "pointer")
	kindIndex   = attribute.String("kind", "index")
	resultHit   = attribute.String("result", "hit")
	resultMiss  = attribute.String("result", "miss")
)

// get returns a site's pointer, or nil for a site that does not exist.
func (c *metaCache) get(ctx context.Context, name string) (*site.Meta, error) {
	if m, ok := c.fresh(name); ok {
		c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindPointer, resultHit))
		return m, nil
	}
	c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindPointer, resultMiss))
	v, err, _ := c.flight.Do("site/"+name, func() (any, error) {
		// A caller that queued behind the last refresh finds it fresh.
		if m, ok := c.fresh(name); ok {
			return m, nil
		}
		// Detached from the caller: the others sharing this read must not
		// fail because the first one's client went away.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		m, err := site.ReadMeta(rctx, c.bucket, name)
		if err != nil && !errors.Is(err, site.ErrNoSite) {
			return nil, err
		}
		c.mu.Lock()
		c.sites[name] = metaEntry{meta: m, fetched: c.now()}
		c.mu.Unlock()
		return m, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*site.Meta), nil
}

// fresh returns a cached pointer younger than ttl.
func (c *metaCache) fresh(name string) (*site.Meta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.sites[name]
	if ok && c.now().Sub(e.fetched) < c.ttl {
		return e.meta, true
	}
	return nil, false
}

// list returns every published site, sorted by title.
func (c *metaCache) list(ctx context.Context) ([]Listing, error) {
	if l, ok := c.freshIndex(); ok {
		c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindIndex, resultHit))
		return l, nil
	}
	c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindIndex, resultMiss))
	v, err, _ := c.flight.Do("index", func() (any, error) {
		if l, ok := c.freshIndex(); ok {
			return l, nil
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		start := time.Now()
		l, err := c.rebuild(rctx)
		c.m.refresh.Record(rctx, time.Since(start).Seconds(), metric.WithAttributes(outcome(err)))
		if err != nil {
			return nil, err
		}
		c.m.sites.Store(int64(len(l)))
		c.mu.Lock()
		c.index = &indexEntry{sites: l, fetched: c.now()}
		c.mu.Unlock()
		return l, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]Listing), nil
}

func (c *metaCache) freshIndex() ([]Listing, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.index != nil && c.now().Sub(c.index.fetched) < c.ttl {
		return c.index.sites, true
	}
	return nil, false
}

// rebuild lists the sites and reads every pointer not already cached, a
// bounded number at a time.
func (c *metaCache) rebuild(ctx context.Context) ([]Listing, error) {
	names, err := site.ListSites(ctx, c.bucket)
	if err != nil {
		return nil, err
	}
	metas := make([]*site.Meta, len(names))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(indexReadParallel)
	for i, n := range names {
		g.Go(func() error {
			m, err := c.get(gctx, n)
			metas[i] = m
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	out := make([]Listing, 0, len(names))
	for i, m := range metas {
		if m == nil {
			continue
		}
		n := names[i]
		out = append(out, Listing{
			Name: n, Title: m.Title, Description: m.Description, RepoURL: m.RepoURL,
			Updated: m.Updated, Path: "/" + n + "/", Deploy: m.Deploy,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out, nil
}
