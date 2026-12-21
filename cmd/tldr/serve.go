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
	"strings"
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
		authMode                                               string
		pointerTTL, sessionTTL                                 time.Duration
		insecureNoAuth                                         bool
		cleanupKeep, gzipCacheMiB                              int
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the bucket's sites, behind an OIDC sign-in or open to readers",
		Long: `Serve every site in the bucket with GitHub Pages semantics, and an index of
them at /. --auth decides who can read:

  required  every page needs an OIDC sign-in (the default)
  optional  anyone reads; the index offers a sign-in, which --allowed-groups
            restricts
  none      anyone who can reach the listener reads; there is no sign-in

With a sign-in, the OIDC client (issuer, clientID, clientSecret) is read from
the files of the Secret mounted at --oidc-dir (the one a DexClient writes, or
any provider's), and the redirect URI is <--external-url>/_/auth/callback.
--auth=none reads no client: use it only where the network already decides
who can connect (a zero-trust proxy in front, a private network).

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
			if insecureNoAuth {
				if err := loopbackOnly(listen); err != nil {
					return err
				}
				authMode = authNone
			}
			authn, anonymous, err := newAuthenticator(authMode, oidcDir, allowedGroups, externalURL, sessionTTL, log)
			if err != nil {
				return err
			}
			bucket, err := openBucket(ctx, bucketURL)
			if err != nil {
				return err
			}
			defer func() { _ = bucket.Close() }()

			srv := &http.Server{
				Addr: listen,
				Handler: server.New(server.Options{
					Bucket: bucket, BucketURL: bucketURL, CleanupKeep: cleanupKeep,
					Auth: authn, Anonymous: anonymous, PointerTTL: pointerTTL, GzipCache: int64(gzipCacheMiB) << 20, Logger: log,
				}).Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       120 * time.Second,
			}
			errc := make(chan error, 1)
			go func() { errc <- srv.ListenAndServe() }()
			log.Info("serving", slog.String("addr", listen), slog.String("version", version.Version),
				slog.String("auth", authMode))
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
	f.StringVar(&authMode, "auth", authRequired,
		"who can read: required (every page needs a sign-in), optional (anyone reads, sign-in is offered) "+
			"or none (no sign-in; only behind a network that controls access)")
	f.StringVar(&oidcDir, "oidc-dir", "/etc/tldr/oidc",
		"directory holding the OIDC client's issuer, clientID and clientSecret files")
	f.StringVar(&allowedGroups, "allowed-groups", "",
		"comma-separated groups allowed to sign in; empty allows every user the provider signs in. "+
			"Not with --auth=none")
	f.DurationVar(&pointerTTL, "pointer-ttl", 30*time.Second, "how long site.json and the index are cached")
	f.IntVar(&gzipCacheMiB, "gzip-cache", 32,
		"MiB of memory for site files kept gzipped, compressed once and served to browsers that accept gzip; "+
			"0 serves them as stored")
	f.DurationVar(&sessionTTL, "session-ttl", time.Hour, "how long a sign-in lasts")
	f.IntVar(&cleanupKeep, "cleanup-keep", 3,
		"the --keep tldr cleanup runs with, so the index's deploy history can say what it deletes; "+
			"-1 when cleanup runs some other way")
	f.BoolVar(&insecureNoAuth, "insecure-no-auth", false,
		"--auth=none for development: requires a loopback --listen")
	cmd.MarkFlagsMutuallyExclusive("auth", "insecure-no-auth")
	return cmd
}

// The --auth modes.
const (
	authRequired = "required"
	authOptional = "optional"
	authNone     = "none"
)

// newAuthenticator builds the Authenticator for an --auth mode, and whether
// the server lets readers in without a session. none returns no
// Authenticator and never reads oidcDir.
func newAuthenticator(mode, oidcDir, allowedGroups, externalURL string, sessionTTL time.Duration,
	log *slog.Logger) (*auth.Authenticator, bool, error) {
	switch mode {
	case authRequired, authOptional:
	case authNone:
		if len(splitList(allowedGroups)) > 0 {
			return nil, false, errors.New("--allowed-groups needs sign-in; it has no effect with --auth=none")
		}
		log.Warn("serving WITHOUT sign-in (--auth=none): anyone who can reach the listener can read every site")
		return nil, true, nil
	default:
		return nil, false, fmt.Errorf("--auth %q: want one of %s", mode,
			strings.Join([]string{authRequired, authOptional, authNone}, ", "))
	}
	cfg, err := auth.ConfigFromDir(oidcDir)
	if err != nil {
		return nil, false, fmt.Errorf("read the OIDC client from --oidc-dir: %w", err)
	}
	cfg.ExternalURL = externalURL
	cfg.AllowedGroups = splitList(allowedGroups)
	cfg.SessionTTL = sessionTTL
	cfg.Logger = log
	// Discovery and the code exchange show up in the trace of the request
	// that made them.
	cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)}
	authn, err := auth.New(cfg)
	if err != nil {
		return nil, false, err
	}
	return authn, mode == authOptional, nil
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
