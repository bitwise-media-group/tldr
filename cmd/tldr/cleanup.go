// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/bitwise-media-group/tldr/internal/cleanup"
)

func cleanupCmd() *cobra.Command {
	var (
		o         cleanup.Options
		bucketURL string
	)
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Prune superseded and abandoned deploys",
		Long: `Delete deploys that can no longer be served:

  - for a site with a site.json: every deploy but the live one and the newest
    --keep others, once it is --min-age old;
  - for a site without one: every deploy, once it is --abandoned-after old.

A deploy's age is its newest object's, so an upload in flight is never
removed. --dry-run reports what would be deleted.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			bucket, err := openBucket(ctx, bucketURL)
			if err != nil {
				return err
			}
			defer func() { _ = bucket.Close() }()
			o.Bucket = bucket
			o.Logger = slog.Default()
			dels, err := cleanup.Run(ctx, o)
			objects := 0
			for _, d := range dels {
				objects += d.Objects
			}
			verb := "deleted"
			if o.DryRun {
				verb = "would delete"
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %d deploys (%d objects)\n", verb, len(dels), objects)
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&bucketURL, "bucket", "", "bucket URL: gs://<bucket>, s3://<bucket>?region=<region>, file:///<dir>")
	f.IntVar(&o.Keep, "keep", 3, "deploys to keep per site beside the live one")
	f.DurationVar(&o.MinAge, "min-age", time.Hour, "never delete a deploy younger than this")
	f.DurationVar(&o.AbandonedAfter, "abandoned-after", 7*24*time.Hour,
		"delete the deploys of a site with no site.json after this")
	f.BoolVar(&o.DryRun, "dry-run", false, "report what would be deleted without deleting")
	_ = cmd.MarkFlagRequired("bucket")
	return cmd
}
