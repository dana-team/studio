{{- define "studio.name" -}}studio{{- end -}}

{{- define "studio.fullname" -}}
{{- if contains "studio" .Release.Name -}}{{ .Release.Name | trunc 63 | trimSuffix "-" }}{{- else -}}{{ printf "%s-studio" .Release.Name | trunc 63 | trimSuffix "-" }}{{- end -}}
{{- end -}}

{{- define "studio.selectorLabels" -}}
app.kubernetes.io/name: studio
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "studio.labels" -}}
{{ include "studio.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "studio.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}

{{- /* studio.yaml: the values' config, with the Capp-mode store on NFS. */ -}}
{{- define "studio.config" -}}
{{- $cfg := deepCopy .Values.config -}}
{{- $_ := required "config.publicURL is required" $cfg.publicURL -}}
{{- if eq .Values.deployAs "Capp" -}}
{{- $_ := set $cfg.store.options "journalMode" "delete" -}}
{{- end -}}
{{ toYaml $cfg }}
{{- end -}}

{{- /* The container, shared by the Deployment and the Capp. */ -}}
{{- define "studio.container" -}}
- name: studio
  image: {{ include "studio.image" . }}
  imagePullPolicy: {{ .Values.image.pullPolicy }}
  args: ["--config=/etc/studio/studio.yaml"]
  ports:
    - name: http1
      containerPort: 8080
      protocol: TCP
  env:
    {{- range list "STUDIO_MODEL_API_KEY" "STUDIO_GITLAB_TOKEN" "STUDIO_REGISTRY_PASSWORD" "STUDIO_GIT_CLONE_TOKEN" "STUDIO_APP_AUTH_KEY" }}
    - name: {{ . }}
      valueFrom:
        secretKeyRef:
          name: {{ $.Values.existingSecret }}
          key: {{ . }}
          optional: {{ eq . "STUDIO_MODEL_API_KEY" }}
    {{- end }}
    {{- if .Values.trustedCA.configMap }}
    # Go adds this file to the roots it reads from /etc/ssl/certs.
    - name: SSL_CERT_FILE
      value: /etc/studio-ca/{{ .Values.trustedCA.key }}
    {{- end }}
  volumeMounts:
    - name: config
      mountPath: /etc/studio
      readOnly: true
    - name: data
      mountPath: /var/lib/studio
    - name: tmp
      mountPath: /tmp
    {{- if .Values.trustedCA.configMap }}
    - name: trusted-ca
      mountPath: /etc/studio-ca
      readOnly: true
    {{- end }}
  livenessProbe:
    httpGet: { path: /healthz, port: http1 }
    periodSeconds: 20
  readinessProbe:
    httpGet: { path: /readyz, port: http1 }
    periodSeconds: 10
  resources:
    {{- toYaml .Values.resources | nindent 4 }}
  securityContext:
    allowPrivilegeEscalation: false
    readOnlyRootFilesystem: true
    runAsNonRoot: true
    capabilities: { drop: [ALL] }
{{- end -}}

{{- define "studio.configVolumes" -}}
- name: config
  configMap:
    name: {{ include "studio.fullname" . }}
- name: tmp
  emptyDir: {}
{{- if .Values.trustedCA.configMap }}
- name: trusted-ca
  configMap:
    name: {{ .Values.trustedCA.configMap }}
{{- end }}
{{- end -}}
