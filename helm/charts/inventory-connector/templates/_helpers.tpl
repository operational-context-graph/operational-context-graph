{{- define "inventory-connector.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "inventory-connector.fullname" -}}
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

{{- define "inventory-connector.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "inventory-connector.labels" -}}
helm.sh/chart: {{ include "inventory-connector.chart" . }}
{{ include "inventory-connector.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "inventory-connector.selectorLabels" -}}
app.kubernetes.io/name: {{ include "inventory-connector.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Image reference — prefers digest over tag when both are set. */}}
{{- define "inventory-connector.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/*
Service name of another OCG chart in this release. It follows the fullname rule
of that chart, so it matches unless that chart sets fullnameOverride or nameOverride.
Call it with a dict: ctx (the root context) and chart (the target chart name).
*/}}
{{- define "inventory-connector.peerService" -}}
{{- $rel := .ctx.Release.Name -}}
{{- if contains .chart $rel -}}
{{- $rel | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" $rel .chart | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* data-ingestion gRPC endpoint. grpc.endpoint wins, then the Service of this release on port 9090. */}}
{{- define "inventory-connector.grpcEndpoint" -}}
{{- .Values.grpc.endpoint | default (printf "%s:9090" (include "inventory-connector.peerService" (dict "ctx" . "chart" "data-ingestion"))) -}}
{{- end -}}
