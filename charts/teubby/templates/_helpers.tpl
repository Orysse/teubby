{{- define "teubby.fullname" -}}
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

{{- define "teubby.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: teubby
{{- end -}}

{{/* selector labels: call with (dict "ctx" . "component" "back") */}}
{{- define "teubby.selector" -}}
app.kubernetes.io/name: {{ .ctx.Chart.Name }}
app.kubernetes.io/component: {{ .component }}
app.kubernetes.io/instance: {{ .ctx.Release.Name }}
{{- end -}}

{{- define "teubby.backImage" -}}
{{ .Values.back.image.repository }}:{{ .Values.back.image.tag | default .Chart.AppVersion }}
{{- end -}}

{{- define "teubby.host" -}}
{{- (urlParse .Values.publicOrigin).host -}}
{{- end -}}

{{/* Required values, checked once (included from the back Deployment). */}}
{{- define "teubby.validate" -}}
{{- if not .Values.publicOrigin }}{{ fail "publicOrigin is required (e.g. https://teubby.example.com)" }}{{ end -}}
{{- if not .Values.oidc.issuer }}{{ fail "oidc.issuer is required" }}{{ end -}}
{{- if not .Values.oidc.existingSecret }}{{ fail "oidc.existingSecret is required (a Secret with the OIDC client id and client secret)" }}{{ end -}}
{{- if and .Values.ingress.enabled .Values.httpRoute.enabled }}{{ fail "enable either ingress or httpRoute, not both" }}{{ end -}}
{{- if and .Values.httpRoute.enabled (not .Values.httpRoute.parentRefs) }}{{ fail "httpRoute.parentRefs is required when httpRoute.enabled" }}{{ end -}}
{{- if .Values.spotify.enabled -}}
{{- if not .Values.spotify.existingSecret }}{{ fail "spotify.existingSecret is required when spotify.enabled" }}{{ end -}}
{{- if not .Values.tokenKey.existingSecret }}{{ fail "tokenKey.existingSecret is required when spotify.enabled (kubectl create secret generic teubby-token-key --from-literal=key=\"$(openssl rand -base64 32)\")" }}{{ end -}}
{{- end -}}
{{- with .Values.database -}}
{{- if not (has .type (list "sqlite" "postgres")) }}{{ fail "database.type must be sqlite or postgres" }}{{ end -}}
{{- if eq .type "postgres" -}}
{{- if not .existingSecret }}{{ fail "database.existingSecret is required when database.type is postgres" }}{{ end -}}
{{- if or .host (not .uriKey) -}}
{{- if not .host }}{{ fail "database.host is required in parts mode (database.uriKey empty)" }}{{ end -}}
{{- if not .name }}{{ fail "database.name is required in parts mode (database.host set)" }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if .Values.navidrome.enabled -}}
{{- if not .Values.navidrome.url }}{{ fail "navidrome.url is required when navidrome.enabled" }}{{ end -}}
{{- if not .Values.navidrome.user }}{{ fail "navidrome.user is required when navidrome.enabled" }}{{ end -}}
{{- if not .Values.navidrome.existingSecret }}{{ fail "navidrome.existingSecret is required when navidrome.enabled" }}{{ end -}}
{{- end -}}
{{- end -}}

{{/* name and component labels, for metadata (the instance label comes from teubby.labels) */}}
{{- define "teubby.component" -}}
app.kubernetes.io/name: {{ .ctx.Chart.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}
