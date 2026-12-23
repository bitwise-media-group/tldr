// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package publish

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/driver"
	"gocloud.dev/blob/memblob"
	"gocloud.dev/gcerrors"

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
site_url = "https://oss.bitwisemedia.uk/github-arc-app-manifests/"
repo_url = "https://github.com/bitwise-media-group/github-arc-app-manifests"
repo_name = "bitwise-media-group/github-arc-app-manifests"
nav = [{ "Home" = "index.md" }]
`), 0o644)
	p, err := ReadProject(f)
	if err != nil || p.SiteName != "github-arc-app-manifests" || p.SiteDescription != "Runners." || p.RepoURL == "" ||
		p.SiteURL != "https://oss.bitwisemedia.uk/github-arc-app-manifests/" ||
		p.RepoName != "bitwise-media-group/github-arc-app-manifests" {
		t.Errorf("ReadProject = %+v, %v", p, err)
	}
	if p, err := ReadProject(filepath.Join(t.TempDir(), "none.toml")); err != nil || p != (Project{}) {
		t.Errorf("missing file = %+v, %v", p, err)
	}
}

func TestDefaultSite(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    Project
		want string // "" means an error
	}{
		{"site_url first", Project{
			SiteURL: "https://docs.example.com/a/", RepoURL: "https://github.com/acme/b", RepoName: "acme/c",
		}, "a"},
		{"repo_url before repo_name", Project{RepoURL: "https://github.com/acme/b", RepoName: "acme/c"}, "b"},
		{"repo_name", Project{RepoName: "bitwise-media-group/tldr"}, "tldr"},
		{"trailing slash", Project{SiteURL: "https://docs.example.com/my-repo/"}, "my-repo"},
		{"repo_url", Project{RepoURL: "https://github.com/bitwise-media-group/tldr"}, "tldr"},
		{"empty path falls through", Project{
			SiteURL: "https://docs.example.com/", RepoURL: "https://github.com/acme/b",
		}, "b"},
		{"uppercase", Project{RepoURL: "https://github.com/acme/MyRepo"}, "myrepo"},
		{".git suffix", Project{RepoURL: "https://github.com/acme/x.git"}, "x"},
		{"scp-style remote", Project{RepoURL: "git@github.com:acme/x.git"}, "x"},
		{"invalid falls through", Project{SiteURL: "https://docs.example.com/_x/", RepoName: "acme/ok"}, "ok"},
		{"nothing set", Project{}, ""},
		{"every key invalid", Project{
			SiteURL: "https://docs.example.com/", RepoURL: "https://github.com/acme/_x", RepoName: "acme/-y",
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.p.DefaultSite()
			if tc.want == "" {
				if err == nil {
					t.Errorf("DefaultSite() = %q, want an error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("DefaultSite() = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

// expired fails every write, as a bucket does when its credentials have
// expired; the embedded nil Bucket panics on any other call.
type expired struct{ driver.Bucket }

var errExpired = errors.New("ExpiredToken: the security token included in the request is expired")

func (expired) NewTypedWriter(context.Context, string, string, *driver.WriterOptions) (driver.Writer, error) {
	return nil, errExpired
}
func (expired) ErrorCode(error) gcerrors.ErrorCode { return gcerrors.PermissionDenied }
func (expired) ErrorAs(error, any) bool            { return false }
func (expired) Close() error                       { return nil }

// TestRunReportsUploadError checks that a failed upload is what Run reports,
// not the cancellation it causes in the rest of the publish.
func TestRunReportsUploadError(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"index.html", "a/1.html", "b/2.html", "c/3.html"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := blob.NewBucket(expired{})
	// One upload at a time: the first fails and cancels the walk before it
	// reaches the next file.
	_, err := Run(context.Background(), Options{Bucket: b, Site: "docs", Dir: dir, Parallel: 1})
	if !errors.Is(err, errExpired) {
		t.Fatalf("err = %v, want %v", err, errExpired)
	}
}
