// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package site is the bucket layout every tldr subcommand shares - the
// contract between publish (which writes it), serve (which reads it) and
// cleanup (which prunes it):
//
//	sites/<site>/deploys/<deploy-id>/**   one immutable upload of a site's tree
//	sites/<site>/site.json                the pointer: which deploy is live, plus
//	                                      the title and description the index lists
//
// A deploy id is <UTC yyyymmddhhmmss>-<commit, at most 40 [0-9a-z]>, so ids
// sort by upload time. publish uploads a whole deploy before it writes
// site.json, and a single object write is atomic on every backend, so a reader
// sees either the old deploy or the new one, never a mix.
package site

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
)

const (
	// Root is the prefix every site lives under.
	Root = "sites/"
	// MetaFile is the pointer object's name inside a site's prefix.
	MetaFile = "site.json"
	// idTime is the deploy id's timestamp layout.
	idTime = "20060102150405"
)

var (
	nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)
	idRE   = regexp.MustCompile(`^([0-9]{14})-([0-9a-z]{1,40})$`)
	shaRE  = regexp.MustCompile(`^[0-9a-z]+$`)
)

// ValidName reports whether name may be a site: a lowercase DNS-ish label
// that the server's routing can never confuse with its own paths. "_" and
// every name starting with it are reserved for the server (/_/healthz,
// /_/auth/...), which the leading [a-z0-9] already excludes.
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("site name %q must match %s", name, nameRE)
	}
	return nil
}

// NewDeployID mints the id of a deploy uploaded at t from commit. The commit
// is shortened to 7 characters; an empty one (a local publish) becomes
// "local".
func NewDeployID(t time.Time, commit string) (string, error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if commit == "" {
		commit = "local"
	}
	if !shaRE.MatchString(commit) {
		return "", fmt.Errorf("commit %q must be [0-9a-z]+", commit)
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}
	return t.UTC().Format(idTime) + "-" + commit, nil
}

// DeployTime parses the upload time out of a deploy id.
func DeployTime(id string) (time.Time, error) {
	m := idRE.FindStringSubmatch(id)
	if m == nil {
		return time.Time{}, fmt.Errorf("deploy id %q must match %s", id, idRE)
	}
	return time.Parse(idTime, m[1])
}

// ValidDeployID reports whether id has the deploy id shape.
func ValidDeployID(id string) bool { return idRE.MatchString(id) }

// Prefix is the prefix of everything a site owns.
func Prefix(name string) string { return Root + name + "/" }

// DeploysPrefix is the prefix every deploy of a site lives under.
func DeploysPrefix(name string) string { return Prefix(name) + "deploys/" }

// DeployPrefix is the prefix of one deploy's tree.
func DeployPrefix(name, id string) string { return DeploysPrefix(name) + id + "/" }

// MetaKey is the key of a site's pointer.
func MetaKey(name string) string { return Prefix(name) + MetaFile }

// Meta is site.json: the live deploy and what the index shows for it.
type Meta struct {
	Deploy      string    `json:"deploy"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	RepoURL     string    `json:"repo_url,omitempty"`
	Updated     time.Time `json:"updated"`
}

// ErrNoSite is returned by ReadMeta for a site with no pointer: never
// published, or abandoned mid-way through its first publish.
var ErrNoSite = errors.New("site has no site.json")

// ReadMeta reads a site's pointer. A missing pointer is ErrNoSite.
func ReadMeta(ctx context.Context, b *blob.Bucket, name string) (*Meta, error) {
	data, err := b.ReadAll(ctx, MetaKey(name))
	if err != nil {
		if gcerrors.Code(err) == gcerrors.NotFound {
			return nil, ErrNoSite
		}
		return nil, fmt.Errorf("read %s: %w", MetaKey(name), err)
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode %s: %w", MetaKey(name), err)
	}
	if !ValidDeployID(m.Deploy) {
		return nil, fmt.Errorf("%s: deploy %q is not a deploy id", MetaKey(name), m.Deploy)
	}
	if m.Title == "" {
		m.Title = name
	}
	return &m, nil
}

// WriteMeta points a site at a deploy. It is the last write of a publish.
func WriteMeta(ctx context.Context, b *blob.Bucket, name string, m *Meta) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return b.WriteAll(ctx, MetaKey(name), data, &blob.WriterOptions{
		ContentType:  "application/json",
		CacheControl: "no-cache",
	})
}

// ListSites returns every site name with anything under sites/, sorted.
// Prefixes that are not valid names (written by hand) are skipped.
func ListSites(ctx context.Context, b *blob.Bucket) ([]string, error) {
	return listDirs(ctx, b, Root, func(n string) bool { return ValidName(n) == nil })
}

// ListDeploys returns a site's deploy ids, oldest first. Prefixes that are not
// deploy ids are skipped.
func ListDeploys(ctx context.Context, b *blob.Bucket, name string) ([]string, error) {
	return listDirs(ctx, b, DeploysPrefix(name), ValidDeployID)
}

func listDirs(ctx context.Context, b *blob.Bucket, prefix string, keep func(string) bool) ([]string, error) {
	var out []string
	err := List(ctx, b, &blob.ListOptions{Prefix: prefix, Delimiter: "/"}, func(obj *blob.ListObject) error {
		if !obj.IsDir {
			return nil
		}
		name := strings.TrimSuffix(strings.TrimPrefix(obj.Key, prefix), "/")
		if keep(name) {
			out = append(out, name)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", prefix, err)
	}
	sort.Strings(out)
	return out, nil
}

// listPageSize is the most a backend returns in one list call: 1000 on GCS
// and S3 alike.
const listPageSize = 1000

// List calls fn for every object (or, with a delimiter, directory) under
// opts, a page at a time. Use it rather than Bucket.List: the Go CDK traces
// and measures ListPage, one span and one gocloud.dev/blob/latency count per
// call billed, but not the iterator's pages.
func List(ctx context.Context, b *blob.Bucket, opts *blob.ListOptions, fn func(*blob.ListObject) error) error {
	token := blob.FirstPageToken
	for {
		objs, next, err := b.ListPage(ctx, token, listPageSize, opts)
		if err != nil {
			return err
		}
		for _, o := range objs {
			if err := fn(o); err != nil {
				return err
			}
		}
		if len(next) == 0 {
			return nil
		}
		token = next
	}
}
