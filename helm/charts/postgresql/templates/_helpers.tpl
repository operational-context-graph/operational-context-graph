{{/* Database name. database.name wins, then global.postgresql.database, then "ocg". */}}
{{- define "postgresql.database" -}}
{{- .Values.database.name | default (dig "postgresql" "database" "ocg" (.Values.global | default dict)) -}}
{{- end -}}

{{/*
Service roles as a JSON list of {name, passwordSecret}. The roles value wins.
Otherwise the list comes from global.postgresql.users, sorted by key. Callers
decode it with fromJsonArray.
*/}}
{{- define "postgresql.roles" -}}
{{- if .Values.roles -}}
{{- $out := list -}}
{{- range $i, $r := .Values.roles -}}
{{- $out = append $out (dict "name" (required (printf "roles[%d].name is required" $i) $r.name) "passwordSecret" (required (printf "roles[%d].passwordSecret is required" $i) $r.passwordSecret)) -}}
{{- end -}}
{{- toJson $out -}}
{{- else -}}
{{- $out := list -}}
{{- range $key, $u := (dig "postgresql" "users" (dict) (.Values.global | default dict)) -}}
{{- $out = append $out (dict "name" (required (printf "global.postgresql.users.%s.name is required" $key) $u.name) "passwordSecret" (required (printf "global.postgresql.users.%s.passwordSecret is required" $key) $u.passwordSecret)) -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}
{{- end -}}
