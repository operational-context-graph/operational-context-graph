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

{{/*
Fails at render time if a database or user name is unsafe. Names go into SQL, so
allow only letters, digits and underscore. The database MUST NOT be a system
database. A user MUST NOT be root or admin, because the Job would replace the
password of that account. A user name MUST NOT repeat, ignoring case, because the
second entry would replace the password of the first. Names that differ only by
case are rejected, so the result does not depend on how Doris compares account
names. Pass the root context.
*/}}
{{- define "doris.validate" -}}
{{- $name := "^[A-Za-z_][A-Za-z0-9_]*$" -}}
{{- $database := include "doris.database" . -}}
{{- if not (regexMatch $name $database) -}}
{{- fail (printf "invalid database name %q: use letters, digits and underscore, and do not start with a digit" $database) -}}
{{- end -}}
{{- if has (lower $database) (list "information_schema" "mysql" "__internal_schema") -}}
{{- fail (printf "invalid database %q: it is a system database" $database) -}}
{{- end -}}
{{- $seen := dict -}}
{{- range $u := include "doris.users" . | fromJsonArray -}}
{{- if not (regexMatch $name $u.name) -}}
{{- fail (printf "invalid user name %q: use letters, digits and underscore, and do not start with a digit" $u.name) -}}
{{- end -}}
{{- $key := lower $u.name -}}
{{- if has $key (list "root" "admin") -}}
{{- fail (printf "invalid user %q: it is a reserved account" $u.name) -}}
{{- end -}}
{{- if hasKey $seen $key -}}
{{- fail (printf "invalid user %q: it is listed twice, ignoring case" $u.name) -}}
{{- end -}}
{{- $_ := set $seen $key true -}}
{{- end -}}
{{- end -}}
