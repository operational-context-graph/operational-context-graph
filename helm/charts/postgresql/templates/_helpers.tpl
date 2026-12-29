{{/* Bootstrap database name. database.name, then "ocg". The owner role owns it. No service uses it. */}}
{{- define "postgresql.database" -}}
{{- .Values.database.name | default "ocg" -}}
{{- end -}}

{{/*
Service roles as a JSON list of {name, passwordSecret, database, resource}. The roles
value wins. Otherwise the list comes from global.postgresql.users, sorted by
key. The database defaults to the role name. Each role owns its own database.
Callers decode the list with fromJsonArray.
*/}}
{{- define "postgresql.roles" -}}
{{- $src := list -}}
{{- if .Values.roles -}}
{{- range $i, $r := .Values.roles -}}
{{- $src = append $src (dict "label" (printf "roles[%d]" $i) "entry" $r) -}}
{{- end -}}
{{- else -}}
{{- range $key, $u := (dig "postgresql" "users" (dict) (.Values.global | default dict)) -}}
{{- $src = append $src (dict "label" (printf "global.postgresql.users.%s" $key) "entry" $u) -}}
{{- end -}}
{{- end -}}
{{- $bootstrap := include "postgresql.database" . -}}
{{- $reserved := list "postgres" "template0" "template1" $bootstrap -}}
{{- $seen := dict -}}
{{- $out := list -}}
{{- range $src -}}
{{- $label := .label -}}
{{- $name := required (printf "%s.name is required" $label) .entry.name -}}
{{- $secret := required (printf "%s.passwordSecret is required" $label) .entry.passwordSecret -}}
{{- $db := .entry.database | default $name -}}
{{- if has $db $reserved -}}
{{- fail (printf "%s.database %q is reserved or equals the bootstrap database. Choose another name." $label $db) -}}
{{- end -}}
{{- $res := printf "%s-postgresql-db-%s" $.Release.Name ($db | replace "_" "-" | lower) | trunc 63 | trimSuffix "-" -}}
{{- if or (hasKey $seen $db) (hasKey $seen $res) -}}
{{- fail (printf "%s.database %q is used twice or maps to the same resource name as another database (%q). Each role needs its own database." $label $db $res) -}}
{{- end -}}
{{- $_ := set $seen $db true -}}
{{- $_ := set $seen $res true -}}
{{- $out = append $out (dict "name" $name "passwordSecret" $secret "database" $db "resource" $res) -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}
