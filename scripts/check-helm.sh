#!/usr/bin/env bash
# Checks the studio Helm chart: lint, and what it renders in both modes.
# Needs helm 3. Run from anywhere: scripts/check-helm.sh
set -euo pipefail
chart="$(cd "$(dirname "$0")/.." && pwd)/deploy/helm/studio"
fail() { echo "check-helm: $*" >&2; exit 1; }
count() { grep -c -- "$2" <<<"$1" || true; }

[ -d "$chart" ] || fail "no chart at $chart"
capp=(--set config.publicURL=https://studio.apps.example.com --set config.console.url=https://console.apps.example.com --set capp.hostname=studio.apps.example.com
  --set capp.nfs.server=nfs.example.com --set capp.nfs.path=/exports/studio)
helm lint "$chart" "${capp[@]}" >/dev/null || fail "helm lint failed"

out=$(helm template studio "$chart" --namespace rcs-studio "${capp[@]}")
[ "$(count "$out" '^kind: Capp$')" = 1 ] || fail "want one Capp"
for k in Deployment StatefulSet Service Ingress PersistentVolumeClaim; do
  [ "$(count "$out" "^kind: $k\$")" = 0 ] || fail "studio runs only as a Capp: rendered a $k"
done
for v in STUDIO_MODEL_API_KEY STUDIO_GITLAB_TOKEN STUDIO_REGISTRY_PASSWORD STUDIO_GIT_CLONE_TOKEN STUDIO_APP_AUTH_KEY; do
  grep -A4 -- "- name: $v\$" <<<"$out" | grep -q 'name: studio-secrets' || fail "$v must come from existingSecret studio-secrets"
done
grep -q 'publicURL: https://studio.apps.example.com' <<<"$out" || fail "config not rendered into the ConfigMap"
grep -q 'url: https://console.apps.example.com' <<<"$out" || fail "config.console.url not rendered"
if helm template studio "$chart" "${capp[@]}" --set config.console.url= >/dev/null 2>&1; then
  fail "a render without config.console.url must fail"
fi
grep -q 'path: /var/lib/studio/studio.db' <<<"$out" || fail "store path must be on the NFS volume"
grep -q 'maxReplicas: 1' <<<"$out" || fail "the Capp must have maxReplicas: 1"
grep -q 'minReplicas: 1' <<<"$out" || fail "the Capp must not scale to zero"
grep -q 'journalMode: delete' <<<"$out" || fail "SQLite is on NFS: journalMode must be delete"
grep -q 'server: nfs.example.com' <<<"$out" || fail "the Capp needs the NFS volume"
grep -q 'hostname: studio.apps.example.com' <<<"$out" || fail "the Capp's route must use capp.hostname"
grep -q 'runAsUser:' <<<"$out" && fail "runAsUser is unset by default: the platform picks the UID"
uid=$(helm template studio "$chart" --namespace rcs-studio "${capp[@]}" --set runAsUser=1000680000)
grep -q 'runAsUser: 1000680000' <<<"$uid" || fail "runAsUser not rendered into the container's securityContext"

# Without jobs.enabled: no Fission objects and no jobs env.
for k in Environment Package Function TimeTrigger ServiceAccount ClusterRole; do
  [ "$(count "$out" "^kind: $k\$")" = 0 ] || fail "jobs are off by default: rendered a $k"
done
grep -q 'STUDIO_JOBS_TOKEN' <<<"$out" && fail "jobs are off by default: studio got STUDIO_JOBS_TOKEN"

# With jobs.enabled: the cron function, its RBAC, and studio's two env vars.
jobs=$(helm template studio "$chart" --namespace rcs-studio "${capp[@]}" --set jobs.enabled=true --set jobs.fission.image=registry.example.com/fission/node-env:1.0)
helm lint "$chart" "${capp[@]}" --set jobs.enabled=true --set jobs.fission.image=x >/dev/null || fail "helm lint (jobs) failed"
for k in Environment Package Function ServiceAccount ClusterRole ClusterRoleBinding; do
  [ "$(count "$jobs" "^kind: $k\$")" = 1 ] || fail "jobs: want one $k"
done
[ "$(count "$jobs" '^kind: TimeTrigger$')" = 3 ] || fail "jobs: want three TimeTriggers"
[ "$(count "$jobs" '^kind: HTTPTrigger$')" = 0 ] || fail "jobs: the function must not be reachable from outside (HTTPTrigger)"
for t in workspace-cleanup access-sync publish-tracking; do
  grep -q "name: studio-jobs-$t\$" <<<"$jobs" || fail "jobs: no TimeTrigger studio-jobs-$t"
