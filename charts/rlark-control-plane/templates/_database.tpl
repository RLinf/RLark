{{- define "rlark-control-plane.validateDatabases" -}}
{{- $configs := dict "db" .Values.db "gatewayDB" .Values.gatewayDB "dbMigration" .Values.dbMigration "gatewayDBMigration" .Values.gatewayDBMigration -}}
{{- if ne .Values.nodeAllocationDB nil -}}
{{- $_ := set $configs "nodeAllocationDB" .Values.nodeAllocationDB -}}
{{- end -}}
{{- with .Values.tenantNetwork -}}
{{- if not .database -}}{{ fail "tenantNetwork.database is required" }}{{- end -}}
{{- $_ := set $configs "tenantNetwork.database" .database -}}
{{- if or (not .poolCIDR) (not .platformCIDR) -}}{{ fail "tenantNetwork requires poolCIDR and platformCIDR" }}{{- end -}}
{{- end -}}
{{- range $name, $config := $configs -}}
{{- if not $config -}}{{ fail (printf "%s PostgreSQL configuration is required" $name) }}{{- end -}}
{{- range $field := list "host" "port" "database" "user" "password" -}}
{{- if not (get $config $field) -}}{{ fail (printf "%s.%s is required" $name $field) }}{{- end -}}
{{- end -}}
{{- if or (lt (int $config.port) 1) (gt (int $config.port) 65535) -}}{{ fail "PostgreSQL port must be 1..65535" }}{{- end -}}
{{- if or (not (regexMatch "^[a-z_][a-z0-9_]{0,62}$" $config.database)) (not (regexMatch "^[a-z_][a-z0-9_]{0,62}$" $config.user)) -}}{{ fail "PostgreSQL database/user must be lowercase identifiers up to 63 characters" }}{{- end -}}
{{- if not (has ($config.sslMode | default "disable") (list "disable" "require" "verify-ca" "verify-full")) -}}{{ fail "invalid PostgreSQL sslMode" }}{{- end -}}
{{- if regexMatch "[\\r\\n\\x00]" $config.password -}}{{ fail "PostgreSQL passwords must not contain NUL or line breaks" }}{{- end -}}
{{- end -}}
{{- if eq .Values.db.database .Values.gatewayDB.database -}}{{ fail "core and Gateway require separate databases" }}{{- end -}}
{{- $legacy := lookup "v1" "ConfigMap" .Release.Namespace "rlark-db-config" -}}
{{- if $legacy -}}
{{- $old := (index $legacy.data "db.yaml" | fromYaml) -}}
{{- if or (ne $old.host .Values.db.host) (ne (int $old.port) (int .Values.db.port)) (ne $old.database .Values.db.database) -}}{{ fail "legacy core database target must be preserved; relocation requires backup/restore" }}{{- end -}}
{{- end -}}
{{- range $pair := list (list "rlark-core-db" .Values.db) (list "rlark-gateway-db" .Values.gatewayDB) -}}
{{- $name := index $pair 0 -}}{{- $next := index $pair 1 -}}
{{- $secret := lookup "v1" "Secret" $.Release.Namespace $name -}}
{{- if $secret -}}
{{- $old := (index $secret.data "db.yaml" | b64dec | fromYaml) -}}
{{- if or (ne $old.host $next.host) (ne (int $old.port) (int $next.port)) (ne $old.database $next.database) -}}{{ fail "database relocation requires a reviewed backup/restore migration" }}{{- end -}}
{{- end -}}
{{- end -}}
{{- $users := list .Values.db.user .Values.gatewayDB.user .Values.dbMigration.user .Values.gatewayDBMigration.user -}}
{{- with .Values.tenantNetwork -}}
{{- $w := .database -}}
{{- if or (has $w.user $users) (has $w.user (list "public" "postgres")) (hasPrefix "pg_" $w.user) -}}{{ fail "tenantNetwork requires a dedicated database role" }}{{- end -}}
{{- if or (ne $w.host $.Values.gatewayDB.host) (ne (int $w.port) (int $.Values.gatewayDB.port)) (ne $w.database $.Values.gatewayDB.database) (ne ($w.sslMode | default "disable") ($.Values.gatewayDB.sslMode | default "disable")) -}}{{ fail "tenantNetwork must target the Gateway database" }}{{- end -}}
{{- end -}}
{{- if ne (len (uniq $users)) 4 -}}{{ fail "core/Gateway runtime and migration accounts must all be distinct" }}{{- end -}}
{{- $pairs := list (list .Values.db .Values.dbMigration) (list .Values.gatewayDB .Values.gatewayDBMigration) -}}
{{- with .Values.nodeAllocationDB -}}
{{- if or (eq .user "public") (has .user $users) -}}{{ fail "nodeAllocationDB requires a dedicated read-only user" }}{{- end -}}
{{- $pairs = append $pairs (list $.Values.gatewayDB .) -}}
{{- end -}}
{{- range $pair := $pairs -}}
{{- $runtime := index $pair 0 -}}{{- $migration := index $pair 1 -}}
{{- if or (ne $runtime.host $migration.host) (ne (int $runtime.port) (int $migration.port)) (ne $runtime.database $migration.database) (ne ($runtime.sslMode | default "disable") ($migration.sslMode | default "disable")) -}}{{ fail "migration and reader connections must match their runtime database" }}{{- end -}}
{{- end -}}
{{- if .Values.postgresql.enabled -}}
{{- if or (not .Values.postgresql.user) (not .Values.postgresql.password) -}}{{ fail "managed PostgreSQL requires bootstrap user and password" }}{{- end -}}
{{- if or (not (regexMatch "^[a-z_][a-z0-9_]{0,62}$" .Values.postgresql.user)) (regexMatch "[\\r\\n\\x00]" .Values.postgresql.password) -}}{{ fail "invalid PostgreSQL bootstrap user or password" }}{{- end -}}
{{- if ne (int .Values.postgresql.replicas) 1 -}}{{ fail "managed PostgreSQL requires exactly one replica" }}{{- end -}}
{{- range $config := $configs -}}
{{- if or (ne $config.host "postgresql") (ne (int $config.port) 5432) (eq $config.user $.Values.postgresql.user) -}}{{ fail "managed PostgreSQL requires postgresql:5432 and non-bootstrap application accounts" }}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
