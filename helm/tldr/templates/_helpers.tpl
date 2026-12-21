{{/*
Copyright 2026 BitWise Media Group Ltd
SPDX-License-Identifier: MIT
*/}}

{{- define "tldr.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "tldr.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Selector labels; call with (dict "root" $ "component" "server"). */}}
{{- define "tldr.selectorLabels" -}}
app.kubernetes.io/name: {{ include "tldr.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* Common labels; call with (dict "root" $ "component" "server"). */}}
{{- define "tldr.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .root.Chart.Name .root.Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
{{ include "tldr.selectorLabels" . }}
{{- end -}}

{{- define "tldr.image" -}}
{{- if .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (default (printf "v%s" .Chart.AppVersion) .Values.image.tag) -}}
{{- end -}}
{{- end -}}

{{- define "tldr.serverServiceAccountName" -}}
{{- default (include "tldr.fullname" .) .Values.server.serviceAccount.name -}}
{{- end -}}

{{- define "tldr.cleanupServiceAccountName" -}}
{{- default (printf "%s-cleanup" (include "tldr.fullname" .)) .Values.cleanup.serviceAccount.name -}}
{{- end -}}

{{/* The DexClient writes <fullname>-dex-client; any other provider's Secret is named in server.oidc.secretName. */}}
{{- define "tldr.oidcSecretName" -}}
{{- default (printf "%s-dex-client" (include "tldr.fullname" .)) .Values.server.oidc.secretName -}}
{{- end -}}

{{/* The host of server.externalURL (scheme and path stripped). */}}
{{- define "tldr.host" -}}
{{- $u := urlParse (required "server.externalURL is required" .Values.server.externalURL) -}}
{{- $u.hostname -}}
{{- end -}}

{{/*
The container env: OpenTelemetry from .Values.telemetry (the standard OTEL_*
variables tldr reads), then the component's own env, which wins on a clash.
Call with (dict "root" $ "component" "server"|"cleanup").
*/}}
{{- define "tldr.env" -}}
{{- $t := .root.Values.telemetry -}}
{{- $component := .component -}}
{{- $prom := and $t.prometheus.enabled (eq $component "server") -}}
{{- if or $t.otlpEndpoint $prom }}
- name: OTEL_SERVICE_NAME
  value: {{ if eq $component "server" }}{{ include "tldr.fullname" .root }}{{ else }}{{ include "tldr.fullname" .root }}-{{ $component }}{{ end }}
- name: POD_NAME
  valueFrom:
    fieldRef:
      fieldPath: metadata.name
- name: POD_NAMESPACE
  valueFrom:
    fieldRef:
      fieldPath: metadata.namespace
- name: NODE_NAME
  valueFrom:
    fieldRef:
      fieldPath: spec.nodeName
{{- $attrs := list "k8s.pod.name=$(POD_NAME)" "k8s.namespace.name=$(POD_NAMESPACE)" "k8s.node.name=$(NODE_NAME)" }}
{{- range $k, $v := $t.resourceAttributes }}
{{- $attrs = append $attrs (printf "%s=%s" $k $v) }}
{{- end }}
- name: OTEL_RESOURCE_ATTRIBUTES
  value: {{ join "," $attrs | quote }}
{{- end }}
{{- if $t.otlpEndpoint }}
- name: OTEL_EXPORTER_OTLP_ENDPOINT
  value: {{ $t.otlpEndpoint | quote }}
- name: OTEL_EXPORTER_OTLP_PROTOCOL
  value: {{ $t.otlpProtocol | quote }}
- name: OTEL_TRACES_SAMPLER
  value: parentbased_traceidratio
- name: OTEL_TRACES_SAMPLER_ARG
  value: {{ $t.sampleRatio | quote }}
{{- if not $t.traces }}
- name: OTEL_TRACES_EXPORTER
  value: none
{{- end }}
{{- if not $t.logs }}
- name: OTEL_LOGS_EXPORTER
  value: none
{{- end }}
{{- if and (not $t.metrics) (not $prom) }}
- name: OTEL_METRICS_EXPORTER
  value: none
{{- end }}
{{- end }}
{{- if $prom }}
- name: OTEL_METRICS_EXPORTER
  value: prometheus
- name: OTEL_EXPORTER_PROMETHEUS_HOST
  value: "0.0.0.0"
- name: OTEL_EXPORTER_PROMETHEUS_PORT
  value: {{ $t.prometheus.port | quote }}
{{- end }}
{{- with (index .root.Values $component).env }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/*
--auth's value: server.auth.mode, refused unless required, optional or none.
none has no sign-in, so it also refuses what only a sign-in uses: the
DexClient and allowedGroups (a list or a string).
*/}}
{{- define "tldr.authMode" -}}
{{- $mode := toString .Values.server.auth.mode -}}
{{- if not (has $mode (list "required" "optional" "none")) -}}
{{- fail (printf "server.auth.mode must be required, optional or none, not %q" $mode) -}}
{{- end -}}
{{- if eq $mode "none" -}}
{{- if .Values.dexClient.enabled -}}
{{- fail "dexClient.enabled needs sign-in; it has no use with server.auth.mode none" -}}
{{- end -}}
{{- if .Values.server.allowedGroups -}}
{{- fail "server.allowedGroups needs sign-in; it has no effect with server.auth.mode none" -}}
{{- end -}}
{{- end -}}
{{- $mode -}}
{{- end -}}

{{/*
--gzip-cache's value: server.gzipCacheMiB, refused unless a whole number of
MiB, 0 or more (int would quietly turn anything else into 0, which turns
compression off).
*/}}
{{- define "tldr.gzipCacheMiB" -}}
{{- $v := .Values.server.gzipCacheMiB -}}
{{- if not (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) -}}
{{- fail (printf "server.gzipCacheMiB must be a number of MiB, not %q" (toString $v)) -}}
{{- end -}}
{{- if or (lt (float64 $v) 0.0) (ne (float64 $v) (float64 (int64 $v))) -}}
{{- fail (printf "server.gzipCacheMiB must be a whole number of MiB, 0 or more, not %v" $v) -}}
{{- end -}}
{{- int64 $v -}}
{{- end -}}
