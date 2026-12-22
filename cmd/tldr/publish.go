// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/bitwise-media-group/tldr/internal/publish"
)

func publishCmd() *cobra.Command {
	var (
		o                     publish.Options
		bucketURL, configFile string
	)
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Upload a built site as a new deploy and make it live",
		Long: `Upload --dir as a new deploy of --site, then point the site at it. The switch
is a single write of sites/<site>/site.json after every file is uploaded, so
readers never see a half-published site.

--site defaults to the last path segment of site_url, repo_url or repo_name in
--config (./zensical.toml), lowercased; --title, --description and --repo-url
default to its site_name, site_description and repo_url. --commit names the
deploy and defaults to $GITHUB_SHA.`,
		Example: `  tldr publish --bucket gs://ci-tldr --dir site`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			project, err := publish.ReadProject(configFile)
			if err != nil {
				return err
			}
			if o.Site == "" {
				if o.Site, err = project.DefaultSite(); err != nil {
					return fmt.Errorf("--site is required: %s: %w", configFile, err)
				}
			}
			if o.Title == "" {
				o.Title = project.SiteName
			}
			if o.Description == "" {
				o.Description = project.SiteDescription
			}
			if o.RepoURL == "" {
				o.RepoURL = project.RepoURL
			}
			if o.Commit == "" {
				o.Commit = os.Getenv("GITHUB_SHA")
			}
			bucket, err := openBucket(ctx, bucketURL)
			if err != nil {
				return err
			}
			defer func() { _ = bucket.Close() }()
			o.Bucket = bucket
			res, err := publish.Run(ctx, o)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "published %s deploy %s (%d files, %d bytes): /%s/\n",
				o.Site, res.Deploy, res.Files, res.Bytes, o.Site)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&bucketURL, "bucket", "", "bucket URL: gs://<bucket>, s3://<bucket>?region=<region>, file:///<dir>")
	f.StringVar(&o.Site, "site", "", "site name, served at /<site>/ (^[a-z0-9][a-z0-9._-]{0,99}$; "+
		"default: last path segment of site_url, repo_url or repo_name)")
	f.StringVar(&o.Dir, "dir", "site", "the built site's directory")
	f.StringVar(&configFile, "config", "zensical.toml",
		"zensical.toml to read the site, title, description and repo URL from")
	f.StringVar(&o.Title, "title", "", "the index title (default: site_name)")
	f.StringVar(&o.Description, "description", "", "the index description (default: site_description)")
	f.StringVar(&o.RepoURL, "repo-url", "", "the source repository URL (default: repo_url)")
	f.StringVar(&o.Commit, "commit", "", "the commit the site was built from (default: $GITHUB_SHA)")
	f.IntVar(&o.Parallel, "parallel", 16, "concurrent uploads")
	_ = cmd.MarkFlagRequired("bucket")
	return cmd
}
