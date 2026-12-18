// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

// Benchmarks at the scale tldr is sized for: a bucket of up to 1000 sites
// and up to 300 readers at once against one replica.
//
//	go test -run '^$' -bench . -benchmem ./internal/server   (make bench)
//
// Each reports, beside ns/op, the bucket calls a request costs by billing
// class (classA/op, classB/op; see package blobtest), which the cost model
// in cost_test.go prices. The latency benchmarks give every bucket call a
// cloud bucket's time to first byte, TLDR_BENCH_LATENCY (25ms by default):
// set it to what your bucket measures (gocloud.dev/blob/latency).

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/blobtest"
)

const (
	benchSites = 1000
	benchUsers = 300
)

// cloudLatency is a GCS or S3 call's time to first byte from a cluster in
// the bucket's region: 20-40 ms for a small object.
func cloudLatency(tb testing.TB) time.Duration {
	if v := os.Getenv("TLDR_BENCH_LATENCY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			tb.Fatalf("TLDR_BENCH_LATENCY: %v", err)
		}
		return d
	}
	return 25 * time.Millisecond
}

var (
	fixtures   = map[int]*blob.Bucket{}
	fixturesMu sync.Mutex
)

// docs returns a memory bucket of n generated sites, built once per test
// binary: the sites are read-only, so every benchmark shares them.
func docs(tb testing.TB, n int) *blob.Bucket {
	tb.Helper()
	fixturesMu.Lock()
	defer fixturesMu.Unlock()
	if b, ok := fixtures[n]; ok {
		return b
	}
	b := memblob.OpenBucket(nil)
	if err := (blobtest.Docs{Sites: n, Pages: 10}).Populate(context.Background(), b); err != nil {
		tb.Fatal(err)
	}
	fixtures[n] = b
	return b
}

// clock is a settable Now.
type clock struct{ ns atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.ns.Store(time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC).UnixNano())
	return c
}
func (c *clock) Now() time.Time            { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) Advance(d time.Duration)   { c.ns.Add(int64(d)) }
func (c *clock) Set(t time.Time)           { c.ns.Store(t.UnixNano()) }
func (c *clock) Since(t time.Time) float64 { return c.Now().Sub(t).Seconds() }

// sink is a ResponseWriter that keeps the status and counts the body, so a
// benchmark measures the server rather than a recorder's buffer.
type sink struct {
	h      http.Header
	status int
	n      int64
}

func newSink() *sink { return &sink{h: http.Header{}} }

func (s *sink) Header() http.Header { return s.h }
func (s *sink) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}
func (s *sink) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	s.n += int64(len(p))
	return len(p), nil
}
func (s *sink) reset() {
	clear(s.h)
	s.status, s.n = 0, 0
}

func get(path string, hdr ...string) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "http://docs.example.com"+path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	return r
}

// parallelism makes RunParallel run users goroutines.
func parallelism(b *testing.B, users int) {
	b.SetParallelism(max(1, (users+runtime.GOMAXPROCS(0)-1)/runtime.GOMAXPROCS(0)))
}

// reportOps reports the bucket calls per request since before.
func reportOps(b *testing.B, c *blobtest.Counter, before blobtest.Counts, requests int) {
	d := c.Snapshot().Sub(before)
	b.ReportMetric(float64(d.ClassA())/float64(requests), "classA/op")
	b.ReportMetric(float64(d.ClassB())/float64(requests), "classB/op")
}

// route is one kind of request the benchmarks make; path picks the site
// (and page) for the i-th request, so load spreads over the bucket.
type route struct {
	name   string
	path   func(i int) string
	header func(h http.Handler, path string) []string
	status int
}

func siteOf(i int) string { return blobtest.Name(i % benchSites) }

// revalidate sends the ETag the first response carried, as a browser does
// for a no-cache page it holds.
func revalidate(h http.Handler, path string) []string {
	w := newSink()
	h.ServeHTTP(w, get(path))
	return []string{"If-None-Match", w.h.Get("ETag")}
}

// acceptGzip is what every browser sends.
func acceptGzip(http.Handler, string) []string {
	return []string{"Accept-Encoding", "gzip, deflate, br, zstd"}
}

