{{- define "toggler.name" -}}
{{- .Chart.Name | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "toggler.fullname" -}}
{{- if contains .Chart.Name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{- define "toggler.selectorLabels" -}}
app.kubernetes.io/name: {{ include "toggler.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "toggler.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "toggler.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "toggler.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "toggler.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* The Secret holding DATABASE_URL, and the key in it. */}}
{{- define "toggler.databaseSecret" -}}
{{- if .Values.database.existingSecret }}{{ .Values.database.existingSecret }}{{ else }}{{ include "toggler.fullname" . }}{{ end }}
{{- end }}
{{- define "toggler.databaseSecretKey" -}}
{{- if .Values.database.existingSecret }}{{ .Values.database.existingSecretKey }}{{ else }}DATABASE_URL{{ end }}
{{- end }}

{{- define "toggler.webhookSecret" -}}
{{- if .Values.emergencyWebhook.existingSecret }}{{ .Values.emergencyWebhook.existingSecret }}{{ else }}{{ include "toggler.fullname" . }}{{ end }}
{{- end }}
{{- define "toggler.webhookSecretKey" -}}
{{- if .Values.emergencyWebhook.existingSecret }}{{ .Values.emergencyWebhook.existingSecretKey }}{{ else }}EMERGENCY_WEBHOOK_SECRET{{ end }}
{{- end }}

{{/* Whether the chart makes its own Secret. */}}
{{- define "toggler.ownSecret" -}}
{{- if or (and .Values.database.url (not .Values.database.existingSecret)) (and .Values.emergencyWebhook.secret (not .Values.emergencyWebhook.existingSecret)) }}true{{ end }}
{{- end }}

{{/* Fails the render on settings the server would refuse at startup. */}}
{{- define "toggler.validate" -}}
{{- if not .Values.publicURL }}
{{- fail "publicURL is required: the address users and SDKs reach the server at, e.g. https://toggler.example.com" }}
{{- end }}
{{- if not (or .Values.database.url .Values.database.existingSecret) }}
{{- fail "set database.url, or database.existingSecret naming a Secret with the Postgres URL: the chart does not include Postgres" }}
{{- end }}
{{- if and .Values.emergencyWebhook.url (not (or .Values.emergencyWebhook.secret .Values.emergencyWebhook.existingSecret)) }}
{{- fail "emergencyWebhook.url needs emergencyWebhook.secret or emergencyWebhook.existingSecret" }}
{{- end }}
{{- if and .Values.serviceMonitor.enabled (not .Values.metrics.enabled) }}
{{- fail "serviceMonitor.enabled needs metrics.enabled" }}
{{- end }}
{{- end }}
