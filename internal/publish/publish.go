// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package publish uploads a built site as a new deploy and then points the
// site at it. The pointer (site.json) is written only after every file of the
// deploy is in the bucket, so readers switch from the old deploy to the new
// one in a single write; a publish that fails part-way leaves the old deploy
// live and an orphaned deploy that cleanup removes.
package publish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BurntSushi/toml"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gocloud.dev/blob"
	"golang.org/x/sync/errgroup"

	"github.com/bitwise-media-group/tldr/internal/content"
	"github.com/bitwise-media-group/tldr/internal/site"
)

// Options configures one publish.
type Options struct {
	Bucket *blob.Bucket
	// Site is the site name (the first path segment it is served under).
	Site string
	// Dir is the built site's root (zensical's site/).
	Dir string
	// Title, Description and RepoURL are what the index lists.
	Title       string
	Description string
	RepoURL     string
	// Commit names the deploy (shortened to 7 characters).
	Commit string
	// Parallel bounds concurrent uploads.
	Parallel int
	// Now is the clock (tests).
	Now func() time.Time
}

// Result describes a finished publish.
type Result struct {
	Deploy string
	Files  int64
	Bytes  int64
}

var tracer = otel.Tracer("github.com/bitwise-media-group/tldr/internal/publish")

// Run uploads opts.Dir as a new deploy and points opts.Site at it.
func Run(ctx context.Context, opts Options) (res *Result, err error) {
	ctx, span := tracer.Start(ctx, "publish", trace.WithAttributes(attribute.String("tldr.site", opts.Site)))
	defer func() {
		if res != nil {
			span.SetAttributes(attribute.String("tldr.deploy", res.Deploy),
				attribute.Int64("tldr.publish.files", res.Files), attribute.Int64("tldr.publish.bytes", res.Bytes))
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	return run(ctx, opts)
}

func run(ctx context.Context, opts Options) (*Result, error) {
	if err := site.ValidName(opts.Site); err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Parallel <= 0 {
		opts.Parallel = 16
	}
	if opts.Title == "" {
		opts.Title = opts.Site
	}
	info, err := os.Stat(opts.Dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", opts.Dir)
	}
	if _, err := os.Stat(filepath.Join(opts.Dir, "index.html")); err != nil {
		return nil, fmt.Errorf("%s has no index.html: is it a built site?", opts.Dir)
	}
	now := opts.Now()
	id, err := site.NewDeployID(now, opts.Commit)
	if err != nil {
		return nil, err
	}
	prefix := site.DeployPrefix(opts.Site, id)

	res := &Result{Deploy: id}
	if res.Files, res.Bytes, err = uploadTree(ctx, opts, prefix); err != nil {
		return nil, err
	}

	meta := &site.Meta{
		Deploy:      id,
		Title:       opts.Title,
		Description: opts.Description,
		RepoURL:     opts.RepoURL,
		Updated:     now.UTC().Truncate(time.Second),
	}
	if err := site.WriteMeta(ctx, opts.Bucket, opts.Site, meta); err != nil {
		return nil, fmt.Errorf("point %s at %s: %w", opts.Site, id, err)
	}
	return res, nil
}

// uploadTree uploads every regular file under opts.Dir to prefix, returning
// how many files and bytes it uploaded.
func uploadTree(ctx context.Context, opts Options, prefix string) (int64, int64, error) {
	var files, size atomic.Int64
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Parallel)
	err := filepath.WalkDir(opts.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if gctx.Err() != nil {
			// An upload failed or ctx is done: stop, and let g.Wait or
			// ctx.Err below report why, not this walk's bare "context
			// canceled", which would hide the upload's own error (expired
			// credentials, say).
			return filepath.SkipAll
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil // symlinks and devices are never part of a built site
		}
		rel, err := filepath.Rel(opts.Dir, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if strings.HasPrefix(key, "../") {
			return fmt.Errorf("%s escapes %s", p, opts.Dir)
		}
		g.Go(func() error {
			n, err := upload(gctx, opts.Bucket, p, prefix+key)
			if err != nil {
				return fmt.Errorf("upload %s: %w", key, err)
			}
			files.Add(1)
			size.Add(n)
			return nil
		})
		return nil
	})
	if werr := g.Wait(); werr != nil && err == nil {
		err = werr
	}
	if err == nil {
		err = ctx.Err() // canceled with no upload in flight: never point at a partial deploy
	}
	if err != nil {
		return 0, 0, err
	}
	return files.Load(), size.Load(), nil
}

func upload(ctx context.Context, b *blob.Bucket, file, key string) (int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	ct := content.TypeOf(key)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w, err := b.NewWriter(ctx, key, &blob.WriterOptions{ContentType: ct})
	if err != nil {
		return 0, err
	}
	n, err := w.ReadFrom(f)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// Project is what publish reads from a zensical.toml (or the mkdocs-style
// [project] table it carries) to describe the site.
type Project struct {
	SiteName        string `toml:"site_name"`
	SiteDescription string `toml:"site_description"`
	SiteURL         string `toml:"site_url"`
	RepoURL         string `toml:"repo_url"`
	RepoName        string `toml:"repo_name"`
}

// DefaultSite derives a site name from the project: the lowercased last path
// segment of the first of site_url, repo_url and repo_name that gives a valid
// one. A key that is empty or gives an invalid name (a site_url served at the
// root, say) falls through to the next.
func (p Project) DefaultSite() (string, error) {
	for _, s := range []string{p.SiteURL, p.RepoURL, p.RepoName} {
		if name := lastSegment(s); name != "" && site.ValidName(name) == nil {
			return name, nil
		}
	}
	return "", errors.New("no valid site name in site_url, repo_url or repo_name")
}

// lastSegment returns the lowercased last path segment of s, a URL, an
// scp-style git remote (git@host:owner/repo.git) or an owner/repo name,
// without a trailing .git.
func lastSegment(s string) string {
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		s = u.Path
	}
	s = strings.TrimRight(s, "/")
	s = s[strings.LastIndexAny(s, "/:")+1:]
	return strings.ToLower(strings.TrimSuffix(s, ".git"))
}

// ReadProject reads the [project] table of a zensical.toml. A missing file is
// not an error: it returns an empty Project.
func ReadProject(file string) (Project, error) {
	var doc struct {
		Project Project `toml:"project"`
	}
	_, err := toml.DecodeFile(file, &doc)
	if errors.Is(err, fs.ErrNotExist) {
		return Project{}, nil
	}
	if err != nil {
		return Project{}, fmt.Errorf("read %s: %w", file, err)
	}
	return doc.Project, nil
}