var routes = []route{
	{name: "index", path: func(int) string { return "/" }, status: 200},
	{name: "index-gzip", path: func(int) string { return "/" }, header: acceptGzip, status: 200},
	{name: "sites.json", path: func(int) string { return "/_/sites.json" }, status: 200},
	{name: "page", path: func(i int) string { return "/" + siteOf(i) + "/" + blobtest.Page(1+i%10) }, status: 200},
	{name: "page-gzip", path: func(i int) string { return "/" + siteOf(i) + "/" + blobtest.Page(1+i%10) },
		header: acceptGzip, status: 200},
	{name: "page-304", path: func(i int) string { return "/" + siteOf(i) + "/" + blobtest.Page(1+i%10) },
		header: revalidate, status: 304},
	{name: "asset", path: func(i int) string { return "/" + siteOf(i) + "/" + blobtest.CSS }, status: 200},
	{name: "asset-gzip", path: func(i int) string { return "/" + siteOf(i) + "/" + blobtest.CSS },
		header: acceptGzip, status: 200},
	{name: "dir-redirect", path: func(i int) string {
		p := blobtest.Page(1 + i%10)
		return "/" + siteOf(i) + "/" + p[:len(p)-1]
	}, status: 301},
	{name: "site-404", path: func(i int) string { return "/" + siteOf(i) + "/no/such/page/" }, status: 404},
	{name: "no-site", path: func(i int) string { return fmt.Sprintf("/no-such-site-%d/", i%50) }, status: 404},
	{name: "deploys.json", path: func(i int) string { return "/_/sites/" + siteOf(i) + "/deploys.json" }, status: 200},
}

// benchGzipCache is serve's default --gzip-cache.
const benchGzipCache = 32 << 20

// routeNamed finds a route by name.
func routeNamed(tb testing.TB, name string) route {
	tb.Helper()
	for _, rt := range routes {
		if rt.name == name {
			return rt
		}
	}
	tb.Fatalf("no route %q", name)
	return route{}
}

// primeGzip has h compress every object a gzip route asks for, so the
// benchmark measures the steady state: each object compressed once per
// replica, then served from memory. It goes a writer's worth of requests
// at a time, retrying any that found every writer busy and went as stored.
func primeGzip(tb testing.TB, h http.Handler, rt route) {
	tb.Helper()
	if !strings.HasSuffix(rt.name, "-gzip") {
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range benchSites {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			p := rt.path(i)
			for range 10 {
				w := newSink()
				h.ServeHTTP(w, get(p, rt.header(h, p)...))
				if w.h.Get("Content-Encoding") == "gzip" {
					return
				}
			}
			tb.Errorf("%s: not gzipped", p)
		})
	}
	wg.Wait()
}

// BenchmarkServe is the CPU cost of each route at 300 concurrent readers,
// with every pointer cached (the steady state) and a bucket that answers at
// once: what a replica's CPU limit has to cover. classA/op and classB/op are
// the bucket calls each request makes.
func BenchmarkServe(b *testing.B) {
	for _, rt := range routes {
		b.Run(rt.name, func(b *testing.B) {
			bucket, ctr := blobtest.Wrap(docs(b, benchSites), blobtest.Options{})
			clk := newClock()
			h := New(Options{Bucket: bucket, PointerTTL: time.Hour, Now: clk.Now, GzipCache: benchGzipCache}).Handler()
			// Warm the index and every pointer the requests touch.
			warm(b, h)
			primeGzip(b, h, rt)
			var hdrs sync.Map
			before := ctr.Snapshot()
			var seq atomic.Int64
			parallelism(b, benchUsers)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				w := newSink()
				for pb.Next() {
					i := int(seq.Add(1))
					p := rt.path(i)
					var hdr []string
					if rt.header != nil {
						v, ok := hdrs.Load(p)
						if !ok {
							v, _ = hdrs.LoadOrStore(p, rt.header(h, p))
						}
						hdr = v.([]string)
					}
					w.reset()
					h.ServeHTTP(w, get(p, hdr...))
					if w.status != rt.status {
						b.Errorf("%s: status %d, want %d", p, w.status, rt.status)
						return
					}
				}
			})
			b.StopTimer()
			// The revalidate helper's own requests are counted too; at
			// most one per distinct path, a rounding error over b.N.
			reportOps(b, ctr, before, b.N)
		})
	}
}

// BenchmarkServeOverhead compares the bare handler with the instrumented
// one (no exporter configured: the no-op providers): what telemetry costs
// before it is turned on.
func BenchmarkServeOverhead(b *testing.B) {
	srv := New(Options{Bucket: docs(b, benchSites), PointerTTL: time.Hour})
	for _, v := range []struct {
		name string
		h    http.Handler
	}{{"bare", srv}, {"otelhttp", srv.Handler()}} {
		b.Run(v.name, func(b *testing.B) {
			warm(b, v.h)
			parallelism(b, benchUsers)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				w := newSink()
				r := get("/" + blobtest.Name(7) + "/")
				for pb.Next() {
					w.reset()
					v.h.ServeHTTP(w, r)
				}
			})
		})
	}
}

// warm loads the index, and with it every site's pointer.
func warm(tb testing.TB, h http.Handler) {
	tb.Helper()
	w := newSink()
	h.ServeHTTP(w, get("/"))
	if w.status != http.StatusOK {
		tb.Fatalf("warm-up: status %d", w.status)
	}
}

