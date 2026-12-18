// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package site

// Fuzzing what the bucket hands the server: site.json is written by
// whoever can publish, and its fields reach every reader's index page.
//
//	make fuzz FUZZ=FuzzReadMeta FUZZ_PKG=./internal/site FUZZTIME=1m

import (
	"context"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"
)

func FuzzReadMeta(f *testing.F) {
	for _, s := range []string{
		`{"deploy":"20260101000000-abc1234","title":"Docs"}`,
		`{"deploy":"20260101000000-abc1234"}`,
		`{"deploy":"../../secret","title":"x"}`,
		`{"deploy":"20260101000000-ABC1234"}`,
		`{"deploy":"20260101000000-abc1234/../x"}`,
		`{"deploy":"20260101000000-abc1234","updated":"not a time"}`,
		`{"deploy":"20260101000000-abc1234","title":"<script>alert(1)</script>","repo_url":"javascript:alert(1)"}`,
		`null`, `[]`, `{}`, ``, `{"deploy":1}`, "\xff\xfe",
	} {
		f.Add([]byte(s))
	}
	ctx := context.Background()
	b := memblob.OpenBucket(nil)
	f.Cleanup(func() { _ = b.Close() })
	f.Fuzz(func(t *testing.T, data []byte) {
		if err := b.WriteAll(ctx, MetaKey("docs"), data, nil); err != nil {
			t.Fatal(err)
		}
		m, err := ReadMeta(ctx, b, "docs")
		if err != nil {
			return
		}
		// An accepted pointer can only ever name a deploy prefix of its own
		// site: the server joins it into an object key.
		if !ValidDeployID(m.Deploy) {
			t.Fatalf("accepted deploy %q", m.Deploy)
		}
		p := DeployPrefix("docs", m.Deploy)
		if strings.Contains(m.Deploy, "/") || strings.Contains(m.Deploy, "..") ||
			!strings.HasPrefix(p, DeploysPrefix("docs")) || strings.Count(p, "/") != 4 {
			t.Fatalf("deploy %q escapes its prefix: %q", m.Deploy, p)
		}
		if m.Title == "" {
			t.Fatalf("accepted an empty title")
		}
	})
}

func FuzzDeployID(f *testing.F) {
	for _, s := range []string{"", "abc1234", "ABC1234", "local", "0123456789abcdef0123456789abcdef01234567",
		" abc ", "abc/../x", "abc\x00", "-", "ü"} {
		f.Add(s)
	}
	at := time.Date(2026, 6, 1, 12, 34, 56, 789, time.UTC)
	f.Fuzz(func(t *testing.T, commit string) {
		id, err := NewDeployID(at, commit)
		if err != nil {
			return
		}
		if !ValidDeployID(id) {
			t.Fatalf("NewDeployID(%q) = %q, not a valid id", commit, id)
		}
		got, err := DeployTime(id)
		if err != nil || !got.Equal(at.Truncate(time.Second)) {
			t.Fatalf("DeployTime(%q) = %v, %v; want %v", id, got, err, at.Truncate(time.Second))
		}
	})
}

func FuzzValidName(f *testing.F) {
	for _, s := range []string{"docs", "_", "_x", ".git", "..", "a/b", "A", "a b", "a.b-c_d", "-x",
		strings.Repeat("a", 100), strings.Repeat("a", 101), "a\x00", "ä"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if ValidName(name) != nil {
			return
		}
		// A valid name is one path segment the server's own /_/ routes and
		// the bucket's layout can never confuse with anything else.
		if name == "" || len(name) > 100 || strings.ContainsAny(name, "/\\\x00 ") ||
			name[0] == '_' || name[0] == '.' || name[0] == '-' || name == ".." || strings.ToLower(name) != name {
			t.Fatalf("ValidName accepted %q", name)
		}
		if p := Prefix(name); p != Root+name+"/" || strings.Count(p, "/") != 2 {
			t.Fatalf("Prefix(%q) = %q", name, p)
		}
	})
}
