// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package server serves the bucket's sites with GitHub Pages semantics, and
// an index of them at /.
//
//	/                     the index (and /_/sites.json, the same as JSON)
//	/_/sites/<site>/deploys.json
//	                      a site's deploys, for the index's History drawer
//	/<site>               301 -> /<site>/
//	/<site>/a/b/          <deploy>/a/b/index.html
//	/<site>/a/b           <deploy>/a/b, else 301 -> a/b/ when a/b/index.html
//	                      exists, else <deploy>/a/b.html, else 404
//	404                   the site's own 404.html (status 404), else built in
//	/_/healthz, /_/readyz unauthenticated probes; readyz checks the bucket
//
// <deploy> is the prefix site.json points at (see package site). With an
// Authenticator, everything but the probes and the auth endpoints sits behind
// it: Require (every page needs a sign-in) or, with Anonymous, Identify
// (anyone reads, and a reader who signs in is known by their session).
// Without one there is no sign-in and the auth endpoints are 404.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"github.com/bitwise-media-group/tldr/internal/auth"
	"github.com/bitwise-media-group/tldr/internal/content"
	"github.com/bitwise-media-group/tldr/internal/site"
)

const (
	healthzPath = "/_/healthz"
	readyzPath  = "/_/readyz"
	sitesPath   = "/_/sites.json"
)

// Options configures a Server.
type Options struct {
	Bucket *blob.Bucket
	// Auth guards every page; nil serves without authentication
	// (--auth=none, or the dev-only --insecure-no-auth).
	Auth *auth.Authenticator
	// Anonymous lets anyone read while Auth still offers a sign-in
	// (--auth=optional). It applies only with an Auth.
	Anonymous bool
	// BucketURL is the bucket's URL, which pages show (without its query)
	// and the History drawer's rollback commands use. Empty leaves it out.
	BucketURL string
	// CleanupKeep is the --keep the cleanup job runs with, so the History
	// drawer can say which deploys the next cleanup deletes. Negative: unknown.
	CleanupKeep int
	// PointerTTL is how long site.json and the index are cached.
	PointerTTL time.Duration
	// GzipCache is the memory, in bytes, for site files kept gzipped;
	// 0 serves them as stored.
	GzipCache int64
	Logger    *slog.Logger
	// Now is the clock (tests).
	Now func() time.Time
}

// Server is the tldr HTTP handler. Serve Handler() for telemetry.
type Server struct {
	bucket     *blob.Bucket
	bucketName string
	keep       int
	cache      *metaCache
	gzip       *gzipCache
	log        *slog.Logger
	pages      http.Handler
	auth       *auth.Authenticator
	now        func() time.Time
}

// New builds a Server.
func New(o Options) *Server {
	if o.PointerTTL <= 0 {
		o.PointerTTL = 30 * time.Second
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	m := newMetrics()
	s := &Server{
		bucket:     o.Bucket,
		bucketName: bucketName(o.BucketURL),
		keep:       o.CleanupKeep,
		cache:      newMetaCache(o.Bucket, o.PointerTTL, o.Now, m),
		gzip:       newGzipCache(o.Bucket, o.GzipCache, m),
		log:        o.Logger,
		auth:       o.Auth,
		now:        o.Now,
	}
	s.pages = http.HandlerFunc(s.servePage)
	switch {
	case o.Auth != nil && o.Anonymous:
		s.pages = o.Auth.Identify(s.pages)
	case o.Auth != nil:
		s.pages = o.Auth.Require(s.pages, isAPI)
	}
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Content-Security-Policy", "frame-ancestors 'self'")
	h.Set("X-Frame-Options", "SAMEORIGIN")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	if !safePath(p) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch {
	case p == healthzPath:
		h.Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, "ok\n")
	case p == readyzPath:
		s.ready(w, r)
	case auth.Handles(p):
		if s.auth == nil {
			http.NotFound(w, r)
			return
		}
		s.auth.ServeHTTP(w, r)
	default:
		s.pages.ServeHTTP(w, r)
	}
}

