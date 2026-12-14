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
Doris password and user, shared by the migrate init container and the main
container. Kubernetes expands $(VAR) only for variables defined earlier in the
same env list, so include this block before any variable that references it.
The password comes from the pre-existing Secret; it is never a Helm value.
*/}}
{{- define "telemetry-store.dorisCredentialEnv" -}}
- name: DORIS_USER
  value: {{ required "telemetry-store.doris.user is required" .Values.doris.user | quote }}
- name: DORIS_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ required "telemetry-store.doris.passwordSecret.name is required" .Values.doris.passwordSecret.name | quote }}
      key: {{ required "telemetry-store.doris.passwordSecret.key is required" .Values.doris.passwordSecret.key | quote }}
{{- end -}}

{{/* MySQL-protocol DSN built from the DORIS_USER and DORIS_PASSWORD env vars. */}}
{{- define "telemetry-store.dorisDSN" -}}
$(DORIS_USER):$(DORIS_PASSWORD)@tcp({{ required "telemetry-store.doris.feServiceHost is required" .Values.doris.feServiceHost }}:{{ .Values.doris.feServicePort }})/
{{- end -}}
