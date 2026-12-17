{{- /* Each image helper records its evaluated arguments, including computed names.
   The final manifest runs after the other module templates and is consumed by DMT. */ -}}
{{- define "_dmt_tracked_image" -}}
  {{- $args := index . 0 -}}
  {{- $ctx := index $args 0 -}}
  {{- $name := index $args 1 | trimAll "\"" -}}
  {{- $owner := $ctx.Chart.Name -}}
  {{- if index . 1 -}}
    {{- $owner = "common" -}}
  {{- else if gt (len $args) 2 -}}
    {{- $owner = index $args 2 -}}
  {{- end -}}
  {{- $digest := printf "sha256:%s" (sha256sum (printf "%s/%s" $owner $name)) -}}
  {{- if not (hasKey $ctx.Release "dmtImages") -}}
    {{- $_ := set $ctx.Release "dmtImages" (dict) -}}
  {{- end -}}
  {{- $_ := set $ctx.Release.dmtImages $digest (dict "module" $owner "name" $name) -}}
  {{- if not (index . 2) -}}
    {{- $base := "registry.example.com/deckhouse" -}}
    {{- with $ctx.Values.global }}{{- with .modulesImages }}{{- with .registry }}{{- with .base }}{{- $base = . }}{{- end }}{{- end }}{{- end }}{{- end -}}
    {{- printf "%s@" $base -}}
  {{- end -}}
  {{- $digest -}}
{{- end -}}
{{- define "helm_lib_module_image" -}}{{ include "_dmt_tracked_image" (list . false false) }}{{- end -}}
{{- define "helm_lib_module_image_no_fail" -}}{{ include "helm_lib_module_image" . }}{{- end -}}
{{- define "helm_lib_module_common_image" -}}{{ include "_dmt_tracked_image" (list . true false) }}{{- end -}}
{{- define "helm_lib_module_common_image_no_fail" -}}{{ include "helm_lib_module_common_image" . }}{{- end -}}
{{- define "helm_lib_module_image_digest" -}}{{ include "_dmt_tracked_image" (list . false true) }}{{- end -}}
{{- define "helm_lib_module_image_digest_no_fail" -}}{{ include "helm_lib_module_image_digest" . }}{{- end -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: dmt-image-trace
data:
  images: {{ .Release.dmtImages | default dict | toJson | quote }}
