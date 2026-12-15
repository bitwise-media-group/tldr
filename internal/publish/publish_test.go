// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package publish

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/site"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<h1>hi</h1>", "404.html": "nf", "assets/app.js": "js", "img/logo.svg": "<svg/>",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a symlink is skipped, never followed out of the tree
	_ = os.Symlink("/etc/passwd", filepath.Join(dir, "passwd"))

	ctx := context.Background()
	b := memblob.OpenBucket(nil)
	at := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	res, err := Run(ctx, Options{
		Bucket: b, Site: "docs", Dir: dir, Title: "Docs", Commit: "deadbeefcafe",
		Now: func() time.Time { return at },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Deploy != "20260203040506-deadbee" || res.Files != 4 {
		t.Errorf("result = %+v", res)
	}
	prefix := site.DeployPrefix("docs", res.Deploy)
	for key, ct := range map[string]string{
		"index.html":    "text/html; charset=utf-8",
		"assets/app.js": "text/javascript; charset=utf-8",
		"img/logo.svg":  "image/svg+xml",
	} {
		a, err := b.Attributes(ctx, prefix+key)
		if err != nil || a.ContentType != ct {
			t.Errorf("%s: %v %v, want %s", key, a, err, ct)
		}
	}
	if ok, _ := b.Exists(ctx, prefix+"passwd"); ok {
		t.Error("symlink uploaded")
	}
	m, err := site.ReadMeta(ctx, b, "docs")
	if err != nil || m.Deploy != res.Deploy || m.Title != "Docs" || !m.Updated.Equal(at) {
		t.Errorf("site.json = %+v, %v", m, err)
	}
}

func TestRunRejects(t *testing.T) {
	ctx := context.Background()
	b := memblob.OpenBucket(nil)
	empty := t.TempDir()
	if _, err := Run(ctx, Options{Bucket: b, Site: "_x", Dir: empty}); err == nil {
		t.Error("reserved site name accepted")
	}
	if _, err := Run(ctx, Options{Bucket: b, Site: "docs", Dir: empty}); err == nil {
		t.Error("a directory with no index.html accepted")
	}
	if ok, _ := b.Exists(ctx, site.MetaKey("docs")); ok {
		t.Error("a failed publish wrote a pointer")
	}
}

func TestReadProject(t *testing.T) {
	f := filepath.Join(t.TempDir(), "zensical.toml")
	_ = os.WriteFile(f, []byte(`[project]
site_name = "github-arc-app-manifests"
site_description = "Runners."
repo_url = "https://github.com/bitwise-media-group/github-arc-app-manifests"
nav = [{ "Home" = "index.md" }]
`), 0o644)
	p, err := ReadProject(f)
	if err != nil || p.SiteName != "github-arc-app-manifests" || p.SiteDescription != "Runners." || p.RepoURL == "" {
		t.Errorf("ReadProject = %+v, %v", p, err)
	}
	if p, err := ReadProject(filepath.Join(t.TempDir(), "none.toml")); err != nil || p != (Project{}) {
		t.Errorf("missing file = %+v, %v", p, err)
	}
}
