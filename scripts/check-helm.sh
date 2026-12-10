#!/usr/bin/env bash
# Checks the studio Helm chart: lint, and what it renders in both modes.
# Needs helm 3. Run from anywhere: scripts/check-helm.sh
set -euo pipefail
chart="$(cd "$(dirname "$0")/.." && pwd)/deploy/helm/studio"
fail() { echo "check-helm: $*" >&2; exit 1; }
count() { grep -c -- "$2" <<<"$1" || true; }

[ -d "$chart" ] || fail "no chart at $chart"
capp=(--set config.publicURL=https://studio.apps.example.com --set capp.hostname=studio.apps.example.com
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
grep -q 'path: /var/lib/studio/studio.db' <<<"$out" || fail "store path must be on the NFS volume"
grep -q 'maxReplicas: 1' <<<"$out" || fail "the Capp must have maxReplicas: 1"
grep -q 'minReplicas: 1' <<<"$out" || fail "the Capp must not scale to zero"
grep -q 'journalMode: delete' <<<"$out" || fail "SQLite is on NFS: journalMode must be delete"
grep -q 'server: nfs.example.com' <<<"$out" || fail "the Capp needs the NFS volume"
grep -q 'hostname: studio.apps.example.com' <<<"$out" || fail "the Capp's route must use capp.hostname"

if helm template studio "$chart" --set config.publicURL=x >/dev/null 2>&1; then
  fail "a render without capp.hostname and capp.nfs must fail"
fi
# The Capp's route is studio's only address: the UI, the API, /app-login and
# the JWKS are all served there, so publicURL must name it.
if helm template studio "$chart" --set config.publicURL=https://studio.example.com --set capp.hostname=studio.apps.example.com \
  --set capp.nfs.server=nfs.example.com --set capp.nfs.path=/exports/studio >/dev/null 2>&1; then
  fail "a publicURL other than https://<capp.hostname> must fail"
fi
echo "check-helm: ok"
