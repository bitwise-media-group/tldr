// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitwise-media-group/tldr/internal/blobtest"
)

// TestIndexIsGzipped: through the instrumented handler, as a browser asks
// for it, the index arrives gzipped and decompresses to the full list.
func TestIndexIsGzipped(t *testing.T) {
	h := New(Options{Bucket: docs(t, 100), PointerTTL: time.Hour}).Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, get("/", "Accept-Encoding", "gzip, deflate, br, zstd"))
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("status %d, Content-Encoding %q", w.Code, w.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{blobtest.Name(0), blobtest.Name(99)} {
		if !strings.Contains(string(body), `data-name="`+name+`"`) {
			t.Errorf("gzipped index lacks %s", name)
		}
	}

	// Site files are served as stored, never re-encoded.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, get("/"+blobtest.Name(0)+"/", "Accept-Encoding", "gzip"))
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("site page: status %d, Content-Encoding %q", w.Code, w.Header().Get("Content-Encoding"))
	}
}
