// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package ui

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func bigIndex(n int) Index {
	ix := Index{Host: "docs.example.com", SignedIn: true, Email: "a@example.com",
		Now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	for i := range n {
		name := fmt.Sprintf("site-%04d", i)
		ix.Sites = append(ix.Sites, Site{Name: name, Title: name, Path: "/" + name + "/",
			Deploy: "20261201000000-abc1234", Updated: ix.Now.Add(-time.Duration(i) * time.Hour)})
	}
	return ix
}

func indexFor(t *testing.T, method string, accept ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/", nil)
	for _, a := range accept {
		r.Header.Add("Accept-Encoding", a)
	}
	w := httptest.NewRecorder()
	RenderIndex(w, r, bigIndex(200))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	return w
}

func TestIndexIsCompressed(t *testing.T) {
	plain := indexFor(t, http.MethodGet)
	if enc := plain.Header().Get("Content-Encoding"); enc != "" {
		t.Errorf("no Accept-Encoding: Content-Encoding %q", enc)
	}
	if v := plain.Header().Get("Vary"); v != "Accept-Encoding" {
		t.Errorf("uncompressed: Vary %q, want Accept-Encoding: a cache must not hand it to a gzip client", v)
	}

	zipped := indexFor(t, http.MethodGet, "gzip, deflate, br")
	h := zipped.Header()
	if h.Get("Content-Encoding") != "gzip" || h.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("headers %v, want gzip and Vary", h)
	}
	if got, want := h.Get("Content-Length"), fmt.Sprint(zipped.Body.Len()); got != want {
		t.Errorf("Content-Length %s, body %s bytes", got, want)
	}
	zr, err := gzip.NewReader(bytes.NewReader(zipped.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, plain.Body.Bytes()) {
		t.Error("gzipped index decompresses to a different page")
	}
	if ratio := float64(plain.Body.Len()) / float64(zipped.Body.Len()); ratio < 10 {
		t.Errorf("compressed %d bytes to %d (%.1fx): expected far better on a list of sites",
			plain.Body.Len(), zipped.Body.Len(), ratio)
	}

	refused := indexFor(t, http.MethodGet, "gzip;q=0, br")
	if enc := refused.Header().Get("Content-Encoding"); enc != "" {
		t.Errorf("gzip;q=0: Content-Encoding %q", enc)
	}

	head := indexFor(t, http.MethodHead, "gzip")
	if head.Header().Get("Content-Encoding") != "gzip" || head.Body.Len() != 0 {
		t.Errorf("HEAD: Content-Encoding %q and %d body bytes; want the GET's headers and no body",
			head.Header().Get("Content-Encoding"), head.Body.Len())
	}
}

func TestNoticesAreNotCompressed(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/missing/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	RenderNotice(w, r, Notice{Status: http.StatusNotFound, Title: "Not found", Message: Textf("Nothing here.")})
	if enc := w.Header().Get("Content-Encoding"); enc != "" {
		t.Errorf("notice: Content-Encoding %q; notices reflect the request path and stay uncompressed", enc)
	}
}

func BenchmarkRenderIndex(b *testing.B) {
	ix := bigIndex(1000)
	for _, enc := range []string{"identity", "gzip"} {
		b.Run(enc, func(b *testing.B) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Accept-Encoding", enc)
			var n int
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				RenderIndex(w, r, ix)
				n = w.Body.Len()
			}
			b.ReportMetric(float64(n)/1024, "KiB")
		})
	}
}
