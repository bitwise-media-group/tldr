// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package cleanup

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"

	"github.com/bitwise-media-group/tldr/internal/site"
)

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// bucket is a fileblob in a temp dir, so object ages can be set with
// os.Chtimes.
type bucket struct {
	*blob.Bucket
	dir string
}

func newBucket(t *testing.T) *bucket {
	t.Helper()
	dir := t.TempDir()
	b, err := fileblob.OpenBucket(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return &bucket{Bucket: b, dir: dir}
}

// deploy writes a two-file deploy whose objects are age old.
func (b *bucket) deploy(t *testing.T, name, id string, age time.Duration) {
	t.Helper()
	for _, f := range []string{"index.html", "assets/app.css"} {
		key := site.DeployPrefix(name, id) + f
		if err := b.WriteAll(context.Background(), key, []byte("x"), nil); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(filepath.Join(b.dir, filepath.FromSlash(key)), mt, mt); err != nil {
			t.Fatal(err)
		}
	}
}

func (b *bucket) point(t *testing.T, id string) {
	t.Helper()
	m := &site.Meta{Deploy: id, Title: "docs", Updated: now}
	if err := site.WriteMeta(context.Background(), b.Bucket, "docs", m); err != nil {
		t.Fatal(err)
	}
}

func (b *bucket) deploys(t *testing.T, name string) []string {
	t.Helper()
	ids, err := site.ListDeploys(context.Background(), b.Bucket, name)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func id(day int) string {
	return time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC).Format("20060102150405") + "-abc1234"
}

func run(t *testing.T, b *bucket, dry bool) []Deletion {
	t.Helper()
	dels, err := Run(context.Background(), Options{
		Bucket: b.Bucket, Keep: 2, MinAge: time.Hour, AbandonedAfter: 7 * 24 * time.Hour,
		DryRun: dry, Now: func() time.Time { return now },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return dels
}

func equal(a, b []string) bool {
	sort.Strings(a)
	sort.Strings(b)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRetention(t *testing.T) {
	b := newBucket(t)
	// days 1..6, live on day 3 (a rollback); day 7 still uploading
	for d := 1; d <= 6; d++ {
		b.deploy(t, "docs", id(d), 48*time.Hour)
	}
	b.deploy(t, "docs", id(7), time.Minute)
	b.point(t, id(3))

	dels := run(t, b, false)
	// newest first: 7 (in flight, counts toward keep), 6 (kept), then 5, 4,
	// 2 and 1 go - 3 is live, so it stays regardless
	want := []string{id(3), id(6), id(7)}
	if got := b.deploys(t, "docs"); !equal(got, want) {
		t.Errorf("deploys left = %v, want %v", got, want)
	}
	if len(dels) != 4 || dels[0].Reason != "superseded" || dels[0].Objects != 2 {
		t.Errorf("deletions = %+v", dels)
	}
}

func TestMinAgeProtectsInFlight(t *testing.T) {
	b := newBucket(t)
	for d := 1; d <= 5; d++ {
		b.deploy(t, "docs", id(d), 30*time.Minute) // all younger than MinAge
	}
	b.point(t, id(5))
	if dels := run(t, b, false); len(dels) != 0 {
		t.Errorf("deleted young deploys: %+v", dels)
	}
	// a deploy with an old id but a fresh object is still uploading
	b2 := newBucket(t)
	for d := 1; d <= 5; d++ {
		b2.deploy(t, "docs", id(d), 48*time.Hour)
	}
	b2.point(t, id(5))
	key := site.DeployPrefix("docs", id(1)) + "late.html"
	if err := b2.WriteAll(context.Background(), key, []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	mt := now.Add(-time.Minute)
	_ = os.Chtimes(filepath.Join(b2.dir, filepath.FromSlash(key)), mt, mt)
	run(t, b2, false)
	if got := b2.deploys(t, "docs"); !equal(got, []string{id(1), id(3), id(4), id(5)}) {
		t.Errorf("deploys left = %v", got)
	}
}

func TestAbandoned(t *testing.T) {
	b := newBucket(t)
	b.deploy(t, "gone", id(1), 8*24*time.Hour)
	b.deploy(t, "gone", id(2), 6*24*time.Hour)
	dels := run(t, b, false)
	if got := b.deploys(t, "gone"); !equal(got, []string{id(2)}) {
		t.Errorf("abandoned site keeps %v, want only the deploy younger than abandoned-after", got)
	}
	if len(dels) != 1 || dels[0].Reason != "abandoned" {
		t.Errorf("deletions = %+v", dels)
	}
}

func TestDryRun(t *testing.T) {
	b := newBucket(t)
	for d := 1; d <= 6; d++ {
		b.deploy(t, "docs", id(d), 48*time.Hour)
	}
	b.point(t, id(6))
	dels := run(t, b, true)
	if len(dels) != 3 {
		t.Errorf("dry run reported %d deletions, want 3", len(dels))
	}
	if got := b.deploys(t, "docs"); len(got) != 6 {
		t.Errorf("dry run deleted: %v", got)
	}
}

func TestUnreadablePointerIsLeftAlone(t *testing.T) {
	b := newBucket(t)
	for d := 1; d <= 6; d++ {
		b.deploy(t, "docs", id(d), 30*24*time.Hour)
	}
	if err := b.WriteAll(context.Background(), site.MetaKey("docs"), []byte("{not json"), nil); err != nil {
		t.Fatal(err)
	}
	if dels := run(t, b, false); len(dels) != 0 {
		t.Errorf("pruned a site whose pointer could not be read: %+v", dels)
	}
}
