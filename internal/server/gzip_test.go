// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/blobtest"
	"github.com/bitwise-media-group/tldr/internal/site"
)

const browser = "gzip, deflate, br, zstd"

// gzipFixture is one site of generated docs plus objects at the edges of
// what is compressed, behind a counting bucket.
func gzipFixture(t *testing.T, budget int64) (http.Handler, *blobtest.Counter, *Server) {
	t.Helper()
	ctx := context.Background()
	inner := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = inner.Close() })
	if err := (blobtest.Docs{Sites: 1, Pages: 2}).Populate(ctx, inner); err != nil {
		t.Fatal(err)
	}
	noise := make([]byte, 64<<10)
	_, _ = rand.Read(noise)
	root := site.DeployPrefix(blobtest.Name(0), blobtest.Deploy)
	for key, body := range map[string][]byte{
		"tiny.css":        []byte("body{}"),
		"noise.js":        noise,
		"huge.json":       bytes.Repeat([]byte(`{"a":1}`), (gzipMax/7)+1),
		"stored-gzip.css": bytes.Repeat([]byte("a{}"), 1<<10),
	} {
		var opts *blob.WriterOptions
		if key == "stored-gzip.css" {
			opts = &blob.WriterOptions{ContentEncoding: "gzip"}
		}
		if err := inner.WriteAll(ctx, root+key, body, opts); err != nil {
			t.Fatal(err)
		}
	}
	b, ctr := blobtest.Wrap(inner, blobtest.Options{})
	s := New(Options{Bucket: b, PointerTTL: time.Hour, GzipCache: budget})
	return s.Handler(), ctr, s
}

func fetch(h http.Handler, method, path string, hdr ...string) *httptest.ResponseRecorder {
	r := get(path, hdr...)
	r.Method = method
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func gunzip(t *testing.T, p []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(p))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSiteFilesAreGzipped(t *testing.T) {
	h, ctr, _ := gzipFixture(t, 32<<20)
	page := "/" + blobtest.Name(0) + "/"
	plain := fetch(h, http.MethodGet, page)
	if plain.Header().Get("Content-Encoding") != "" || plain.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("no Accept-Encoding: headers %v; want it as stored, with Vary", plain.Header())
	}

	ctr.Reset()
	first := fetch(h, http.MethodGet, page, "Accept-Encoding", browser)
	fh := first.Header()
	if first.Code != http.StatusOK || fh.Get("Content-Encoding") != "gzip" || fh.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("status %d, headers %v; want gzip with Vary", first.Code, fh)
	}
	if want := strings.TrimSuffix(plain.Header().Get("ETag"), `"`) + `-gzip"`; fh.Get("ETag") != want {
		t.Errorf("ETag %s, want %s: the gzipped representation needs its own", fh.Get("ETag"), want)
	}
	if !bytes.Equal(gunzip(t, first.Body.Bytes()), plain.Body.Bytes()) {
		t.Error("gzipped page decompresses to something else")
	}
	if c := ctr.Snapshot(); c[blobtest.Read] != 1 {
		t.Errorf("first gzip: %v, want 1 read", c)
	}

	// Compressed once: from then on, no read, only the attributes.
	ctr.Reset()
	again := fetch(h, http.MethodGet, page, "Accept-Encoding", browser)
	if !bytes.Equal(again.Body.Bytes(), first.Body.Bytes()) {
		t.Error("second response differs")
	}
	if c := ctr.Snapshot(); c[blobtest.Read] != 0 || c[blobtest.Attributes] != 1 {
		t.Errorf("cached gzip: %v, want 1 attributes call and no read", c)
	}

	// Revalidating the gzipped copy.
	nm := fetch(h, http.MethodGet, page, "Accept-Encoding", browser, "If-None-Match", fh.Get("ETag"))
	if nm.Code != http.StatusNotModified || nm.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("revalidation: status %d, Vary %q; want 304 with Vary", nm.Code, nm.Header().Get("Vary"))
	}

	head := fetch(h, http.MethodHead, page, "Accept-Encoding", browser)
	if head.Header().Get("Content-Encoding") != "gzip" || head.Body.Len() != 0 {
		t.Errorf("HEAD after GET: Content-Encoding %q, %d body bytes", head.Header().Get("Content-Encoding"),
			head.Body.Len())
	}

	// The site's 404 page too, with its status.
	nf := fetch(h, http.MethodGet, "/"+blobtest.Name(0)+"/no/such/", "Accept-Encoding", browser)
	if nf.Code != http.StatusNotFound || nf.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("404 page: status %d, Content-Encoding %q", nf.Code, nf.Header().Get("Content-Encoding"))
	}
}

