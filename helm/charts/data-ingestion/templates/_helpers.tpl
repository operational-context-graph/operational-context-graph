{{/* Expand the name of the chart. */}}
{{- define "data-ingestion.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Create a default fully qualified app name. */}}
{{- define "data-ingestion.fullname" -}}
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

{{/* Chart name and version as used by the chart label. */}}
{{- define "data-ingestion.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels. */}}
{{- define "data-ingestion.labels" -}}
helm.sh/chart: {{ include "data-ingestion.chart" . }}
{{ include "data-ingestion.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Selector labels. */}}
{{- define "data-ingestion.selectorLabels" -}}
app.kubernetes.io/name: {{ include "data-ingestion.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Image reference (prefers digest over tag when both are set.) */}}
{{- define "data-ingestion.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/* PostgreSQL host. Defaults to the CloudNativePG read-write Service of this release. */}}
{{- define "data-ingestion.dbHost" -}}
{{- default (printf "%s-postgresql-rw" .Release.Name) .Values.database.host -}}
{{- end -}}

{{/* Database name. database.name wins, then global.postgresql.users.data-ingestion.database, then the role name. */}}
{{- define "data-ingestion.dbName" -}}
{{- .Values.database.name | default (dig "postgresql" "users" .Chart.Name "database" "" (.Values.global | default dict)) | default (include "data-ingestion.dbUser" .) -}}
{{- end -}}

{{/* Role name. database.user wins, then global.postgresql.users.data-ingestion.name. */}}
{{- define "data-ingestion.dbUser" -}}
{{- .Values.database.user | default (dig "postgresql" "users" .Chart.Name "name" "" (.Values.global | default dict)) | required "database.user or global.postgresql.users.data-ingestion.name is required" -}}
{{- end -}}

{{/* Password Secret. passwordSecret.name wins, then global.postgresql.users.data-ingestion.passwordSecret. */}}
{{- define "data-ingestion.dbPasswordSecret" -}}
{{- .Values.database.passwordSecret.name | default (dig "postgresql" "users" .Chart.Name "passwordSecret" "" (.Values.global | default dict)) | required "database.passwordSecret.name or global.postgresql.users.data-ingestion.passwordSecret is required" -}}
{{- end -}}

{{/*
Service name of another OCG chart in this release. It follows the fullname rule
of that chart, so it matches unless that chart sets fullnameOverride or nameOverride.
Call it with a dict: ctx (the root context) and chart (the target chart name).
*/}}
{{- define "data-ingestion.peerService" -}}
{{- $rel := .ctx.Release.Name -}}
{{- if contains .chart $rel -}}
{{- $rel | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" $rel .chart | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* telemetry-store base URL. telemetryStore.baseURL wins, then the Service of this release on port 8080. */}}
{{- define "data-ingestion.telemetryStoreURL" -}}
{{- .Values.telemetryStore.baseURL | default (printf "http://%s:8080" (include "data-ingestion.peerService" (dict "ctx" . "chart" "telemetry-store"))) -}}
{{- end -}}

{{/* inventory-store base URL. inventoryStore.baseURL wins, then the Service of this release on port 8080. */}}
{{- define "data-ingestion.inventoryStoreURL" -}}
{{- .Values.inventoryStore.baseURL | default (printf "http://%s:8080" (include "data-ingestion.peerService" (dict "ctx" . "chart" "inventory-store"))) -}}
{{- end -}}
