// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Command tldr serves, publishes and prunes the documentation sites in a
// bucket. See `tldr --help`.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gocloud.dev/blob"

	// The bucket URL schemes tldr opens: gs:// (ADC: direct Workload
	// Identity on GKE), s3:// (the default AWS chain: Pod Identity on EKS),
	// file:// and mem:// (local runs and tests).
	_ "gocloud.dev/blob/fileblob"
	_ "gocloud.dev/blob/gcsblob"
	_ "gocloud.dev/blob/memblob"
	_ "gocloud.dev/blob/s3blob"

	"github.com/bitwise-media-group/tldr/internal/telemetry"
	"github.com/bitwise-media-group/tldr/internal/version"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd, tel := root()
	err := cmd.ExecuteContext(ctx)
	if t := *tel; t != nil {
		// Flush on the way out, failure or not: a publish or cleanup that
		// fails is the run most worth a trace. Bounded, so an unreachable
		// collector cannot hold the process.
		flush, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if serr := t.Shutdown(flush); serr != nil {
			fmt.Fprintln(os.Stderr, "tldr: telemetry:", serr)
		}
		cancel()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tldr:", err)
		os.Exit(1)
	}
}

// root builds the command tree. The second result is filled in once a
// subcommand starts and its telemetry is set up, for main to flush.
func root() (*cobra.Command, **telemetry.Telemetry) {
	var (
		logLevel string
		tel      *telemetry.Telemetry
	)
	cmd := &cobra.Command{
		Use:   "tldr",
		Short: "Serve, publish and prune documentation sites in a bucket",
		Long: `tldr hosts static documentation sites from a GCS or S3 bucket with GitHub
Pages semantics, behind an OIDC sign-in, and lists them all at /.

Layout (shared by every subcommand):
  sites/<site>/deploys/<deploy-id>/**   one upload of a site's tree
  sites/<site>/site.json                which deploy is live (written last)

Telemetry is OpenTelemetry, configured by the standard OTEL_* environment:
an OTLP endpoint (OTEL_EXPORTER_OTLP_ENDPOINT) or OTEL_<SIGNAL>_EXPORTER
turns a signal on; with neither, logs go to stderr only.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			var lvl slog.Level
			if err := lvl.UnmarshalText([]byte(logLevel)); err != nil {
				return fmt.Errorf("--log-level: %w", err)
			}
			t, err := telemetry.Setup(c.Context(), telemetry.Config{
				Command: c.Name(), Version: version.Version, Level: lvl,
			})
			if err != nil {
				return err
			}
			tel = t
			slog.SetDefault(t.Logger)
			return nil
		},
	}
	cmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn, error")
	cmd.AddCommand(serveCmd(), publishCmd(), cleanupCmd(), versionCmd())
	return cmd, &tel
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the build version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "tldr %s (%s, built %s)\n", version.Version, version.Commit, version.BuildDate)
		},
	}
}

// openBucket opens a bucket URL: gs://<bucket>, s3://<bucket>?region=<r>,
// file:///<dir>, mem://.
func openBucket(ctx context.Context, url string) (*blob.Bucket, error) {
	if url == "" {
		return nil, fmt.Errorf("--bucket is required")
	}
	b, err := blob.OpenBucket(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("open bucket %s: %w", url, err)
	}
	return b, nil
}

// splitList splits a comma-separated flag, dropping empty entries, so an
// empty value is an empty list.
func splitList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
