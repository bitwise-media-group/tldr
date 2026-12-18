// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package content

import (
	"strconv"
	"strings"
)

// Compressible reports whether gzip shrinks a Content-Type's bodies enough
// to be worth it: text, JSON, XML, SVG, JavaScript and WebAssembly. Images,
// fonts, video and archives are compressed already.
func Compressible(contentType string) bool {
	mt, _, _ := strings.Cut(contentType, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	switch {
	case strings.HasPrefix(mt, "text/"),
		strings.HasSuffix(mt, "+json"), strings.HasSuffix(mt, "+xml"):
		return true
	}
	switch mt {
	case "application/json", "application/xml", "application/javascript", "application/wasm":
		return true
	}
	return false
}

// AcceptsGzip reports whether Accept-Encoding header values admit gzip
// (RFC 9110, section 12.5.3): named, as gzip or x-gzip, with a q-value
// above 0, or else covered by a "*" that is. No header means no
// preference, and the identity encoding is the safe answer to that.
func AcceptsGzip(values []string) bool {
	named, star := -1.0, -1.0
	for _, v := range values {
		for elem := range strings.SplitSeq(v, ",") {
			coding, params, _ := strings.Cut(elem, ";")
			q, ok := qvalue(params)
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				named = max(named, q)
			case "*":
				star = max(star, q)
			}
		}
	}
	if named >= 0 {
		return named > 0
	}
	return star > 0
}

// qvalue finds the weight among a coding's parameters: 1 when there is
// none, and not ok when it is malformed.
func qvalue(params string) (float64, bool) {
	for p := range strings.SplitSeq(params, ";") {
		k, v, _ := strings.Cut(p, "=")
		if !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || q < 0 || q > 1 {
			return 0, false
		}
		return q, true
	}
	return 1, true
}