// BenchmarkIndexRefresh is a cold index: one list, then every site's
// pointer, against a bucket with a cloud bucket's latency. It is what the
// first reader after each --pointer-ttl waits for, so it bounds the index's
// worst-case response time; at 1000 sites it must stay well inside a
// gateway's timeout.
func BenchmarkIndexRefresh(b *testing.B) {
	lat := cloudLatency(b)
	for _, n := range []int{10, 100, benchSites} {
		for _, l := range []time.Duration{0, lat} {
			b.Run(fmt.Sprintf("sites=%d/latency=%s", n, l), func(b *testing.B) {
				bucket, ctr := blobtest.Wrap(docs(b, n), blobtest.Options{Latency: blobtest.Fixed(l)})
				before := ctr.Snapshot()
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					h := New(Options{Bucket: bucket, PointerTTL: time.Hour}).Handler()
					w := newSink()
					h.ServeHTTP(w, get("/"))
					if w.status != http.StatusOK {
						b.Fatalf("status %d", w.status)
					}
				}
				b.StopTimer()
				reportOps(b, ctr, before, b.N)
			})
		}
	}
}

// BenchmarkExpiry is the moment the index expires under load: 300 readers
// ask for / at once, just past --pointer-ttl, against a bucket with cloud
// latency. The refresh is shared, so one op (one burst) costs one list and
// one read per site, not one of each per reader.
func BenchmarkExpiry(b *testing.B) {
	lat := cloudLatency(b)
	bucket, ctr := blobtest.Wrap(docs(b, benchSites), blobtest.Options{Latency: blobtest.Fixed(lat)})
	clk := newClock()
	ttl := 30 * time.Second
	h := New(Options{Bucket: bucket, PointerTTL: ttl, Now: clk.Now}).Handler()
	warm(b, h)
	before := ctr.Snapshot()
	b.ResetTimer()
	for range b.N {
		clk.Advance(ttl)
		var start, done sync.WaitGroup
		start.Add(1)
		for range benchUsers {
			done.Go(func() {
				start.Wait()
				w := newSink()
				h.ServeHTTP(w, get("/"))
				if w.status != http.StatusOK {
					b.Errorf("status %d", w.status)
				}
			})
		}
		start.Done()
		done.Wait()
	}
	b.StopTimer()
	reportOps(b, ctr, before, b.N)
}

// BenchmarkLatency is 300 readers reading pages as fast as they can from a
// bucket with cloud latency: the throughput one replica sustains when the
// bucket, not the CPU, is the limit, and the response time at the tail.
// ns/op is wall time over every reader, so req/s is the number to read.
func BenchmarkLatency(b *testing.B) {
	lat := cloudLatency(b)
	for _, name := range []string{"page", "page-gzip", "page-304", "asset", "asset-gzip"} {
		rt := routeNamed(b, name)
		b.Run(rt.name, func(b *testing.B) {
			bucket, ctr := blobtest.Wrap(docs(b, benchSites), blobtest.Options{Latency: blobtest.Fixed(lat)})
			h := New(Options{Bucket: bucket, PointerTTL: time.Hour, GzipCache: benchGzipCache}).Handler()
			warm(b, h)
			primeGzip(b, h, rt)
			// Prime the browsers' ETags through a view of the same objects
			// without the latency: 1000 sequential primes at cloud latency
			// would take most of a minute per round of b.N.
			hdr := map[string][]string{}
			if rt.header != nil {
				fast := New(Options{Bucket: docs(b, benchSites), PointerTTL: time.Hour}).Handler()
				for i := range benchSites {
					p := rt.path(i)
					hdr[p] = rt.header(fast, p)
				}
			}
			before := ctr.Snapshot()
			var (
				seq   atomic.Int64
				mu    sync.Mutex
				times []time.Duration
			)
			parallelism(b, benchUsers)
			b.ResetTimer()
			start := time.Now()
			b.RunParallel(func(pb *testing.PB) {
				w := newSink()
				var mine []time.Duration
				for pb.Next() {
					p := rt.path(int(seq.Add(1)) % benchSites)
					w.reset()
					t0 := time.Now()
					h.ServeHTTP(w, get(p, hdr[p]...))
					mine = append(mine, time.Since(t0))
					if w.status != rt.status {
						b.Errorf("%s: status %d, want %d", p, w.status, rt.status)
						return
					}
				}
				mu.Lock()
				times = append(times, mine...)
				mu.Unlock()
			})
			elapsed := time.Since(start)
			b.StopTimer()
			slices.Sort(times)
			if len(times) > 0 {
				b.ReportMetric(float64(len(times))/elapsed.Seconds(), "req/s")
				b.ReportMetric(ms(times[len(times)/2]), "p50-ms")
				b.ReportMetric(ms(times[len(times)*99/100]), "p99-ms")
			}
			reportOps(b, ctr, before, b.N)
		})
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
