// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

// clearEnv unsets every variable Setup consults, so the host's own OTEL_*
// cannot leak into a test.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"OTEL_SDK_DISABLED", "OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
}

func setup(t *testing.T, buf *bytes.Buffer) *Telemetry {
	t.Helper()
	tel, err := Setup(context.Background(), Config{Command: "test", Version: "v0", Level: slog.LevelInfo, Stderr: buf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	return tel
}

func TestUnconfiguredExportsNothing(t *testing.T) {
	clearEnv(t)
	var buf bytes.Buffer
	tel := setup(t, &buf)
	if tel.Traces || tel.Metrics || tel.Logs {
		t.Fatalf("signals on with no environment: %+v", tel)
	}
	tel.Logger.Info("hello", slog.String("k", "v"))
	tel.Logger.Debug("below the level")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("stderr is not one JSON record: %q", buf.String())
	}
	if rec["msg"] != "hello" || rec["k"] != "v" {
		t.Errorf("record = %v", rec)
	}
}

func TestLogsCarryTheTrace(t *testing.T) {
	clearEnv(t)
	var buf bytes.Buffer
	tel := setup(t, &buf)
	tid, _ := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	sid, _ := trace.SpanIDFromHex("0102030405060708")
	ctx := trace.ContextWithSpanContext(context.Background(),
		trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled}))
	tel.Logger.With(slog.Int("a", 1)).WithGroup("g").InfoContext(ctx, "in a span")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	// WithGroup nests the record's own attributes, trace ids included.
	g, _ := rec["g"].(map[string]any)
	if g["trace_id"] != tid.String() || g["span_id"] != sid.String() {
		t.Errorf("record = %v, want trace_id %s span_id %s", rec, tid, sid)
	}
}

func TestSignalsFollowTheEnvironment(t *testing.T) {
	clearEnv(t)
	// console exporters need no collector; none switches a signal off.
	t.Setenv("OTEL_TRACES_EXPORTER", "console")
	t.Setenv("OTEL_METRICS_EXPORTER", "none")
	t.Setenv("OTEL_LOGS_EXPORTER", "console")
	tel := setup(t, &bytes.Buffer{})
	if !tel.Traces || tel.Metrics || !tel.Logs {
		t.Fatalf("got traces=%v metrics=%v logs=%v, want true false true", tel.Traces, tel.Metrics, tel.Logs)
	}
	if _, ok := otel.GetTracerProvider().(interface{ ForceFlush(context.Context) error }); !ok {
		t.Errorf("global tracer provider is %T, want the SDK's", otel.GetTracerProvider())
	}
}

func TestSDKDisabledWins(t *testing.T) {
	clearEnv(t)
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	tel := setup(t, &bytes.Buffer{})
	if tel.Traces || tel.Metrics || tel.Logs {
		t.Fatalf("OTEL_SDK_DISABLED=true left signals on: %+v", tel)
	}
}

func TestOTLPEndpointTurnsSignalsOn(t *testing.T) {
	clearEnv(t)
	// Nothing listens: exporters connect lazily, and Shutdown's flush of
	// nothing returns at once.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	tel := setup(t, &bytes.Buffer{})
	if !tel.Traces || !tel.Metrics || !tel.Logs {
		t.Fatalf("an OTLP endpoint left signals off: %+v", tel)
	}
}
