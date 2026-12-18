// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package telemetry wires tldr to OpenTelemetry: traces, metrics and logs,
// configured entirely by the standard OTEL_* environment so the binary needs
// no flags of its own.
//
// A signal is exported only when it is asked for: OTEL_<SIGNAL>_EXPORTER
// names an exporter (otlp, console, prometheus for metrics, none), or an OTLP
// endpoint is set (OTEL_EXPORTER_OTLP_ENDPOINT or its per-signal form), which
// selects otlp. Nothing set means no SDK at all, so an unconfigured tldr pays
// nothing beyond the no-op API. OTEL_SDK_DISABLED=true turns everything off.
//
// Logs always go to stderr as JSON, with trace_id and span_id when the call
// carries a span; when the logs signal is exported they go to the OTel log
// pipeline as well.
//
// Instrumentation tldr gets once the providers are global:
//   - HTTP server spans and http.server.* metrics (package server);
//   - one span per bucket call, and gocloud.dev/blob/latency, whose count by
//     method is the bucket calls the cost model prices;
//   - Go runtime metrics;
//   - tldr's own counters (pointer cache, index refreshes, sign-ins).
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/exporters/autoexport"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"
)

// Scope is the instrumentation scope tldr's own spans, metrics and logs use.
const Scope = "github.com/bitwise-media-group/tldr"

// Config configures Setup.
type Config struct {
	// Command is the subcommand running (serve, publish, cleanup): the
	// tldr.command resource attribute.
	Command string
	// Version is service.version.
	Version string
	// Level is the minimum level logged, to stderr and to OTel alike.
	Level slog.Leveler
	// Stderr is where JSON logs go (os.Stderr when nil).
	Stderr io.Writer
}

// Telemetry is the installed pipeline.
type Telemetry struct {
	// Logger logs to stderr and, when exported, to OTel.
	Logger *slog.Logger
	// Traces, Metrics and Logs report which signals are exported.
	Traces, Metrics, Logs bool

	shutdown []func(context.Context) error
}

// Shutdown flushes and stops every exporter. Call it once, on exit, with a
// deadline: a short-lived command (publish, cleanup) loses whatever it has
// not flushed.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var errs []error
	for _, v := range slices.Backward(t.shutdown) {
		errs = append(errs, v(ctx))
	}
	return errors.Join(errs...)
}

// Setup builds the providers the environment asks for, installs them as the
// OTel globals, and returns the logger to use. It installs the W3C trace
// context and baggage propagators either way, so an incoming traceparent
// still reaches the logs.
func Setup(ctx context.Context, cfg Config) (*Telemetry, error) {
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Level == nil {
		cfg.Level = slog.LevelInfo
	}
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{}))

	t := &Telemetry{}
	// autoexport reads the same environment to pick each exporter.
	disabled := strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true")
	t.Traces = !disabled && wanted("TRACES")
	t.Metrics = !disabled && wanted("METRICS")
	t.Logs = !disabled && wanted("LOGS")

	var res *resource.Resource
	if t.Traces || t.Metrics || t.Logs {
		var err error
		if res, err = newResource(ctx, cfg); err != nil {
			return nil, err
		}
	}
	fail := func(err error) (*Telemetry, error) {
		_ = t.Shutdown(ctx)
		return nil, err
	}

	if t.Traces {
		exp, err := autoexport.NewSpanExporter(ctx)
		if err != nil {
			return fail(fmt.Errorf("telemetry: traces: %w", err))
		}
		if autoexport.IsNoneSpanExporter(exp) {
			t.Traces = false
		} else {
			tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
			otel.SetTracerProvider(tp)
			t.shutdown = append(t.shutdown, tp.Shutdown)
		}
	}

	if t.Metrics {
		rd, err := autoexport.NewMetricReader(ctx)
		if err != nil {
			return fail(fmt.Errorf("telemetry: metrics: %w", err))
		}
		if autoexport.IsNoneMetricReader(rd) {
			t.Metrics = false
		} else {
			// No blob.OpenTelemetryViews: their completed_calls sums the
			// latency histogram's milliseconds rather than counting calls,
			// and their latency view drops gocdk_status. Unviewed,
			// gocloud.dev/blob/latency counts every bucket call by method
			// and status: the number the cost model prices.
			mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(rd), sdkmetric.WithResource(res))
			otel.SetMeterProvider(mp)
			t.shutdown = append(t.shutdown, mp.Shutdown)
			if err := runtime.Start(runtime.WithMeterProvider(mp)); err != nil {
				return fail(fmt.Errorf("telemetry: runtime metrics: %w", err))
			}
		}
	}

	var handler slog.Handler = traceHandler{slog.NewJSONHandler(cfg.Stderr, &slog.HandlerOptions{Level: cfg.Level})}
	if t.Logs {
		exp, err := autoexport.NewLogExporter(ctx)
		if err != nil {
			return fail(fmt.Errorf("telemetry: logs: %w", err))
		}
		if autoexport.IsNoneLogExporter(exp) {
			t.Logs = false
		} else {
			lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)), sdklog.WithResource(res))
			t.shutdown = append(t.shutdown, lp.Shutdown)
			handler = slog.NewMultiHandler(handler,
				leveled{otelslog.NewHandler(Scope, otelslog.WithLoggerProvider(lp)), cfg.Level})
		}
	}
	t.Logger = slog.New(handler)
	return t, nil
}

// wanted reports whether the environment asks for a signal: an exporter
// named for it, or an OTLP endpoint (shared or the signal's own).
func wanted(signal string) bool {
	if os.Getenv("OTEL_"+signal+"_EXPORTER") != "" {
		return true
	}
	return os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_"+signal+"_ENDPOINT") != ""
}

// newResource describes this process. OTEL_SERVICE_NAME and
// OTEL_RESOURCE_ATTRIBUTES win over the defaults (service.name tldr).
func newResource(ctx context.Context, cfg Config) (*resource.Resource, error) {
	attrs := []attribute.KeyValue{semconv.ServiceName("tldr"), semconv.ServiceVersion(cfg.Version)}
	if cfg.Command != "" {
		attrs = append(attrs, attribute.String("tldr.command", cfg.Command))
	}
	r, err := resource.New(ctx,
		resource.WithAttributes(attrs...),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
		resource.WithFromEnv(), // last: the environment overrides the defaults
	)
	if err != nil && r == nil {
		return nil, fmt.Errorf("telemetry: resource: %w", err)
	}
	// A partial resource (a detector failed) is still worth exporting with.
	return r, nil
}

// traceHandler adds trace_id and span_id to every record logged with a
// context that carries a span, so a log line leads to its trace.
type traceHandler struct{ slog.Handler }

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return traceHandler{h.Handler.WithAttrs(as)}
}

func (h traceHandler) WithGroup(name string) slog.Handler {
	return traceHandler{h.Handler.WithGroup(name)}
}

// leveled drops records below a level: the OTel bridge exports whatever it is
// given.
type leveled struct {
	slog.Handler
	level slog.Leveler
}

func (h leveled) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.level.Level() && h.Handler.Enabled(ctx, l)
}

func (h leveled) WithAttrs(as []slog.Attr) slog.Handler {
	return leveled{h.Handler.WithAttrs(as), h.level}
}

func (h leveled) WithGroup(name string) slog.Handler {
	return leveled{h.Handler.WithGroup(name), h.level}
}
