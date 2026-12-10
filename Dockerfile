# RCS Studio image: the studio binary, its web UI and the packed
# ts-react-hono template. Build from the repository root:
#
#   docker build -t studio \
#     --build-arg SDK_VERSION=0.3.0 \
#     --build-arg NPM_REGISTRY=https://npm.example.com/ .
#
# Packing the template generates its package-lock.json against NPM_REGISTRY,
# so @rcs/sdk@SDK_VERSION must already be published there (docs/deployment.md
# §4.1). PACK_SKIP_LOCK=1 skips that step for a local build only: studio
# refuses to start with a template that has no lockfile, so mount a packed
# template over /opt/studio/templates/ts-react-hono to run such an image.
#
# Air-gapped builds: point GO_IMAGE, NODE_IMAGE and RUNTIME_IMAGE at the
# mirror, and GOPROXY at the Go module mirror (docs/deployment.md §3).
ARG GO_IMAGE=golang:1.27-alpine
ARG NODE_IMAGE=node:24-alpine
ARG RUNTIME_IMAGE=gcr.io/distroless/static:nonroot

FROM ${GO_IMAGE} AS build
ARG GOPROXY
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY schema schema
RUN go build -ldflags="-s -w" -o /out/studio ./cmd/studio

FROM ${NODE_IMAGE} AS template
ARG SDK_VERSION
ARG NPM_REGISTRY
ARG PACK_SKIP_LOCK
WORKDIR /src
COPY scripts/pack-template.mjs scripts/
COPY templates/ts-react-hono templates/ts-react-hono
RUN test -n "$SDK_VERSION" || { echo "build arg SDK_VERSION is required" >&2; exit 1; } \
 && if [ "$PACK_SKIP_LOCK" = "1" ]; then \
      node scripts/pack-template.mjs --sdk-version "$SDK_VERSION" --skip-lock --out /out/ts-react-hono; \
    else \
      node scripts/pack-template.mjs --sdk-version "$SDK_VERSION" --registry "$NPM_REGISTRY" --out /out/ts-react-hono; \
    fi

# The web UI. npm sees the repository's workspaces through their
# package.json files but installs only the web workspace's packages.
FROM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY
WORKDIR /src
COPY package.json package-lock.json .npmrc ./
COPY sdk/package.json sdk/
COPY templates/ts-react-hono/package.json templates/ts-react-hono/
COPY web web
RUN npm ci --workspace web --include-workspace-root=false --ignore-scripts \
      --registry="${NPM_REGISTRY:-https://registry.npmjs.org/}" \
 && npm run build -w web

FROM ${RUNTIME_IMAGE}
COPY --from=build /out/studio /usr/local/bin/studio
COPY --from=web /src/web/dist /opt/studio/web
COPY --from=template /out/ts-react-hono /opt/studio/templates/ts-react-hono
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/studio"]
CMD ["--config=/etc/studio/studio.yaml"]
