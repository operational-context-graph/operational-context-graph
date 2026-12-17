{{/*
Number of BE replicas. global.doris.beReplicas wins, so one value can feed the
doris and telemetry-store charts. The standalone default is beSpec.replicas.
*/}}
{{- define "doris.beReplicas" -}}
{{- dig "doris" "beReplicas" .Values.beSpec.replicas (.Values.global | default dict) -}}
{{- end -}}

{{/* Database to create. provisioning.database wins, then global.doris.database, then "ocg". */}}
{{- define "doris.database" -}}
{{- .Values.provisioning.database | default (dig "doris" "database" "ocg" (.Values.global | default dict)) -}}
{{- end -}}

{{/*
Doris users as a JSON list of {name, passwordSecret}. provisioning.users wins.
Otherwise the list comes from global.doris.users, sorted by key. Callers decode
it with fromJsonArray.
*/}}
{{- define "doris.users" -}}
{{- if .Values.provisioning.users -}}
{{- $out := list -}}
{{- range $i, $u := .Values.provisioning.users -}}
{{- $out = append $out (dict "name" (required (printf "provisioning.users[%d].name is required" $i) $u.name) "passwordSecret" (required (printf "provisioning.users[%d].passwordSecret is required" $i) $u.passwordSecret)) -}}
{{- end -}}
{{- toJson $out -}}
{{- else -}}
{{- $out := list -}}
{{- range $key, $u := (dig "doris" "users" (dict) (.Values.global | default dict)) -}}
{{- $out = append $out (dict "name" (required (printf "global.doris.users.%s.name is required" $key) $u.name) "passwordSecret" (required (printf "global.doris.users.%s.passwordSecret is required" $key) $u.passwordSecret)) -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}
{{- end -}}
