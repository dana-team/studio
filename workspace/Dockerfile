# RCS Studio workspace image: the workspace agent plus the template's
# dependencies, pre-installed, so a preview starts without network access.
# Build from the repository root:
#   docker build -f workspace/Dockerfile -t studio-workspace .
# In an air-gapped cluster, set BASE_IMAGE to the mirrored Node 24 image and
# NPM_REGISTRY to the internal npm mirror.
ARG BASE_IMAGE=node:24-alpine

FROM ${BASE_IMAGE} AS build
ARG NPM_REGISTRY
# The SDK version this image's template reports: a release passes its own
# version, the one it publishes the SDK under; unset, sdk/package.json's.
ARG SDK_VERSION
WORKDIR /src
COPY package.json package-lock.json tsconfig.base.json .npmrc ./
COPY sdk/package.json sdk/
COPY workspace/package.json workspace/
COPY templates/ts-react-hono/package.json templates/ts-react-hono/
RUN if [ -n "$NPM_REGISTRY" ]; then npm config set registry "$NPM_REGISTRY"; fi && npm ci
COPY schema schema
COPY sdk sdk
COPY workspace workspace
RUN npm run build -w sdk && npm run build -w workspace
# A standalone node_modules for the template: the lockfile-pinned tree, with
# the workspace links replaced by the built SDK. The agent gets its own copy
# of only its production dependencies, because studio runs "npm install" in
# the app, which may change the template's tree.
RUN mkdir -p /opt/template /opt/agent/node_modules \
 && cp -a node_modules /opt/template/node_modules \
 && rm -rf /opt/template/node_modules/@rcs /opt/template/node_modules/@rcs-template /opt/template/node_modules/@dana-team/sdk \
 && mkdir -p /opt/template/node_modules/@dana-team/sdk \
 && cp -a sdk/package.json sdk/dist /opt/template/node_modules/@dana-team/sdk/ \
 && if [ -n "$SDK_VERSION" ]; then (cd /opt/template/node_modules/@dana-team/sdk && npm pkg set version="$SDK_VERSION"); fi \
 && cp -a workspace/package.json workspace/dist /opt/agent/ \
 && npm ls --omit=dev --all --parseable -w workspace \
    | grep '/node_modules/' | grep -v '/node_modules/@rcs/' | grep -v '/node_modules/@dana-team/sdk' \
    | while read -r dir; do rel="${dir#/src/}"; mkdir -p "/opt/agent/$(dirname "$rel")"; cp -a "$dir" "/opt/agent/$rel"; done \
 && test -f /opt/agent/node_modules/tar/package.json && test -f /opt/agent/node_modules/http-proxy-3/package.json \
 && chmod -R g=u /opt/template

FROM ${BASE_IMAGE}
# The cluster may run the container as an arbitrary UID with GID 0 (OpenShift
# does), so what it writes belongs to group 0, with the owner's permissions:
# the app's tree and home in /workspace, and Vite's cache in the template's
# node_modules. Such a UID has no home directory of its own, and npm needs one.
COPY --from=build --chown=node:0 /opt/template /opt/template
COPY --from=build /opt/agent /opt/agent
RUN mkdir -p /workspace/app && chown -R node:0 /workspace && chmod -R g=u /workspace
COPY --chmod=0755 workspace/entrypoint.sh /usr/local/bin/workspace-entrypoint
ENV PORT=8080 PROJECT_DIR=/workspace/app HOME=/workspace
WORKDIR /workspace/app
USER node
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/workspace-entrypoint"]
