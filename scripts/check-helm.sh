#!/usr/bin/env bash
# Checks the studio Helm chart: lint, and what it renders in both modes.
# Needs helm 3. Run from anywhere: scripts/check-helm.sh
set -euo pipefail
chart="$(cd "$(dirname "$0")/.." && pwd)/deploy/helm/studio"
fail() { echo "check-helm: $*" >&2; exit 1; }
count() { grep -c -- "$2" <<<"$1" || true; }

[ -d "$chart" ] || fail "no chart at $chart"
helm lint "$chart" --set config.publicURL=https://studio.example.com >/dev/null || fail "helm lint failed"

out=$(helm template studio "$chart" --namespace rcs-studio --set config.publicURL=https://studio.example.com)
[ "$(count "$out" '^kind: Deployment$')" = 1 ] || fail "want one Deployment"
[ "$(count "$out" '^kind: Capp$')" = 0 ] || fail "Deployment mode rendered a Capp"
grep -q '^  replicas: 1$' <<<"$out" || fail "Deployment must have replicas: 1"
for v in STUDIO_MODEL_API_KEY STUDIO_GITLAB_TOKEN STUDIO_REGISTRY_PASSWORD STUDIO_GIT_CLONE_TOKEN STUDIO_APP_AUTH_KEY; do
  grep -A4 -- "- name: $v\$" <<<"$out" | grep -q 'name: studio-secrets' || fail "$v must come from existingSecret studio-secrets"
done
[ "$(count "$out" '^kind: PersistentVolumeClaim$')" = 1 ] || fail "want the PVC"
[ "$(count "$out" '^kind: Service$')" = 1 ] || fail "want the Service"
grep -q 'publicURL: https://studio.example.com' <<<"$out" || fail "config not rendered into the ConfigMap"
grep -q 'path: /var/lib/studio/studio.db' <<<"$out" || fail "store path must be on the PVC"
grep -q 'terminationGracePeriodSeconds: 40' <<<"$out" || fail "grace period must cover the 30 s shutdown"

out=$(helm template studio "$chart" --namespace rcs-studio --set config.publicURL=https://studio.apps.example.com \
  --set deployAs=Capp --set capp.nfs.server=nfs.example.com --set capp.nfs.path=/exports/studio --set capp.hostname=studio.apps.example.com)
[ "$(count "$out" '^kind: Capp$')" = 1 ] || fail "deployAs=Capp must render a Capp"
[ "$(count "$out" '^kind: Deployment$')" = 0 ] || fail "deployAs=Capp rendered a Deployment"
[ "$(count "$out" '^kind: PersistentVolumeClaim$')" = 0 ] || fail "deployAs=Capp rendered a PVC"
grep -q 'maxReplicas: 1' <<<"$out" || fail "the Capp must have maxReplicas: 1"
grep -q 'minReplicas: 1' <<<"$out" || fail "the Capp must not scale to zero"
grep -q 'journalMode: delete' <<<"$out" || fail "Capp mode keeps SQLite on NFS: journalMode must be delete"
grep -q 'server: nfs.example.com' <<<"$out" || fail "Capp mode needs the NFS volume"

if helm template studio "$chart" --set deployAs=Capp --set config.publicURL=x >/dev/null 2>&1; then
  fail "deployAs=Capp without capp.nfs must fail"
fi
# The Capp's route is studio's only address: the UI, the API, /app-login and
# the JWKS are all served there, so publicURL must name it.
if helm template studio "$chart" --set deployAs=Capp --set config.publicURL=https://studio.example.com \
  --set capp.nfs.server=nfs.example.com --set capp.nfs.path=/exports/studio --set capp.hostname=studio.apps.example.com >/dev/null 2>&1; then
  fail "deployAs=Capp with a publicURL other than https://<capp.hostname> must fail"
fi
echo "check-helm: ok"