func TestWhatIsNotGzipped(t *testing.T) {
	h, _, _ := gzipFixture(t, 32<<20)
	root := "/" + blobtest.Name(0) + "/"
	for _, tc := range []struct{ path, why string }{
		{blobtest.Image, "an image is compressed already"},
		{"tiny.css", "below the minimum size"},
		{"huge.json", "above the maximum size"},
		{"stored-gzip.css", "stored with a Content-Encoding of its own"},
	} {
		w := fetch(h, http.MethodGet, root+tc.path, "Accept-Encoding", browser)
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" || w.Header().Get("Vary") != "" {
			t.Errorf("%s (%s): status %d, Content-Encoding %q, Vary %q", tc.path, tc.why, w.Code,
				w.Header().Get("Content-Encoding"), w.Header().Get("Vary"))
		}
	}

	// Text that doesn't compress goes as stored, and is remembered.
	for i := range 2 {
		w := fetch(h, http.MethodGet, root+"noise.js", "Accept-Encoding", browser)
		if w.Header().Get("Content-Encoding") != "" || w.Body.Len() != 64<<10 ||
			strings.HasSuffix(w.Header().Get("ETag"), `-gzip"`) {
			t.Errorf("incompressible, request %d: Content-Encoding %q, ETag %s, %d bytes", i,
				w.Header().Get("Content-Encoding"), w.Header().Get("ETag"), w.Body.Len())
		}
	}
	if w := fetch(h, http.MethodHead, root+"noise.js", "Accept-Encoding", browser); w.Header().Get(
		"Content-Encoding") != "" {
		t.Error("HEAD claims gzip for an object known not to compress")
	}
	if w := fetch(h, http.MethodHead, root+blobtest.CSS, "Accept-Encoding", browser); w.Header().Get(
		"Content-Encoding") != "" {
		t.Error("HEAD claims gzip before any GET has compressed the object")
	}
}

func TestGzipOff(t *testing.T) {
	h, _, _ := gzipFixture(t, 0)
	w := fetch(h, http.MethodGet, "/"+blobtest.Name(0)+"/", "Accept-Encoding", browser)
	if w.Header().Get("Content-Encoding") != "" || w.Header().Get("Vary") != "" {
		t.Errorf("GzipCache 0: Content-Encoding %q, Vary %q", w.Header().Get("Content-Encoding"),
			w.Header().Get("Vary"))
	}
}

// TestGzipBusy: with every writer compressing, a request goes as stored,
// with the stored ETag, rather than waiting.
func TestGzipBusy(t *testing.T) {
	h, _, s := gzipFixture(t, 32<<20)
	held := make([]*gzip.Writer, 0, cap(s.gzip.writers))
	for range cap(s.gzip.writers) {
		held = append(held, <-s.gzip.writers)
	}
	w := fetch(h, http.MethodGet, "/"+blobtest.Name(0)+"/", "Accept-Encoding", browser)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" ||
		strings.HasSuffix(w.Header().Get("ETag"), `-gzip"`) {
		t.Errorf("busy: status %d, Content-Encoding %q, ETag %s", w.Code, w.Header().Get("Content-Encoding"),
			w.Header().Get("ETag"))
	}
	for _, z := range held {
		s.gzip.writers <- z
	}
	w = fetch(h, http.MethodGet, "/"+blobtest.Name(0)+"/", "Accept-Encoding", browser)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Error("not gzipped once a writer is free")
	}
}

// TestGzipShared: readers asking for the same file at once share one read
// and one compression.
func TestGzipShared(t *testing.T) {
	h, ctr, _ := gzipFixture(t, 32<<20)
	page := "/" + blobtest.Name(0) + "/"
	fetch(h, http.MethodGet, "/"+blobtest.Name(0)+"/"+blobtest.Image) // reads site.json
	ctr.Reset()
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			w := fetch(h, http.MethodGet, page, "Accept-Encoding", browser)
			if w.Code != http.StatusOK {
				t.Errorf("status %d", w.Code)
			}
		})
	}
	wg.Wait()
	if c := ctr.Snapshot(); c[blobtest.Read] != 1 {
		t.Errorf("%v, want 1 read", c)
	}
}

func TestGzipCacheBudget(t *testing.T) {
	c := newGzipCache(nil, 8*(gzipEntryOverhead+64), newMetrics())
	for i := range 20 {
		c.store(&gzipEntry{key: string(rune('a' + i)), body: make([]byte, 32)})
		if c.used > c.budget {
			t.Fatalf("after %d entries: %d bytes used of %d", i+1, c.used, c.budget)
		}
	}
	if c.lookup("a") != nil || c.lookup(string(rune('a'+19))) == nil {
		t.Error("evicted the wrong end")
	}
	c.store(&gzipEntry{key: "big", body: make([]byte, c.budget)})
	if c.lookup("big") != nil {
		t.Error("kept an entry over an eighth of the budget")
	}
	if got := gzipETag(`"abc"`); got != `"abc-gzip"` {
		t.Errorf("gzipETag = %s", got)
	}
	if got := gzipETag(`W/"abc"`); got != `W/"abc-gzip"` {
		t.Errorf("weak gzipETag = %s", got)
	}
}
