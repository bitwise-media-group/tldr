// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"gocloud.dev/blob"
	"golang.org/x/sync/singleflight"

	"github.com/bitwise-media-group/tldr/internal/content"
)

const (
	// gzipLevel: on a zensical site's HTML, CSS, JavaScript and search
	// index, level 5 gets within 1% of the default's size at the same speed,
	// and 13% smaller than level 1.
	gzipLevel = 5
	// gzipMin is the smallest object worth compressing: below it the
	// gzip framing eats most of the saving.
	gzipMin = 1 << 10
	// gzipMax is the largest: compressing a bigger object would hold a
	// writer (and the CPU) for long, and its entry would crowd the cache.
	gzipMax = 4 << 20
	// gzipEntryOverhead approximates an entry's bookkeeping beside its
	// body, so a cache of tiny or "not worth it" entries stays bounded.
	gzipEntryOverhead = 256
	// gzipTimeout bounds one compression, detached from the request that
	// started it so the readers sharing it don't fail with that one.
	gzipTimeout = 30 * time.Second
)

var (
	kindGzip   = attribute.String("kind", "gzip")
	resultBusy = attribute.String("result", "busy")
)

// gzipCache holds site files gzipped, by object key and ETag: an object
// never changes under its ETag, so each is compressed once per replica and
// then served from memory, without reading the bucket again. It is bounded
// in bytes (least recently used entries go first), and at most one writer
// per CPU compresses at once (a gzip writer holds 1 MiB of state): when all
// are busy, a request is served uncompressed rather than kept waiting.
type gzipCache struct {
	bucket  *blob.Bucket
	m       *metrics
	writers chan *gzip.Writer // the free writers; nil until first used
	flight  singleflight.Group

	mu     sync.Mutex
	budget int64
	used   int64
	lru    *list.List // of *gzipEntry, most recent first
	items  map[string]*list.Element
}

// gzipEntry is one compressed object; a nil body records that gzip saved
// too little to be worth sending.
type gzipEntry struct {
	key  string
	body []byte
}

func (e *gzipEntry) size() int64 { return int64(len(e.key)+len(e.body)) + gzipEntryOverhead }

// newGzipCache returns a cache of budget bytes, or nil (no compression)
// when budget is not positive.
func newGzipCache(b *blob.Bucket, budget int64, m *metrics) *gzipCache {
	if budget <= 0 {
		return nil
	}
	n := max(2, runtime.GOMAXPROCS(0))
	c := &gzipCache{bucket: b, m: m, writers: make(chan *gzip.Writer, n), budget: budget,
		lru: list.New(), items: map[string]*list.Element{}}
	for range n {
		c.writers <- nil
	}
	return c
}

// eligible reports whether an object may be sent gzipped at all.
func (c *gzipCache) eligible(contentType string, attrs *blob.Attributes) bool {
	return c != nil && attrs.ContentEncoding == "" && attrs.Size >= gzipMin && attrs.Size <= gzipMax &&
		content.Compressible(contentType)
}

// worthIt reports what the cache knows of an object: known is false until
// it has been compressed, and then worth says whether gzip helped.
func (c *gzipCache) worthIt(key, etag string) (worth, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[cacheKey(key, etag)]
	if !ok {
		return false, false
	}
	return el.Value.(*gzipEntry).body != nil, true
}

// get returns the object gzipped, compressing it on a miss; ok is false
// when it should go uncompressed this time: gzip doesn't pay, every writer
// is busy, or the bucket read failed (which the uncompressed path then
// reports).
func (c *gzipCache) get(ctx context.Context, key, etag string) (body []byte, ok bool) {
	k := cacheKey(key, etag)
	if e := c.lookup(k); e != nil {
		c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindGzip, resultHit))
		return e.body, e.body != nil
	}
	v, _, _ := c.flight.Do(k, func() (any, error) {
		if e := c.lookup(k); e != nil {
			return e, nil
		}
		var z *gzip.Writer
		select {
		case z = <-c.writers:
		default:
			c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindGzip, resultBusy))
			return (*gzipEntry)(nil), nil
		}
		defer func() { c.writers <- z }()
		if z == nil {
			z, _ = gzip.NewWriterLevel(nil, gzipLevel) // the level is valid
		}
		c.m.lookups.Add(ctx, 1, metric.WithAttributes(kindGzip, resultMiss))
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gzipTimeout)
		defer cancel()
		e, err := c.compress(rctx, z, k, key)
		if err != nil {
			return (*gzipEntry)(nil), nil
		}
		c.store(e)
		return e, nil
	})
	e := v.(*gzipEntry)
	if e == nil || e.body == nil {
		return nil, false
	}
	return e.body, true
}

// compress reads the object through z.
func (c *gzipCache) compress(ctx context.Context, z *gzip.Writer, k, key string) (*gzipEntry, error) {
	rd, err := c.bucket.NewReader(ctx, key, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rd.Close() }()
	var out bytes.Buffer
	z.Reset(&out)
	n, err := copyBody(z, io.LimitReader(rd, gzipMax+1))
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		return nil, err
	}
	e := &gzipEntry{key: k}
	// Less than a tenth smaller isn't worth the encoding.
	if n <= gzipMax && int64(out.Len()) < n*9/10 {
		e.body = out.Bytes()
	}
	return e, nil
}

func (c *gzipCache) lookup(k string) *gzipEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		return nil
	}
	c.lru.MoveToFront(el)
	return el.Value.(*gzipEntry)
}

// store adds e, evicting the least recently used entries past the budget.
// An entry bigger than an eighth of the budget is served but not kept.
func (c *gzipCache) store(e *gzipEntry) {
	if e.size() > c.budget/8 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[e.key]; ok {
		return
	}
	c.items[e.key] = c.lru.PushFront(e)
	c.used += e.size()
	for c.used > c.budget {
		old := c.lru.Back()
		oe := old.Value.(*gzipEntry)
		c.lru.Remove(old)
		delete(c.items, oe.key)
		c.used -= oe.size()
	}
}

func cacheKey(key, etag string) string { return key + "\x00" + etag }

// gzipETag names the gzipped representation, which RFC 9110 requires to
// differ from the stored one's: "abc" becomes "abc-gzip".
func gzipETag(etag string) string {
	if !strings.HasSuffix(etag, `"`) {
		return etag
	}
	return etag[:len(etag)-1] + `-gzip"`
}
