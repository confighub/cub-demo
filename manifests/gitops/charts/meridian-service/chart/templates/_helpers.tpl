{{/*
Workload name: <name>-<component>, the convention every dashboard selects on.
*/}}
{{- define "meridian-service.workload" -}}
{{ .Values.name }}-{{ .Values.component }}
{{- end }}

{{/*
Selector labels. Kept to the two keys the fleet dashboards and network
policies key on; do not add helm.sh/chart here, it changes every release.
*/}}
{{- define "meridian-service.selectorLabels" -}}
app.kubernetes.io/name: {{ .Values.name }}
app.kubernetes.io/component: {{ .Values.component }}
{{- end }}
