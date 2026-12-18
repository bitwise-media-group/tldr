// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

// The cost model: a deterministic simulation of readers browsing a bucket of
// sites through real Server replicas, in virtual time, counting the bucket
// calls they cause by billing class and pricing them. It is what
// docs/concepts/capacity.md reports.
//
//	TLDR_COST_PROFILE=1 go test -run TestCostProfile -v ./internal/server   (make cost-profile)
//
// TLDR_COST_OUT=<file> writes the report there as Markdown as well.

import (
	"container/heap"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/blobtest"
	"github.com/bitwise-media-group/tldr/internal/cleanup"
	"github.com/bitwise-media-group/tldr/internal/publish"
	"github.com/bitwise-media-group/tldr/internal/site"
)

// workload is how readers behave. Every number is an assumption the report
// states; change them here to model another organisation.
type workload struct {
	Sites    int
	Users    int // readers active at once
	Replicas int
	TTL      time.Duration // --pointer-ttl
	Think    time.Duration // mean time between a reader's navigations
	// IndexShare is the share of navigations that go back to the index (and
	// on to another site); NotFoundShare those that hit a missing page.
	IndexShare, NotFoundShare float64
	// Zipf is the exponent of site popularity: a few sites get most reads.
	Zipf         float64
	Warmup, Span time.Duration
	PagesPerSite int
	Seed         uint64
	IndexBytes   int64 // measured: the index at Sites sites as a browser receives it (gzipped)
	IndexHTML    int64 // and its size uncompressed
}

func defaultWorkload() workload {
	return workload{
		Sites: benchSites, Users: benchUsers, Replicas: 2, TTL: 30 * time.Second,
		Think: 30 * time.Second, IndexShare: 0.15, NotFoundShare: 0.01, Zipf: 1.1,
		Warmup: 10 * time.Minute, Span: time.Hour, PagesPerSite: 10, Seed: 1,
	}
}

// Response weights for egress to readers: a zensical site's real sizes
// as stored, not the fixture's.
var weights = map[string]int64{
	"html": 40 << 10, "css": 150 << 10, "js": 110 << 10, "image": 20 << 10, "search": 400 << 10,
	"404": 20 << 10,
}

// gzipRatios divide a weight when the response goes gzipped: level 5 on a
// zensical build's own HTML, CSS, JavaScript and search index (this
// repository's docs site). Images are never gzipped.
var gzipRatios = map[string]float64{
	"html": 4.41, "css": 5.63, "js": 3.43, "search": 3.35, "404": 4.41,
}

const smallResponse = 512 // a 304, 301 or other bodiless answer, headers included

// tally is what a simulation counted.
type tally struct {
	requests   map[string]int64 // by kind
	ops        map[string]blobtest.Counts
	navs       int64
	egress     int64
	statuses   map[int]int64
	total      blobtest.Counts
	refreshes  int64 // index rebuilds that reached the bucket
	duration   time.Duration
	cacheHits  int64 // subresources the browser cache answered
	cacheTotal int64
}

type reader struct {
	id    int
	site  int
	at    time.Time
	cache map[string]cached
	rng   *rand.Rand
}

type cached struct {
	etag  string
	fresh time.Time
}

type readers []*reader

func (q readers) Len() int { return len(q) }
func (q readers) Less(i, j int) bool {
	return q[i].at.Before(q[j].at) || (q[i].at.Equal(q[j].at) && q[i].id < q[j].id)
}
func (q readers) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *readers) Push(x any)   { *q = append(*q, x.(*reader)) }
func (q *readers) Pop() any {
	old := *q
	r := old[len(old)-1]
	*q = old[:len(old)-1]
	return r
}

// sim is one simulation in progress.
type sim struct {
	w           workload
	clk         *clock
	ctr         *blobtest.Counter
	reps        []http.Handler
	rr          int
	sink        *sink
	zipf        *rand.Zipf
	rank        []int
	measureFrom time.Time
	tl          tally
}

