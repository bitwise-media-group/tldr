// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bitwise-media-group/tldr/internal/auth"
	"github.com/bitwise-media-group/tldr/internal/server"
	"github.com/bitwise-media-group/tldr/internal/version"
)

func serveCmd() *cobra.Command {
	var (
		listen, bucketURL, externalURL, oidcDir, allowedGroups string
		pointerTTL, sessionTTL                                 time.Duration
		insecureNoAuth                                         bool
		cleanupKeep, gzipCacheMiB                              int
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the bucket's sites behind an OIDC sign-in",
		Long: `Serve every site in the bucket with GitHub Pages semantics, and an index of
them at /. Every page needs an OIDC sign-in: the client (issuer, clientID,
clientSecret) is read from the files of the Secret mounted at --oidc-dir
(the one a DexClient writes, or any provider's), and the redirect URI is
<--external-url>/_/auth/callback.

/_/healthz and /_/readyz (the bucket is reachable) are unauthenticated.

Browsers that accept gzip get the index and the sites' text files (HTML, CSS,
JavaScript, JSON, XML, SVG) gzipped. Each file is compressed once per
replica and kept in --gzip-cache MiB of memory.

Every request is traced and measured (http.server.*) once an OTLP endpoint
or exporter is configured: see tldr --help.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			log := slog.Default()
			bucket, err := openBucket(ctx, bucketURL)
			if err != nil {
				return err
			}
			defer func() { _ = bucket.Close() }()

			var authn *auth.Authenticator
			if insecureNoAuth {
				if err := loopbackOnly(listen); err != nil {
					return err
				}
				log.Warn("serving WITHOUT authentication (--insecure-no-auth); development only")
			} else {
				cfg, err := auth.ConfigFromDir(oidcDir)
				if err != nil {
					return fmt.Errorf("read the OIDC client from --oidc-dir: %w", err)
				}
				cfg.ExternalURL = externalURL
				cfg.AllowedGroups = splitList(allowedGroups)
				cfg.SessionTTL = sessionTTL
				cfg.Logger = log
				// Discovery and the code exchange show up in the trace of the
				// request that made them.
				cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)}
				if authn, err = auth.New(cfg); err != nil {
					return err
				}
			}

			srv := &http.Server{
				Addr: listen,
				Handler: server.New(server.Options{
					Bucket: bucket, BucketURL: bucketURL, CleanupKeep: cleanupKeep,
					Auth: authn, PointerTTL: pointerTTL, GzipCache: int64(gzipCacheMiB) << 20, Logger: log,
				}).Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       120 * time.Second,
			}
			errc := make(chan error, 1)
			go func() { errc <- srv.ListenAndServe() }()
			log.Info("serving", slog.String("addr", listen), slog.String("version", version.Version),
				slog.Bool("auth", authn != nil))
			select {
			case err := <-errc:
				return err
			case <-ctx.Done():
			}
			shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&listen, "listen", ":8080", "listen address")
	f.StringVar(&bucketURL, "bucket", "", "bucket URL: gs://<bucket>, s3://<bucket>?region=<region>, file:///<dir>")
	f.StringVar(&externalURL, "external-url", "", "the origin users reach tldr at, e.g. https://oss.example.com")
	f.StringVar(&oidcDir, "oidc-dir", "/etc/tldr/oidc",
		"directory holding the OIDC client's issuer, clientID and clientSecret files")
	f.StringVar(&allowedGroups, "allowed-groups", "",
		"comma-separated groups allowed to sign in; empty allows every signed-in user")
	f.DurationVar(&pointerTTL, "pointer-ttl", 30*time.Second, "how long site.json and the index are cached")
	f.IntVar(&gzipCacheMiB, "gzip-cache", 32,
		"MiB of memory for site files kept gzipped, compressed once and served to browsers that accept gzip; "+
			"0 serves them as stored")
	f.DurationVar(&sessionTTL, "session-ttl", time.Hour, "how long a sign-in lasts")
	f.IntVar(&cleanupKeep, "cleanup-keep", 3,
		"the --keep tldr cleanup runs with, so the index's deploy history can say what it deletes; "+
			"-1 when cleanup runs some other way")
	f.BoolVar(&insecureNoAuth, "insecure-no-auth", false,
		"serve without authentication (development only; requires a loopback --listen)")
	return cmd
}

// loopbackOnly refuses --insecure-no-auth on anything but a loopback
// listener, so the flag can never expose the bucket on a pod network.
func loopbackOnly(listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("--listen %q: %w", listen, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("--insecure-no-auth requires a loopback --listen (127.0.0.1:<port>), not %q", listen)
}
