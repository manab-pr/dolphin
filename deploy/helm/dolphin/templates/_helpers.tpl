{{/* The chart's name. */}}
{{- define "dolphin.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* The release's resource name. */}}
{{- define "dolphin.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/* The labels every object has, without the component. */}}
{{- define "dolphin.commonLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "dolphin.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
The labels of the hub's objects: the common ones and the component, in
the order they have always been written, so that the checksum of the
rendered config does not change and restart the hub.
*/}}
{{- define "dolphin.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{ include "dolphin.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "dolphin.selectorLabels" -}}
app.kubernetes.io/name: {{ include "dolphin.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: hub
{{- end }}

{{- define "dolphin.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "dolphin.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* The bundled PostgreSQL's name. */}}
{{- define "dolphin.postgresql" -}}
{{- printf "%s-postgresql" (include "dolphin.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* The bundled PostgreSQL's password: the given one, the one already in
     the cluster, or a new random one, so upgrades keep it. It is kept in
     .Values once chosen, so every template of one render sees the same. */}}
{{- define "dolphin.postgresqlPassword" -}}
{{- if not .Values.postgresql.password }}
{{- $existing := lookup "v1" "Secret" .Release.Namespace (include "dolphin.postgresql" .) }}
{{- if and $existing $existing.data (index $existing.data "POSTGRES_PASSWORD") }}
{{- $_ := set .Values.postgresql "password" (index $existing.data "POSTGRES_PASSWORD" | b64dec) }}
{{- else }}
{{- $_ := set .Values.postgresql "password" (randAlphaNum 32) }}
{{- end }}
{{- end }}
{{- .Values.postgresql.password }}
{{- end }}

{{/* The Secret and key holding DOLPHIN_DATABASE_URL. */}}
{{- define "dolphin.databaseSecret" -}}
{{- if .Values.database.existingSecret }}
{{- .Values.database.existingSecret }}
{{- else }}
{{- printf "%s-database" (include "dolphin.fullname" .) }}
{{- end }}
{{- end }}

{{- define "dolphin.databaseKey" -}}
{{- if .Values.database.existingSecret }}
{{- .Values.database.secretKey }}
{{- else }}
{{- "DOLPHIN_DATABASE_URL" }}
{{- end }}
{{- end }}