// simulate runs w and returns what the measured span (after the warm-up)
// cost.
func simulate(t *testing.T, w workload) tally {
	t.Helper()
	bucket, ctr := blobtest.Wrap(docs(t, w.Sites), blobtest.Options{})
	s := &sim{w: w, clk: newClock(), ctr: ctr, sink: newSink(),
		tl: tally{requests: map[string]int64{}, ops: map[string]blobtest.Counts{}, statuses: map[int]int64{}}}
	start := s.clk.Now()
	s.measureFrom = start.Add(w.Warmup)
	end := s.measureFrom.Add(w.Span)
	s.reps = make([]http.Handler, w.Replicas)
	for i := range s.reps {
		s.reps[i] = New(Options{Bucket: bucket, PointerTTL: w.TTL, Now: s.clk.Now, GzipCache: benchGzipCache})
	}
	rng := rand.New(rand.NewPCG(w.Seed, w.Seed^0x9e3779b97f4a7c15))
	s.zipf = rand.NewZipf(rng, w.Zipf, 1, uint64(w.Sites-1))
	// Zipf ranks sites; shuffle the ranking so popularity isn't alphabetical.
	s.rank = rng.Perm(w.Sites)

	q := make(readers, w.Users)
	for i := range q {
		// Arrivals spread over one think time, so readers don't move in step.
		q[i] = &reader{
			id: i, site: s.pick(), cache: map[string]cached{},
			at:  start.Add(time.Duration(rng.Float64() * float64(w.Think))),
			rng: rand.New(rand.NewPCG(w.Seed, uint64(i))),
		}
	}
	heap.Init(&q)
	for q.Len() > 0 {
		rd := heap.Pop(&q).(*reader)
		if !rd.at.Before(end) {
			continue
		}
		s.navigate(rd)
		rd.at = rd.at.Add(time.Duration(rd.rng.ExpFloat64() * float64(w.Think)))
		heap.Push(&q, rd)
	}
	for _, o := range s.tl.ops {
		for i := range o {
			s.tl.total[i] += o[i]
		}
	}
	s.tl.duration = w.Span
	return s.tl
}

// pick is a site, by popularity.
func (s *sim) pick() int { return s.rank[s.zipf.Uint64()] }

func (s *sim) measuring() bool { return !s.clk.Now().Before(s.measureFrom) }

// navigate is one reader's next page: the index (then another site), a
// missing page, or a page with its subresources.
func (s *sim) navigate(rd *reader) {
	s.clk.Set(rd.at)
	if s.measuring() {
		s.tl.navs++
	}
	name := blobtest.Name(rd.site)
	switch p := rd.rng.Float64(); {
	case p < s.w.IndexShare:
		// The index is no-cache and carries no ETag, so it is always a full
		// response. HEAD /_/sites.json costs the bucket exactly what / does
		// (both read the cached index) without rendering 1000 rows of HTML
		// per navigation, which would only slow the simulation down.
		s.send(rd, "index", http.MethodHead, sitesPath, false)
		rd.site = s.pick()
	case p < s.w.IndexShare+s.w.NotFoundShare:
		s.send(rd, "404", http.MethodGet, "/"+name+"/no/such/page/", false)
	default:
		s.send(rd, "html", http.MethodGet, "/"+name+"/"+blobtest.Page(rd.rng.IntN(s.w.PagesPerSite+1)), false)
		for _, a := range []struct{ kind, path string }{
			{"css", blobtest.CSS}, {"js", blobtest.JS}, {"image", blobtest.Image}, {"search", blobtest.SearchIndex},
		} {
			s.send(rd, a.kind, http.MethodGet, "/"+name+"/"+a.path, true)
		}
	}
}

// send makes one request the way the reader's browser would: not at all
// while its cached copy is fresh, conditionally when it holds an ETag.
func (s *sim) send(rd *reader, kind, method, path string, cacheable bool) {
	now, measuring := s.clk.Now(), s.measuring()
	c, held := rd.cache[path]
	if cacheable && measuring {
		s.tl.cacheTotal++
		if held && now.Before(c.fresh) {
			s.tl.cacheHits++
		}
	}
	if held && now.Before(c.fresh) {
		return
	}
	r, _ := http.NewRequest(method, "http://docs.example.com"+path, nil)
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	if held && c.etag != "" {
		r.Header.Set("If-None-Match", c.etag)
	}
	before := s.ctr.Snapshot()
	s.sink.reset()
	s.reps[s.rr%len(s.reps)].ServeHTTP(s.sink, r)
	s.rr++
	ops := s.ctr.Snapshot().Sub(before)
	if et := s.sink.h.Get("ETag"); et != "" || s.sink.status == http.StatusNotModified {
		if et == "" {
			et = c.etag
		}
		rd.cache[path] = cached{etag: et, fresh: now.Add(maxAge(s.sink.h.Get("Cache-Control")))}
	}
	if measuring {
		s.record(kind, ops)
	}
}

