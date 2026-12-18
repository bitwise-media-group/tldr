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
	"log/slog"
	"sort"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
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

var tracer = otel.Tracer("github.com/bitwise-media-group/tldr/internal/cleanup")

// Run prunes every site in the bucket.
func Run(ctx context.Context, o Options) (dels []Deletion, err error) {
	ctx, span := tracer.Start(ctx, "cleanup", trace.WithAttributes(
		attribute.Int("tldr.cleanup.keep", o.Keep), attribute.Bool("tldr.cleanup.dry_run", o.DryRun)))
	defer func() { end(span, err, attribute.Int("tldr.cleanup.deletions", len(dels))) }()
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
		dels, err := pruneSiteTraced(ctx, o, name)
		if err != nil {
			return out, fmt.Errorf("site %s: %w", name, err)
		}
		out = append(out, dels...)
	}
	return out, nil
}

func pruneSiteTraced(ctx context.Context, o Options, name string) (dels []Deletion, err error) {
	ctx, span := tracer.Start(ctx, "cleanup site", trace.WithAttributes(attribute.String("tldr.site", name)))
	defer func() { end(span, err, attribute.Int("tldr.cleanup.deletions", len(dels))) }()
	return pruneSite(ctx, o, name)
}

// end closes a span with the result of the work it covered.
func end(span trace.Span, err error, kv ...attribute.KeyValue) {
	span.SetAttributes(kv...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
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
		o.Logger.WarnContext(ctx, "skipping site with unreadable site.json",
			slog.String("site", name), slog.Any("err", err))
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
			o.Logger.DebugContext(ctx, "keeping young deploy", slog.String("site", name), slog.String("deploy", id),
				slog.Duration("age", age), slog.String("reason", reason))
			continue
		}
		del := Deletion{Site: name, Deploy: id, Reason: reason, Objects: len(d.keys)}
		if !o.DryRun {
			if err := deleteKeys(ctx, o.Bucket, d.keys); err != nil {
				return out, fmt.Errorf("delete deploy %s: %w", id, err)
			}
		}
		o.Logger.InfoContext(ctx, "pruned deploy", slog.String("site", name), slog.String("deploy", id),
			slog.String("reason", reason), slog.Int("objects", del.Objects), slog.Bool("dry_run", o.DryRun))
		out = append(out, del)
	}
	return out, nil
}

func inspect(ctx context.Context, b *blob.Bucket, name, id string) (*deploy, error) {
	d := &deploy{id: id}
	err := site.List(ctx, b, &blob.ListOptions{Prefix: site.DeployPrefix(name, id)}, func(obj *blob.ListObject) error {
		d.keys = append(d.keys, obj.Key)
		if obj.ModTime.After(d.newest) {
			d.newest = obj.ModTime
		}
		return nil
	})
	if err != nil {
		return nil, err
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
