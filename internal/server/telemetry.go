// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/bitwise-media-group/tldr/internal/auth"
	"github.com/bitwise-media-group/tldr/internal/telemetry"
)

// metrics are the server's own instruments, beside otelhttp's http.server.*
// and gocloud's per-call bucket metrics.
type metrics struct {
	// lookups counts cache lookups by kind (pointer, index, gzip) and
	// result (hit, miss, and for gzip busy): a miss is what may cost a
	// bucket read.
	lookups metric.Int64Counter
	// refresh is how long an index rebuild takes: a list plus a read per
	// expired pointer.
	refresh metric.Float64Histogram
	// sites is the size of the last index, observed.
	sites atomic.Int64
}

func newMetrics() *metrics {
	meter := otel.Meter(telemetry.Scope + "/internal/server")
	m := &metrics{}
	// Instrument creation only fails on an invalid name; the no-op ones
	// returned alongside keep the server running regardless.
	m.lookups, _ = meter.Int64Counter("tldr.cache.lookups",
		metric.WithDescription("Pointer, index and gzipped-file cache lookups, by kind and result."),
		metric.WithUnit("{lookup}"))
	m.refresh, _ = meter.Float64Histogram("tldr.index.refresh.duration",
		metric.WithDescription("How long an index rebuild (a list and the expired pointers' reads) takes."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60))
	_, _ = meter.Int64ObservableGauge("tldr.sites",
		metric.WithDescription("Published sites in the last index."),
		metric.WithUnit("{site}"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(m.sites.Load())
			return nil
		}))
	return m
}

func outcome(err error) attribute.KeyValue {
	if err != nil {
		return attribute.String("outcome", "error")
	}
	return attribute.String("outcome", "ok")
}

// Handler is the Server instrumented with OpenTelemetry: a span per request
// named for its route (GET /{site}/*), and the http.server.* metrics with
// http.route set. The probes are measured but not traced: the kubelet would
// fill the trace store with them.
func (s *Server) Handler() http.Handler {
	return otelhttp.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt := Route(r.URL.Path)
		if l, ok := otelhttp.LabelerFromContext(r.Context()); ok {
			l.Add(semconv.HTTPRoute(rt))
		}
		trace.SpanFromContext(r.Context()).SetAttributes(semconv.HTTPRoute(rt))
		s.ServeHTTP(w, r)
	}), "tldr",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + Route(r.URL.Path)
		}),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.URL.Path != healthzPath && r.URL.Path != readyzPath
		}),
	)
}

// Route is the low-cardinality route a path falls under: a span name and
// the http.route attribute, never the site or the page.
func Route(p string) string {
	switch {
	case p == "/", p == sitesPath, p == healthzPath, p == readyzPath, auth.Handles(p):
		return p
	case strings.HasPrefix(p, deploysPrefix) && strings.HasSuffix(p, deploysSuffix):
		return deploysPrefix + "{site}" + deploysSuffix
	case strings.HasPrefix(p, "/_/"):
		return "/_/*"
	case strings.Count(p, "/") == 1:
		return "/{site}"
	default:
		return "/{site}/*"
	}
}

// annotate records what a request resolved to on its span.
func annotate(ctx context.Context, kv ...attribute.KeyValue) {
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(kv...)
	}
}

// canceled reports whether err is the client going away.
func canceled(err error) bool { return errors.Is(err, context.Canceled) }
