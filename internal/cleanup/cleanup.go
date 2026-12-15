// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package cleanup prunes deploys nobody can be served any more.
//
// For a site with a pointer (site.json), the live deploy and the newest Keep
// deploys are kept; older ones go once they are MinAge old, so a rollback
// target stays around and an upload still in flight is never touched. A
// site with no pointer (its first publish failed, or someone deleted
// site.json to retire it) keeps every deploy for AbandonedAfter, then loses
// them all.
//
// A deploy's age is that of its newest object, not the time in its id: a
// slow upload keeps writing objects after the id was minted.
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"time"

	"gocloud.dev/blob"
	"golang.org/x/sync/errgroup"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// Options configures a cleanup pass.
type Options struct {
	Bucket *blob.Bucket
	// Keep is how many of the newest deploys survive beside the live one.
	Keep int
	// MinAge protects deploys younger than it.
	MinAge time.Duration
	// AbandonedAfter is how long a site without a pointer keeps its deploys.
	AbandonedAfter time.Duration
	// DryRun reports without deleting.
	DryRun bool
	Logger *slog.Logger
	// Now is the clock (tests).
	Now func() time.Time
}

// Deletion is one deploy the pass removed (or, in a dry run, would remove).
type Deletion struct {
	Site    string
	Deploy  string
	Reason  string
	Objects int
}

// Run prunes every site in the bucket.
func Run(ctx context.Context, o Options) ([]Deletion, error) {
	if o.Keep < 0 {
		return nil, errors.New("keep must not be negative")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	sites, err := site.ListSites(ctx, o.Bucket)
	if err != nil {
		return nil, err
	}
	var out []Deletion
	for _, name := range sites {
		dels, err := pruneSite(ctx, o, name)
		if err != nil {
			return out, fmt.Errorf("site %s: %w", name, err)
		}
		out = append(out, dels...)
	}
	return out, nil
}

type deploy struct {
	id     string
	keys   []string
	newest time.Time
}

func pruneSite(ctx context.Context, o Options, name string) ([]Deletion, error) {
	meta, err := site.ReadMeta(ctx, o.Bucket, name)
	abandoned := errors.Is(err, site.ErrNoSite)
	if err != nil && !abandoned {
		// An unreadable pointer is not an absent one: deleting on a guess
		// could remove the live deploy. Leave the site alone.
		o.Logger.Warn("skipping site with unreadable site.json", "site", name, "err", err)
		return nil, nil
	}
	ids, err := site.ListDeploys(ctx, o.Bucket, name)
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids))) // newest first
	now := o.Now()

	var out []Deletion
	kept := 0
	for _, id := range ids {
		var reason string
		switch {
		case abandoned:
			reason = "abandoned"
		case id == meta.Deploy:
			continue
		case kept < o.Keep:
			kept++
			continue
		default:
			reason = "superseded"
		}
		d, err := inspect(ctx, o.Bucket, name, id)
		if err != nil {
			return out, err
		}
		limit := o.MinAge
		if abandoned {
			limit = o.AbandonedAfter
		}
		if age := now.Sub(d.newest); age < limit {
			o.Logger.Debug("keeping young deploy", "site", name, "deploy", id, "age", age, "reason", reason)
			continue
		}
		del := Deletion{Site: name, Deploy: id, Reason: reason, Objects: len(d.keys)}
		if !o.DryRun {
			if err := deleteKeys(ctx, o.Bucket, d.keys); err != nil {
				return out, fmt.Errorf("delete deploy %s: %w", id, err)
			}
		}
		o.Logger.Info("pruned deploy", "site", name, "deploy", id, "reason", reason,
			"objects", del.Objects, "dry_run", o.DryRun)
		out = append(out, del)
	}
	return out, nil
}

func inspect(ctx context.Context, b *blob.Bucket, name, id string) (*deploy, error) {
	d := &deploy{id: id}
	it := b.List(&blob.ListOptions{Prefix: site.DeployPrefix(name, id)})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		d.keys = append(d.keys, obj.Key)
		if obj.ModTime.After(d.newest) {
			d.newest = obj.ModTime
		}
	}
	if d.newest.IsZero() {
		// no objects carried a time: fall back to the id's
		t, err := site.DeployTime(id)
		if err != nil {
			return nil, err
		}
		d.newest = t
	}
	return d, nil
}

func deleteKeys(ctx context.Context, b *blob.Bucket, keys []string) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(16)
	for _, k := range keys {
		g.Go(func() error { return b.Delete(gctx, k) })
	}
	return g.Wait()
}
