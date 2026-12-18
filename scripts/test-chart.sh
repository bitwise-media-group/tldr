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
echo "test-chart: ok"
