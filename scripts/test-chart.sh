#!/bin/sh
# Copyright 2026 BitWise Media Group Ltd
# SPDX-License-Identifier: MIT
#
# Render helm/tldr across every combination its templates branch on, so a
# broken combination fails here instead of at install time. The default
# render is linted and kubescanned by common's lint-helm.
set -eu

chart=helm/tldr
# The two values every real install sets.
required="bucket=gs://example-tldr,server.externalURL=https://docs.example.com"

render() {
  helm template tldr "$chart" --namespace tldr --set "$required" "$@" >/dev/null
}

# expect <text> <helm args...>: the render must contain text.
expect() {
  want=$1
  shift
  if ! helm template tldr "$chart" --namespace tldr --set "$required" "$@" | grep -qF -- "$want"; then
    echo "test-chart: rendering with $* lacks: $want" >&2
    exit 1
  fi
}

# lacks <text> <helm args...>: the render must not contain text.
lacks() {
  unwanted=$1
  shift
  if helm template tldr "$chart" --namespace tldr --set "$required" "$@" | grep -qF -- "$unwanted"; then
    echo "test-chart: rendering with $* has: $unwanted" >&2
    exit 1
  fi
}

# refused <what> <helm args...>: the chart must refuse to render.
refused() {
  what=$1
  shift
  if helm template tldr "$chart" --namespace tldr --set "$required" "$@" >/dev/null 2>&1; then
    echo "test-chart: $what rendered; want it refused" >&2
    exit 1
  fi
}

helm lint --strict "$chart" --set "$required"
render
render --set dexClient.enabled=true
render --set server.oidc.secretName=my-oidc --set-string 'server.allowedGroups=docs\,eng'
render --set-json 'server.allowedGroups=["docs","eng"]' --set cleanup.enabled=false
render --set server.serviceAccount.create=false --set cleanup.serviceAccount.create=false \
  --set server.serviceAccount.name=byo --set cleanup.serviceAccount.name=byo-cleanup
render --set image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000
render --set httpRoute.enabled=true \
  --set-json 'httpRoute.parentRefs=[{"name":"platform","namespace":"gateway"}]'
render --set ingress.enabled=true --set ingress.className=nginx
render --set ingress.enabled=true --set ingress.host=docs.internal \
  --set-json 'ingress.tls=[{"hosts":["docs.internal"],"secretName":"docs-tls"}]'
render --set gke.healthCheckPolicy.enabled=true --set cilium.networkPolicy.enabled=true
render --set server.podDisruptionBudget.enabled=false --set server.topologySpread=false
render --set telemetry.otlpEndpoint=http://otel-collector.observability:4318 \
  --set telemetry.logs=false --set telemetry.sampleRatio=0.25 \
  --set-json 'telemetry.resourceAttributes={"deployment.environment.name":"prod"}'
render --set telemetry.prometheus.enabled=true --set cleanup.enabled=false
render --set telemetry.otlpEndpoint=http://otel-collector:4317 --set telemetry.otlpProtocol=grpc \
  --set telemetry.prometheus.enabled=true --set telemetry.metrics=false \
  --set-json 'server.env=[{"name":"OTEL_TRACES_SAMPLER","value":"always_on"}]' \
  --set-json 'cleanup.env=[{"name":"OTEL_SERVICE_NAME","value":"docs-cleanup"}]'
expect '- --gzip-cache=32'
expect '- --gzip-cache=0' --set server.gzipCacheMiB=0
expect '- --gzip-cache=1024' --set server.gzipCacheMiB=1024
expect '- --gzip-cache=64' --set-json server.gzipCacheMiB=64
for bad in nope -1 1.5; do
  if helm template tldr "$chart" --namespace tldr --set "$required" --set-json "server.gzipCacheMiB=\"$bad\"" \
    >/dev/null 2>&1 || helm template tldr "$chart" --namespace tldr --set "$required" \
    --set "server.gzipCacheMiB=$bad" >/dev/null 2>&1; then
    echo "test-chart: server.gzipCacheMiB=$bad rendered; want it refused" >&2
    exit 1
  fi
done
lacks '--auth='
expect '- --auth=optional' --set server.auth.mode=optional
expect '- --oidc-dir=/etc/tldr/oidc' --set server.auth.mode=optional
expect '- --auth=none' --set server.auth.mode=none
for unwanted in --oidc-dir 'name: oidc' 'kind: DexClient' --allowed-groups; do
  lacks "$unwanted" --set server.auth.mode=none
done
helm lint --strict "$chart" --set "$required" --set server.auth.mode=none
refused 'server.auth.mode=none with dexClient.enabled' --set server.auth.mode=none --set dexClient.enabled=true
refused 'server.auth.mode=none with a list of allowedGroups' --set server.auth.mode=none \
  --set-json 'server.allowedGroups=["docs"]'
refused 'server.auth.mode=none with a string of allowedGroups' --set server.auth.mode=none \
  --set-string server.allowedGroups=docs
refused 'server.auth.mode=bogus' --set server.auth.mode=bogus
echo "test-chart: ok"
