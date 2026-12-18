// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package telemetry_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/bitwise-media-group/tldr/internal/server"
	"github.com/bitwise-media-group/tldr/internal/site"
	"github.com/bitwise-media-group/tldr/internal/telemetry"
)

// TestPrometheusEndToEnd runs the whole metrics pipeline as the chart's
// telemetry.prometheus sets it up: bucket calls and requests through the
// instrumented server, then a scrape. It pins the metric names the docs
// (and anyone's dashboards) use.
func TestPrometheusEndToEnd(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback listener: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_TRACES_EXPORTER", "OTEL_LOGS_EXPORTER", "OTEL_SDK_DISABLED",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("OTEL_METRICS_EXPORTER", "prometheus")
	t.Setenv("OTEL_EXPORTER_PROMETHEUS_HOST", "127.0.0.1")
	t.Setenv("OTEL_EXPORTER_PROMETHEUS_PORT", strconv.Itoa(port))

	ctx := context.Background()
	tel, err := telemetry.Setup(ctx, telemetry.Config{Command: "serve", Version: "test", Level: slog.LevelInfo,
		Stderr: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tel.Shutdown(ctx) }()
	if !tel.Metrics || tel.Traces || tel.Logs {
		t.Fatalf("signals: %+v", tel)
	}

	b := memblob.OpenBucket(nil)
	defer func() { _ = b.Close() }()
	id := "20260101000000-abc1234"
	if err := b.WriteAll(ctx, site.DeployPrefix("docs", id)+"index.html", []byte("hi"), nil); err != nil {
		t.Fatal(err)
	}
	if err := site.WriteMeta(ctx, b, "docs", &site.Meta{Deploy: id}); err != nil {
		t.Fatal(err)
	}
	h := server.New(server.Options{Bucket: b, PointerTTL: time.Minute}).Handler()
	for _, p := range []string{"/", "/docs/", "/docs/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", p, w.Code)
		}
	}

	body := scrape(t, port)
	for _, want := range []string{
		// Every billed call, lists included (site.List pages through
		// ListPage, which the Go CDK measures; its iterator is not).
		`gocloud_dev_blob_latency_milliseconds_count{gocdk_method="gocloud.dev/blob.ListPage",gocdk_status="OK"`,
		`gocloud_dev_blob_latency_milliseconds_count{gocdk_method="gocloud.dev/blob.Attributes",gocdk_status="OK"`,
		`gocloud_dev_blob_latency_milliseconds_count{gocdk_method="gocloud.dev/blob.NewRangeReader",gocdk_status="OK"`,
		`tldr_cache_lookups`,
		`tldr_index_refresh_duration_seconds`,
		`tldr_sites`,
		`http_server_request_duration_seconds`,
		`http_route="/{site}/*"`,
		`go_goroutine_count`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape lacks %s", want)
		}
	}
	if t.Failed() {
		for line := range strings.SplitSeq(body, "\n") {
			if strings.Contains(line, "gocloud") || strings.Contains(line, "tldr_") || strings.Contains(line, "http_server") {
				t.Log(line)
			}
		}
	}
}

// scrape fetches the exporter's /metrics, waiting for it to listen.
func scrape(t *testing.T, port int) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/metrics")
		if err == nil {
			data, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return string(data)
		}
		if time.Now().After(deadline) {
			t.Fatalf("scrape: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