done
grep -q 'url: "http://studio.rcs-studio.svc"' <<<"$jobs" || fail "jobs: the function must call studio in-cluster"
grep -q 'type: kubernetes.io/service-account-token' <<<"$jobs" || fail "jobs: no ServiceAccount token Secret"
grep -A4 -- '- name: STUDIO_JOBS_TOKEN$' <<<"$jobs" | grep -q 'name: studio-jobs-token' || fail "jobs: STUDIO_JOBS_TOKEN must come from studio-jobs-token"
grep -A4 -- '- name: STUDIO_SERVICE_TOKEN$' <<<"$jobs" | grep -q 'name: studio-jobs-sa-token' || fail "jobs: STUDIO_SERVICE_TOKEN must come from studio-jobs-sa-token"
literal=$(grep -A1 'type: literal' <<<"$jobs" | sed -n 's/^ *literal: *//p' | tr -d '"')
[ "$(base64 -d <<<"$literal")" = "$(cat "$chart/files/jobs.js")" ] || fail "jobs: the Package must carry files/jobs.js"
grep -q 'STUDIO_SERVICE_PASSWORD' <<<"$jobs" && fail "jobs: STUDIO_SERVICE_PASSWORD without config.jobs.serviceUser"
# capp-backend impersonates the ServiceAccount's username in Kubernetes RBAC
# mode, which needs impersonate on that ServiceAccount: granted only when
# capp-backend's own ServiceAccount is named.
[ "$(count "$jobs" '^kind: Role$')" = 0 ] || fail "jobs: no impersonation Role unless jobs.rbac.cappBackend is set"
imp=$(helm template studio "$chart" --namespace rcs-studio "${capp[@]}" --set jobs.enabled=true --set jobs.fission.image=x \
  --set jobs.rbac.cappBackend.namespace=capp-system --set jobs.rbac.cappBackend.serviceAccount=capp-backend)
[ "$(count "$imp" '^kind: Role$')" = 1 ] && [ "$(count "$imp" '^kind: RoleBinding$')" = 1 ] || fail "jobs: want the impersonation Role and RoleBinding"
grep -A12 'name: studio-jobs-impersonation$' <<<"$imp" | grep -q 'resourceNames: \[studio-jobs\]' || fail "jobs: impersonation must be limited to the studio-jobs ServiceAccount"
grep -A3 -- '- kind: ServiceAccount$' <<<"$imp" | grep -q 'namespace: capp-system' || fail "jobs: the impersonation RoleBinding must name capp-backend's ServiceAccount"
# An LDAP service user (config.jobs.serviceUser): its password from existingSecret, no ServiceAccount token.
ldap=$(helm template studio "$chart" --namespace rcs-studio "${capp[@]}" --set jobs.enabled=true --set jobs.fission.image=x --set config.jobs.serviceUser=svc-studio)
grep -A4 -- '- name: STUDIO_SERVICE_PASSWORD$' <<<"$ldap" | grep -q 'name: studio-secrets' || fail "jobs: serviceUser needs STUDIO_SERVICE_PASSWORD from existingSecret"
grep -q -- '- name: STUDIO_SERVICE_TOKEN$' <<<"$ldap" && fail "jobs: serviceUser and STUDIO_SERVICE_TOKEN together (the token would win)"
[ "$(count "$ldap" '^kind: ServiceAccount$')" = 0 ] || fail "jobs: serviceUser needs no ServiceAccount"
grep -A5 '^subjects:' <<<"$ldap" | grep -q 'name: svc-studio' || fail "jobs: the ClusterRole must be bound to config.jobs.serviceUser"
if helm template studio "$chart" "${capp[@]}" --set jobs.enabled=true >/dev/null 2>&1; then
  fail "jobs.enabled without jobs.fission.image must fail"
fi
node --test "$chart/files/jobs.test.mjs" >/dev/null || fail "jobs: node --test files/jobs.test.mjs failed"

if helm template studio "$chart" --set config.publicURL=x >/dev/null 2>&1; then
  fail "a render without capp.hostname and capp.nfs must fail"
fi
# The Capp's route is studio's only address: the API and the JWKS are
# served there, so publicURL must name it.
if helm template studio "$chart" --set config.publicURL=https://studio.example.com --set config.console.url=https://console.apps.example.com --set capp.hostname=studio.apps.example.com \
  --set capp.nfs.server=nfs.example.com --set capp.nfs.path=/exports/studio >/dev/null 2>&1; then
  fail "a publicURL other than https://<capp.hostname> must fail"
fi
echo "check-helm: ok"
