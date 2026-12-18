// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/blobtest"
)

// TestRefreshIsShared: readers that find the index expired at the same
// moment share one rebuild, so the bucket sees one list and one read per
// site, not one of each per reader; a reader that gives up doesn't fail
// the others.
func TestRefreshIsShared(t *testing.T) {
	const sites, readers = 40, 50
	inner := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = inner.Close() })
	if err := (blobtest.Docs{Sites: sites, Pages: 1}).Populate(context.Background(), inner); err != nil {
		t.Fatal(err)
	}
	bucket, ctr := blobtest.Wrap(inner, blobtest.Options{Latency: blobtest.Fixed(5 * time.Millisecond)})
	clk := newClock()
	h := New(Options{Bucket: bucket, PointerTTL: 30 * time.Second, Now: clk.Now})

	for round := range 2 { // cold, then expired
		ctr.Reset()
		var start, done sync.WaitGroup
		start.Add(1)
		for i := range readers {
			done.Go(func() {
				start.Wait()
				r := get("/")
				if i == 0 {
					// the first reader leaves at once
					ctx, cancel := context.WithCancel(r.Context())
					cancel()
					r = r.WithContext(ctx)
				}
				w := newSink()
				h.ServeHTTP(w, r)
				if i != 0 && w.status != http.StatusOK {
					t.Errorf("round %d reader %d: status %d", round, i, w.status)
				}
			})
		}
		start.Done()
		done.Wait()
		if c := ctr.Snapshot(); c[blobtest.List] != 1 || c[blobtest.Read] != sites {
			t.Errorf("round %d: %v, want 1 list and %d reads", round, c, sites)
		}
		clk.Advance(30 * time.Second)
	}
}
