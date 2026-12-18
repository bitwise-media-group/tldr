// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package blobtest

import (
	"context"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"
	"gocloud.dev/gcerrors"

	"github.com/bitwise-media-group/tldr/internal/site"
)

func TestCountsEveryCallByClass(t *testing.T) {
	ctx := context.Background()
	b, c := Wrap(memblob.OpenBucket(nil), Options{})
	defer func() { _ = b.Close() }()

	if err := (Docs{Sites: 3, Pages: 2}).Populate(ctx, b); err != nil {
		t.Fatal(err)
	}
	// 3 sites x (3 pages + 5 assets + 404.html + site.json)
	if got := c.Snapshot(); got[Write] != 30 || got.ClassA() != 30 || got.ClassB() != 0 {
		t.Fatalf("after populate: %v", got)
	}
	c.Reset()

	names, err := site.ListSites(ctx, b)
	if err != nil || len(names) != 3 {
		t.Fatalf("ListSites = %v, %v", names, err)
	}
	m, err := site.ReadMeta(ctx, b, names[0])
	if err != nil || m.Deploy != Deploy {
		t.Fatalf("ReadMeta = %+v, %v", m, err)
	}
	if ok, err := b.Exists(ctx, "nope"); ok || err != nil {
		t.Fatalf("Exists(nope) = %v, %v", ok, err)
	}
	if _, err := b.Attributes(ctx, "nope"); gcerrors.Code(err) != gcerrors.NotFound {
		t.Fatalf("Attributes(nope) code = %v, want NotFound", gcerrors.Code(err))
	}
	if err := b.Delete(ctx, site.MetaKey(names[0])); err != nil {
		t.Fatal(err)
	}
	got := c.Snapshot()
	want := Counts{List: 1, Attributes: 2, Read: 1, Delete: 1}
	if got != want {
		t.Fatalf("counts = %v, want %v", got, want)
	}
	if got.ClassA() != 1 || got.ClassB() != 3 || got.Total() != 5 {
		t.Errorf("classes: A=%d B=%d total=%d", got.ClassA(), got.ClassB(), got.Total())
	}
}

func TestPagedListing(t *testing.T) {
	ctx := context.Background()
	b, c := Wrap(memblob.OpenBucket(nil), Options{})
	defer func() { _ = b.Close() }()
	for _, k := range []string{"a", "b", "c", "d", "e"} {
		if err := b.WriteAll(ctx, k, []byte(k), nil); err != nil {
			t.Fatal(err)
		}
	}
	c.Reset()
	var keys []string
	token := blob.FirstPageToken
	for {
		objs, next, err := b.ListPage(ctx, token, 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range objs {
			keys = append(keys, o.Key)
		}
		if len(next) == 0 {
			break
		}
		token = next
	}
	if len(keys) != 5 || c.Snapshot()[List] != 3 {
		t.Errorf("keys = %v over %d list calls, want 5 over 3", keys, c.Snapshot()[List])
	}
}

func TestLatencyAndCancellation(t *testing.T) {
	b, _ := Wrap(memblob.OpenBucket(nil), Options{Latency: Fixed(20 * time.Millisecond)})
	defer func() { _ = b.Close() }()
	start := time.Now()
	_, _ = b.Exists(context.Background(), "x")
	if d := time.Since(start); d < 20*time.Millisecond {
		t.Errorf("call took %v, want at least 20ms", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Attributes(ctx, "x"); gcerrors.Code(err) != gcerrors.Canceled {
		t.Errorf("canceled call: code %v, want Canceled", gcerrors.Code(err))
	}
}
