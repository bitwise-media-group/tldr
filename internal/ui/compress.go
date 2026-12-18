// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package ui

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"sync"

	"github.com/bitwise-media-group/tldr/internal/content"
)

// gzipLevel trades a little size for speed: on the index of 1000 sites
// (1.8 MB of HTML) level 5 takes 1.6 ms for 60 KiB, against 2.1 ms for 58 KiB
// at the default 6, beside some 27 ms to render the page.
const gzipLevel = 5

var gzips = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(nil, gzipLevel) // the level is valid
	return z
}}

// negotiate sets the headers of a compressible response and reports whether
// to send it gzipped: whenever the client accepts gzip. The page holds no
// secret and reflects nothing a third party chooses, so compressing it
// leaks nothing (BREACH).
func negotiate(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")
	if !content.AcceptsGzip(r.Header.Values("Accept-Encoding")) {
		return false
	}
	h.Set("Content-Encoding", "gzip")
	return true
}

// gzipped compresses p.
func gzipped(p []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(p) / 8)
	z := gzips.Get().(*gzip.Writer)
	defer gzips.Put(z)
	z.Reset(&out)
	_, _ = z.Write(p) // a bytes.Buffer never fails
	_ = z.Close()
	return out.Bytes()
}
