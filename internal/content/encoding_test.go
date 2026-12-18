// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package content

import "testing"

func TestAcceptsGzip(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"gzip"}, true},
		{[]string{"gzip, deflate, br, zstd"}, true},
		{[]string{"br", "GZIP"}, true},
		{[]string{"x-gzip"}, true},
		{[]string{"identity"}, false},
		{[]string{"br;q=1.0, gzip;q=0.8, *;q=0.1"}, true},
		{[]string{"gzip;q=0"}, false},
		{[]string{"gzip; q=0.000"}, false},
		{[]string{"gzip;q=0, *"}, false}, // the named coding wins over *
		{[]string{"*"}, true},
		{[]string{"*;q=0"}, false},
		{[]string{"br, *;q=0"}, false},
		{[]string{"gzip;q=nope"}, false}, // a malformed weight drops the coding
		{[]string{"gzip;q=2"}, false},
		{[]string{"gzip;level=1"}, true},
		{[]string{"gzip;q=0", "gzip"}, true}, // the best weight counts
	} {
		if got := AcceptsGzip(tc.values); got != tc.want {
			t.Errorf("AcceptsGzip(%q) = %v, want %v", tc.values, got, tc.want)
		}
	}
}

func TestCompressible(t *testing.T) {
	for ct, want := range map[string]bool{
		"text/html; charset=utf-8":       true,
		"text/css; charset=utf-8":        true,
		"text/javascript; charset=utf-8": true,
		"application/json":               true,
		"application/manifest+json":      true,
		"application/xml":                true,
		"image/svg+xml":                  true,
		"application/wasm":               true,
		"Text/Plain":                     true,
		"image/png":                      false,
		"font/woff2":                     false,
		"application/gzip":               false,
		"application/octet-stream":       false,
		"":                               false,
	} {
		if got := Compressible(ct); got != want {
			t.Errorf("Compressible(%q) = %v, want %v", ct, got, want)
		}
	}
}