// safePath rejects what a cleaned path could hide: NUL and other control
// bytes, backslashes (a path separator to some backends and browsers), and
// any "." or ".." segment. Empty segments ("//") are tolerated and collapsed
// by the resolver. It also rejects invalid UTF-8 (/%E2): no bucket accepts
// such a key, and the error would otherwise be a 502 and an error log.
func safePath(p string) bool {
	if p == "" || p[0] != '/' || !utf8.ValidString(p) {
		return false
	}
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ok, err := s.bucket.IsAccessible(ctx)
	if err != nil || !ok {
		s.log.WarnContext(ctx, "bucket not accessible", slog.Any("err", err))
		http.Error(w, "bucket not accessible", http.StatusServiceUnavailable)
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}

func (s *Server) servePage(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch p {
	case "/":
		s.serveIndex(w, r)
		return
	case sitesPath:
		s.serveSitesJSON(w, r)
		return
	}
	if name, ok := deploysName(p); ok {
		s.serveDeploys(w, r, name)
		return
	}
	// /<site>[/<rest>]
	trimmed := strings.TrimPrefix(p, "/")
	name, rest, hasSlash := strings.Cut(trimmed, "/")
	if site.ValidName(name) != nil {
		s.renderNoSite(w, r, name)
		return
	}
	meta, err := s.cache.get(r.Context(), name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if meta == nil {
		s.renderNoSite(w, r, name)
		return
	}
	annotate(r.Context(), attribute.String("tldr.site", name), attribute.String("tldr.deploy", meta.Deploy))
	if !hasSlash {
		redirect(w, r, "/"+name+"/")
		return
	}
	s.serveSite(w, r, name, meta, rest)
}

// serveSite resolves rest inside a site's live deploy.
func (s *Server) serveSite(w http.ResponseWriter, r *http.Request, name string, meta *site.Meta, rest string) {
	ctx := r.Context()
	root := site.DeployPrefix(name, meta.Deploy)
	dir := strings.HasSuffix(rest, "/") || rest == ""
	rest = strings.Trim(path.Clean("/"+rest), "/")

	var candidates []string
	if dir {
		candidates = []string{join(rest, "index.html")}
	} else {
		candidates = []string{rest}
	}
	for _, key := range candidates {
		attrs, err := s.bucket.Attributes(ctx, root+key)
		if err == nil {
			s.serveObject(w, r, root+key, attrs, http.StatusOK)
			return
		}
		if gcerrors.Code(err) != gcerrors.NotFound {
			s.fail(w, r, err)
			return
		}
	}
	if !dir {
		// a/b -> a/b/ when a/b/index.html exists (a directory)
		if ok, err := s.bucket.Exists(ctx, root+join(rest, "index.html")); err != nil {
			s.fail(w, r, err)
			return
		} else if ok {
			redirect(w, r, "/"+name+"/"+rest+"/")
			return
		}
		// a/b -> a/b.html
		key := root + rest + ".html"
		attrs, err := s.bucket.Attributes(ctx, key)
		if err == nil {
			s.serveObject(w, r, key, attrs, http.StatusOK)
			return
		}
		if gcerrors.Code(err) != gcerrors.NotFound {
			s.fail(w, r, err)
			return
		}
	}
	s.notFound(w, r, name, meta, root)
}

func join(dir, file string) string {
	if dir == "" {
		return file
	}
	return dir + "/" + file
}

// redirect issues a 301 to target, keeping the query string.
func redirect(w http.ResponseWriter, r *http.Request, target string) {
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// serveObject streams one object with its validators and caching headers.
func (s *Server) serveObject(w http.ResponseWriter, r *http.Request, key string, attrs *blob.Attributes, status int) {
	h := w.Header()
	ct := content.TypeOf(key)
	if ct == "" {
		ct = attrs.ContentType
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", content.CacheControl(key, ct))
	etag := quoteETag(attrs.ETag)
	gz := s.gzip.eligible(ct, attrs)
	if gz {
		h.Add("Vary", "Accept-Encoding")
		gz = content.AcceptsGzip(r.Header.Values("Accept-Encoding"))
	}
	if gz {
		// Gzipped unless the cache has found it isn't worth it; a HEAD
		// claims gzip only once a GET has compressed the object.
		worth, known := s.gzip.worthIt(key, etag)
		gz = worth || (!known && r.Method != http.MethodHead)
	}
	repETag := etag
	if gz {
		repETag = gzipETag(etag)
	}
	if status == http.StatusOK {
		if repETag != "" {
			h.Set("ETag", repETag)
		}
		if !attrs.ModTime.IsZero() {
			h.Set("Last-Modified", attrs.ModTime.UTC().Format(http.TimeFormat))
		}
		if notModified(r, repETag, attrs.ModTime) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	annotate(r.Context(), attribute.String("tldr.object", key))
	if gz && s.serveGzipped(w, r, key, etag, status) {
		return
	}
	if status == http.StatusOK && etag != "" {
		h.Set("ETag", etag) // sent as stored after all
	}
	h.Set("Content-Length", fmt.Sprint(attrs.Size))
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}
	rd, err := s.bucket.NewReader(r.Context(), key, nil)
	if err != nil {
		h.Del("Content-Length")
		s.fail(w, r, err)
		return
	}
	defer func() { _ = rd.Close() }()
	w.WriteHeader(status)
	if _, err := copyBody(w, rd); err != nil {
		s.log.DebugContext(r.Context(), "copy aborted", slog.String("key", key), slog.Any("err", err))
	}
}

// serveGzipped sends the object gzipped, from the cache or compressing it
// now, and reports false, having written nothing, when it goes as stored.
func (s *Server) serveGzipped(w http.ResponseWriter, r *http.Request, key, etag string, status int) bool {
	h := w.Header()
	if r.Method == http.MethodHead {
		h.Set("Content-Encoding", "gzip")
		w.WriteHeader(status)
		return true
	}
	body, ok := s.gzip.get(r.Context(), key, etag)
	if !ok {
		return false
	}
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return true
}

// copyBufs are the buffers responses are copied through.
var copyBufs = sync.Pool{New: func() any { b := make([]byte, 32<<10); return &b }}

// copyBody streams an object to w through a pooled 32 KiB buffer. io.Copy
// would hand the copy to blob.Reader.WriteTo, which allocates a fresh 1 MiB
// buffer whenever w is not an io.ReaderFrom (any wrapper that hides it):
// 300 MiB in flight for 300 concurrent readers, past the chart's memory
// limit. Hiding WriteTo bounds a response's memory whatever wraps w.
func copyBody(w io.Writer, r io.Reader) (int64, error) {
	buf := copyBufs.Get().(*[]byte)
	defer copyBufs.Put(buf)
	return io.CopyBuffer(w, struct{ io.Reader }{r}, *buf)
}

// quoteETag makes a backend's ETag a valid HTTP entity tag.
func quoteETag(e string) string {
	if e == "" || strings.HasPrefix(e, `"`) || strings.HasPrefix(e, `W/"`) {
		return e
	}
	return `"` + e + `"`
}

// notModified evaluates If-None-Match (weakly, as RFC 9110 requires for
// GET), falling back to If-Modified-Since when there is none.
func notModified(r *http.Request, etag string, mod time.Time) bool {
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		if etag == "" {
			return false
		}
		want := strings.TrimPrefix(etag, "W/")
		for t := range strings.SplitSeq(inm, ",") {
			t = strings.TrimSpace(t)
			if t == "*" || strings.TrimPrefix(t, "W/") == want {
				return true
			}
		}
		return false
	}
	if ims := r.Header.Get("If-Modified-Since"); ims != "" && !mod.IsZero() {
		t, err := http.ParseTime(ims)
		return err == nil && !mod.Truncate(time.Second).After(t)
	}
	return false
}

// notFound serves the site's own 404.html when there is one, else the
// built-in page.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request, name string, meta *site.Meta, root string) {
	key := root + "404.html"
	attrs, err := s.bucket.Attributes(r.Context(), key)
	if err == nil {
		s.serveObject(w, r, key, attrs, http.StatusNotFound)
		return
	}
	s.renderNoPage(w, r, name, meta)
}

// fail answers a request the bucket failed: a page for a navigation, plain
// text for anything else (an image, a script, a JSON fetch).
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if canceled(err) {
		return
	}
	s.log.ErrorContext(r.Context(), "bucket error", slog.String("path", r.URL.Path), slog.Any("err", err))
	if mode := r.Header.Get("Sec-Fetch-Mode"); (mode == "" || mode == "navigate") && !isAPI(r.URL.Path) {
		s.renderUnavailable(w, r, http.StatusBadGateway)
		return
	}
	http.Error(w, "upstream storage error", http.StatusBadGateway)
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	sites, err := s.cache.list(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderIndex(w, r, sites)
}

func (s *Server) serveSitesJSON(w http.ResponseWriter, r *http.Request) {
	sites, err := s.cache.list(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Method == http.MethodHead {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"sites": sites})
}
