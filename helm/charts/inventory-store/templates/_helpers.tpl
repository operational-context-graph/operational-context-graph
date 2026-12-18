{{/* Expand the name of the chart. */}}
{{- define "inventory-store.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Create a default fully qualified app name. */}}
{{- define "inventory-store.fullname" -}}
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
{{- define "inventory-store.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels. */}}
{{- define "inventory-store.labels" -}}
helm.sh/chart: {{ include "inventory-store.chart" . }}
{{ include "inventory-store.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Selector labels. */}}
{{- define "inventory-store.selectorLabels" -}}
app.kubernetes.io/name: {{ include "inventory-store.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Image reference — prefers digest over tag when both are set. */}}
{{- define "inventory-store.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/* PostgreSQL host. Defaults to the CloudNativePG read-write Service of this release. */}}
{{- define "inventory-store.dbHost" -}}
{{- default (printf "%s-postgresql-rw" .Release.Name) .Values.database.host -}}
{{- end -}}

{{/* Database name. database.name wins, then global.postgresql.users.inventory-store.database, then the role name. */}}
{{- define "inventory-store.dbName" -}}
{{- .Values.database.name | default (dig "postgresql" "users" .Chart.Name "database" "" (.Values.global | default dict)) | default (include "inventory-store.dbUser" .) -}}
{{- end -}}

{{/* Role name. database.user wins, then global.postgresql.users.inventory-store.name. */}}
{{- define "inventory-store.dbUser" -}}
{{- .Values.database.user | default (dig "postgresql" "users" .Chart.Name "name" "" (.Values.global | default dict)) | required "database.user or global.postgresql.users.inventory-store.name is required" -}}
{{- end -}}

{{/* Password Secret. passwordSecret.name wins, then global.postgresql.users.inventory-store.passwordSecret. */}}
{{- define "inventory-store.dbPasswordSecret" -}}
{{- .Values.database.passwordSecret.name | default (dig "postgresql" "users" .Chart.Name "passwordSecret" "" (.Values.global | default dict)) | required "database.passwordSecret.name or global.postgresql.users.inventory-store.passwordSecret is required" -}}
{{- end -}}
