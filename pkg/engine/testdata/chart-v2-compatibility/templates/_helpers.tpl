{{- define "chart-v2-compatibility.greeting" -}}
{{ .Values.greeting }} {{ .Values.audience }}
{{- end -}}