// record adds one measured request to the tally.
func (s *sim) record(kind string, ops blobtest.Counts) {
	tl := &s.tl
	tl.requests[kind]++
	tl.statuses[s.sink.status]++
	o := tl.ops[kind]
	for i := range o {
		o[i] += ops[i]
	}
	tl.ops[kind] = o
	if kind == "index" && ops[blobtest.List] > 0 {
		tl.refreshes++
	}
	switch {
	case kind == "index":
		tl.egress += s.w.IndexBytes
	case s.sink.status == http.StatusOK || s.sink.status == http.StatusNotFound:
		if s.sink.h.Get("Content-Encoding") == "gzip" {
			tl.egress += int64(float64(weights[kind]) / gzipRatios[kind])
		} else {
			tl.egress += weights[kind]
		}
	default:
		tl.egress += smallResponse
	}
}

// maxAge is how long a response may be used without asking: max-age, or 0
// for no-cache (and anything else).
func maxAge(cc string) time.Duration {
	if strings.Contains(cc, "no-cache") || strings.Contains(cc, "no-store") {
		return 0
	}
	for d := range strings.SplitSeq(cc, ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(d), "max-age="); ok {
			n, _ := strconv.Atoi(v)
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

// prices are list prices in USD (December 2026), per operation and per GB.
// Check them against https://cloud.google.com/storage/pricing and
// https://aws.amazon.com/s3/pricing/ for your region.
type prices struct {
	Name           string
	Region         string
	ClassA, ClassB float64 // per call
	StorageGBMonth float64
	EgressGB       float64 // to the internet, the first pricing tier
}

var clouds = []prices{
	{Name: "GCS", Region: "Standard, us-central1", ClassA: 0.005 / 1000, ClassB: 0.0004 / 1000,
		StorageGBMonth: 0.020, EgressGB: 0.12},
	{Name: "S3", Region: "Standard, us-east-1", ClassA: 0.005 / 1000, ClassB: 0.0004 / 1000,
		StorageGBMonth: 0.023, EgressGB: 0.09},
}

// Hours a month the readers are active: working hours (8 h x 22 days), or
// around the clock. Off hours cost nothing: the caches refresh lazily, on a
// request, so an idle replica makes no bucket calls.
const (
	businessHours = 8 * 22
	allHours      = 730
)

// Publishing and storage assumptions.
const (
	filesPerSite      = 400 // a zensical site with social cards
	siteMB            = 25
	publishesPerDay   = 2 // per site, per working day
	workdays          = 22
	deploysStored     = 4 // the live one and cleanup's default --keep 3
	cleanupRunsPerMon = 30
)

func TestCostProfile(t *testing.T) {
	if os.Getenv("TLDR_COST_PROFILE") == "" {
		t.Skip("set TLDR_COST_PROFILE=1 (make cost-profile) to run the cost model")
	}
	base := defaultWorkload()
	base.IndexHTML, base.IndexBytes = indexBytes(t, base.Sites)
	var out strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&out, format, a...) }

	p("# tldr cost profile\n\n")
	p("Generated by `make cost-profile` (internal/server/cost_test.go). %d readers active at once, each navigating "+
		"every %s on average (exponential), %.0f%% of navigations via the index, %.0f%% to a missing page; site "+
		"popularity Zipf(%.1f); %d replicas behind a round-robin load balancer; measured over %s of virtual time "+
		"after a %s warm-up. Browsers cache by tldr's own Cache-Control and revalidate with If-None-Match.\n\n",
		base.Users, base.Think, base.IndexShare*100, base.NotFoundShare*100, base.Zipf, base.Replicas,
		base.Span, base.Warmup)

	type scenario struct {
		label string
		w     workload
	}
	scenarios := make([]scenario, 0, 4)
	for _, sites := range []int{100, benchSites} {
		for _, ttl := range []time.Duration{30 * time.Second, 5 * time.Minute} {
			w := base
			w.Sites, w.TTL = sites, ttl
			w.IndexHTML, w.IndexBytes = indexBytes(t, sites)
			scenarios = append(scenarios, scenario{fmt.Sprintf("%d sites, --pointer-ttl %s", sites, ttl), w})
		}
	}

	p("## One hour of traffic\n\n")
	p("| Scenario | Requests/h | Navigations/h | Class A/h | Class B/h | of which index | Index rebuilds/h " +
		"| Egress GB/h |\n")
	p("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	results := make([]tally, len(scenarios))
	for i, s := range scenarios {
		tl := simulate(t, s.w)
		results[i] = tl
		var reqs int64
		for _, n := range tl.requests {
			reqs += n
		}
		idx := tl.ops["index"]
		p("| %s | %d | %d | %d | %d | %d A, %d B | %d | %.2f |\n", s.label, reqs, tl.navs,
			tl.total.ClassA(), tl.total.ClassB(), idx.ClassA(), idx.ClassB(), tl.refreshes, gb(tl.egress))
	}

	def := results[2] // 1000 sites, 30s: the default
	p("\n## Where the calls go (%s)\n\n", scenarios[2].label)
	p("| Request | Requests/h | Class A/request | Class B/request | Share of Class B |\n")
	p("| --- | ---: | ---: | ---: | ---: |\n")
	for _, k := range []string{"html", "css", "js", "image", "search", "index", "404"} {
		n := def.requests[k]
		if n == 0 {
			continue
		}
		o := def.ops[k]
		p("| %s | %d | %.3f | %.3f | %.1f%% |\n", k, n, float64(o.ClassA())/float64(n), float64(o.ClassB())/float64(n),
			100*float64(o.ClassB())/float64(def.total.ClassB()))
	}
	p("\nBrowser caches answered %.0f%% of subresource loads without a request. The index page is sent in full on "+
		"every visit (no-cache, no ETag), gzipped: %d KiB (%d KiB of HTML) at %d sites and %d KiB (%d KiB) at %d.\n",
		100*float64(def.cacheHits)/float64(max(def.cacheTotal, 1)),
		scenarios[0].w.IndexBytes>>10, scenarios[0].w.IndexHTML>>10, scenarios[0].w.Sites,
		scenarios[2].w.IndexBytes>>10, scenarios[2].w.IndexHTML>>10, scenarios[2].w.Sites)

	pub := publishOps(t)
	clean := cleanupOps(t)
	sites := float64(benchSites)
	storageGB := sites * deploysStored * siteMB / 1024
	publishA := sites * publishesPerDay * workdays * float64(filesPerSite) * pub
	cleanupA := cleanupRunsPerMon * sites * clean.a
	cleanupB := cleanupRunsPerMon * sites * clean.b

	p("\n## Monthly cost at %d sites\n\n", benchSites)
	p("Serving at the default `--pointer-ttl 30s` and at `5m`; publishing %d times per site per working day "+
		"(%d files, %.2f Class A per file measured), daily cleanup (%.1f Class A and %.1f Class B per site measured), "+
		"and %.0f GB stored (%d deploys x %d MB per site). Egress is the bytes served to readers, gzipped where tldr "+
		"compresses them, if they reach tldr over the internet; inside a VPC or over interconnect it is billed "+
		"differently or not at all.\n\n",
		publishesPerDay, filesPerSite, pub, clean.a, clean.b, storageGB, deploysStored, siteMB)
	p("| Cloud | Hours | TTL | Serving ops | Publish ops | Cleanup ops | Storage | Bucket total | Egress |\n")
	p("| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, c := range clouds {
		for _, hours := range []int{businessHours, allHours} {
			for _, i := range []int{3, 2} {
				tl := results[i]
				h := float64(hours)
				serve := h * (float64(tl.total.ClassA())*c.ClassA + float64(tl.total.ClassB())*c.ClassB)
				pubCost := publishA * c.ClassA
				cleanCost := cleanupA*c.ClassA + cleanupB*c.ClassB
				store := storageGB * c.StorageGBMonth
				egress := h * gb(tl.egress) * c.EgressGB
				p("| %s (%s) | %s | %s | $%.2f | $%.2f | $%.2f | $%.2f | **$%.2f** | $%.2f |\n", c.Name, c.Region,
					hoursLabel(hours), scenarios[i].w.TTL, serve, pubCost, cleanCost, store,
					serve+pubCost+cleanCost+store, egress)
			}
		}
	}
	p("\nPrices: Class A $%.4f and Class B $%.5f per 1,000 calls on both clouds (S3 bills HEAD and GET as its "+
		"read class, LIST and PUT as its write class); deletes are free.\n", clouds[0].ClassA*1000, clouds[0].ClassB*1000)

	report := out.String()
	t.Log("\n" + report)
	if f := os.Getenv("TLDR_COST_OUT"); f != "" {
		if err := os.WriteFile(f, []byte(report), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func hoursLabel(h int) string {
	if h == allHours {
		return "24x7"
	}
	return "working hours"
}

func gb(n int64) float64 { return float64(n) / (1 << 30) }

// indexBytes renders the index of n sites and measures it: its HTML, and
// what a browser, which always accepts gzip, receives.
func indexBytes(t *testing.T, n int) (html, sent int64) {
	t.Helper()
	h := New(Options{Bucket: docs(t, n), PointerTTL: time.Hour})
	for _, enc := range []string{"identity", "gzip, deflate, br, zstd"} {
		w := newSink()
		h.ServeHTTP(w, get("/", "Accept-Encoding", enc))
		if w.status != http.StatusOK {
			t.Fatalf("index: status %d", w.status)
		}
		html, sent = sent, w.n
	}
	return html, sent
}

// publishOps measures the Class A calls per uploaded file of a publish.
func publishOps(t *testing.T) float64 {
	t.Helper()
	dir := t.TempDir()
	const files = 200
	for i := range files {
		p := filepath.Join(dir, fmt.Sprintf("p%d", i), "index.html")
		if i == 0 {
			p = filepath.Join(dir, "index.html")
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, ctr := blobtest.Wrap(memblob.OpenBucket(nil), blobtest.Options{})
	if _, err := publish.Run(context.Background(), publish.Options{Bucket: b, Site: "s", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	c := ctr.Snapshot()
	if c.ClassB() != 0 {
		t.Errorf("publish made Class B calls: %v", c)
	}
	return float64(c.ClassA()) / files
}

// cleanupOps measures a daily cleanup's calls per site, in the steady state:
// each site has one more deploy than cleanup keeps (yesterday's publish),
// which it inspects and deletes.
func cleanupOps(t *testing.T) struct{ a, b float64 } {
	t.Helper()
	ctx := context.Background()
	b, ctr := blobtest.Wrap(memblob.OpenBucket(nil), blobtest.Options{})
	const sites, keep = 20, 3
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for s := range sites {
		name := blobtest.Name(s)
		var live string
		for d := range keep + 2 { // live + keep + one to go
			id, _ := site.NewDeployID(day.Add(time.Duration(d)*24*time.Hour), "abc1234")
			for f := range 3 {
				if err := b.WriteAll(ctx, site.DeployPrefix(name, id)+strconv.Itoa(f), []byte("x"), nil); err != nil {
					t.Fatal(err)
				}
			}
			live = id
		}
		if err := site.WriteMeta(ctx, b, name, &site.Meta{Deploy: live}); err != nil {
			t.Fatal(err)
		}
	}
	ctr.Reset()
	dels, err := cleanup.Run(ctx, cleanup.Options{
		Bucket: b, Keep: keep, MinAge: time.Hour, AbandonedAfter: 7 * 24 * time.Hour,
		Now: func() time.Time { return time.Now().Add(48 * time.Hour) },
	})
	if err != nil || len(dels) != sites {
		t.Fatalf("cleanup deleted %d deploys (err %v), want %d", len(dels), err, sites)
	}
	c := ctr.Snapshot()
	return struct{ a, b float64 }{float64(c.ClassA()) / sites, float64(c.ClassB()) / sites}
}
