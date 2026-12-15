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
