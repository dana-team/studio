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

{{- /* studio.yaml: the values' config. The store is on NFS, where WAL is unsafe. */ -}}
{{- define "studio.config" -}}
{{- $cfg := deepCopy .Values.config -}}
{{- $_ := required "config.publicURL is required" $cfg.publicURL -}}
{{- $_ := required "config.console.url is required: the RCS console that serves studio's UI" $cfg.console.url -}}
{{- $_ := set $cfg.store.options "journalMode" "delete" -}}
{{ toYaml $cfg }}
{{- end -}}

{{- /* The Capp's container. */ -}}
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
    {{- if .Values.jobs.enabled }}
    # The background jobs (§8.13): the job endpoint's token, and studio's own
    # identity, which only the job runner uses.
    - name: STUDIO_JOBS_TOKEN
      valueFrom:
        secretKeyRef:
          name: {{ .Values.jobs.existingSecret }}
          key: STUDIO_JOBS_TOKEN
    {{- if .Values.config.jobs.serviceUser }}
    # An LDAP service user (config.jobs.serviceUser) logs in with its password.
    - name: STUDIO_SERVICE_PASSWORD
      valueFrom:
        secretKeyRef:
          name: {{ .Values.existingSecret }}
          key: STUDIO_SERVICE_PASSWORD
    {{- else }}
    - name: STUDIO_SERVICE_TOKEN
      valueFrom:
        secretKeyRef:
          name: studio-jobs-sa-token
          key: token
    {{- end }}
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
    {{- with .Values.runAsUser }}
    runAsUser: {{ . }}
    {{- end }}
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
