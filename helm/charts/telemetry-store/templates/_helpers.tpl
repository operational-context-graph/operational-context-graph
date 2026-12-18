{{/* Expand the name of the chart. */}}
{{- define "telemetry-store.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Create a default fully qualified app name. */}}
{{- define "telemetry-store.fullname" -}}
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
{{- define "telemetry-store.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels. */}}
{{- define "telemetry-store.labels" -}}
helm.sh/chart: {{ include "telemetry-store.chart" . }}
{{ include "telemetry-store.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Selector labels. */}}
{{- define "telemetry-store.selectorLabels" -}}
app.kubernetes.io/name: {{ include "telemetry-store.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Image reference — prefers digest over tag when both are set. */}}
{{- define "telemetry-store.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/*
Doris replication number. An explicit env.DORIS_REPLICATION_NUM wins. Otherwise
use the number of BEs, between 1 and 3, because Doris cannot create a table with
more replicas than BEs.
*/}}
{{- define "telemetry-store.replicationNum" -}}
{{- if .Values.env.DORIS_REPLICATION_NUM -}}
{{- .Values.env.DORIS_REPLICATION_NUM -}}
{{- else -}}
{{- max 1 (min 3 (int (dig "doris" "beReplicas" 1 (.Values.global | default dict)))) -}}
{{- end -}}
{{- end -}}

{{/* Doris FE host. Defaults to the Service the doris subchart creates for this release. */}}
{{- define "telemetry-store.dorisHost" -}}
{{- default (printf "%s-doris-fe-service" .Release.Name) .Values.doris.feServiceHost -}}
{{- end -}}

{{/*
Doris connection environment. The password comes from a Secret. Kubernetes
expands $(VAR) when the container starts, so the manifest holds no password.
A variable MUST be defined before another one refers to it.
*/}}
{{- define "telemetry-store.dorisEnv" -}}
- name: DORIS_USER
  value: {{ include "telemetry-store.dorisUser" . | quote }}
- name: DORIS_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "telemetry-store.dorisPasswordSecret" . | quote }}
      key: {{ .Values.doris.passwordSecret.key | quote }}
- name: DORIS_DSN
  value: "$(DORIS_USER):$(DORIS_PASSWORD)@tcp({{ include "telemetry-store.dorisHost" . }}:{{ .Values.doris.feServicePort }})/"
- name: DORIS_MIGRATE_DSN
  value: "$(DORIS_USER):$(DORIS_PASSWORD)@tcp({{ include "telemetry-store.dorisHost" . }}:{{ .Values.doris.feServicePort }})/"
- name: DORIS_STREAM_LOAD_URL
  value: "http://{{ include "telemetry-store.dorisHost" . }}:{{ .Values.doris.streamLoadPort }}"
- name: DORIS_STREAM_LOAD_USER
  value: "$(DORIS_USER)"
- name: DORIS_STREAM_LOAD_PASSWORD
  value: "$(DORIS_PASSWORD)"
{{- end -}}

{{/* Database name. env.DORIS_DATABASE wins, then global.doris.database, then "ocg". */}}
{{- define "telemetry-store.dorisDatabase" -}}
{{- .Values.env.DORIS_DATABASE | default (dig "doris" "database" "ocg" (.Values.global | default dict)) -}}
{{- end -}}

{{/* Doris user. doris.user wins, then global.doris.users.telemetry-store.name. */}}
{{- define "telemetry-store.dorisUser" -}}
{{- .Values.doris.user | default (dig "doris" "users" .Chart.Name "name" "" (.Values.global | default dict)) | required "doris.user or global.doris.users.telemetry-store.name is required" -}}
{{- end -}}

{{/* Password Secret. doris.passwordSecret.name wins, then global.doris.users.telemetry-store.passwordSecret. */}}
{{- define "telemetry-store.dorisPasswordSecret" -}}
{{- .Values.doris.passwordSecret.name | default (dig "doris" "users" .Chart.Name "passwordSecret" "" (.Values.global | default dict)) | required "doris.passwordSecret.name or global.doris.users.telemetry-store.passwordSecret is required" -}}
{{- end -}}
