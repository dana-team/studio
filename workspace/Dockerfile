# RCS Studio workspace image: the workspace agent plus the template's
# dependencies, pre-installed, so a preview starts without network access.
# Build from the repository root:
#   docker build -f workspace/Dockerfile -t studio-workspace \
#     --build-arg BASE_IMAGE=registry.internal/library/node:24-alpine \
#     --build-arg NPM_REGISTRY=https://npm.internal/ .
# Both are required and have no public default (docs/deployment.md §3): the
# Node 24 image and the npm registry, normally your mirrors.
ARG BASE_IMAGE

FROM ${BASE_IMAGE} AS build
ARG NPM_REGISTRY
RUN test -n "$NPM_REGISTRY" || { echo "build arg NPM_REGISTRY is required (the npm mirror)" >&2; exit 1; }
WORKDIR /src
COPY package.json package-lock.json tsconfig.base.json .npmrc ./
COPY sdk/package.json sdk/
COPY workspace/package.json workspace/
COPY templates/ts-react-hono/package.json templates/ts-react-hono/
RUN npm config set registry "$NPM_REGISTRY" && npm ci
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
 && rm -rf /opt/template/node_modules/@rcs /opt/template/node_modules/@rcs-template \
 && mkdir -p /opt/template/node_modules/@rcs/sdk \
 && cp -a sdk/package.json sdk/dist /opt/template/node_modules/@rcs/sdk/ \
 && cp -a workspace/package.json workspace/dist /opt/agent/ \
 && npm ls --omit=dev --all --parseable -w workspace \
    | grep '/node_modules/' | grep -v '/node_modules/@rcs/' \
    | while read -r dir; do rel="${dir#/src/}"; mkdir -p "/opt/agent/$(dirname "$rel")"; cp -a "$dir" "/opt/agent/$rel"; done \
 && test -f /opt/agent/node_modules/tar/package.json && test -f /opt/agent/node_modules/http-proxy-3/package.json

FROM ${BASE_IMAGE}
COPY --from=build --chown=node:node /opt/template /opt/template
COPY --from=build /opt/agent /opt/agent
RUN mkdir -p /workspace/app && chown -R node:node /workspace
COPY --chmod=0755 workspace/entrypoint.sh /usr/local/bin/workspace-entrypoint
ENV PORT=8080 PROJECT_DIR=/workspace/app
WORKDIR /workspace/app
USER node
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/workspace-entrypoint"]
