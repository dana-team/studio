# RCS Studio image: the studio binary and the packed ts-react-hono template.
# (Studio's UI is the RCS console's Studio section, in capp-frontend.) Build from the repository root:
#
#   docker build -t studio \
#     --build-arg GO_IMAGE=registry.internal/library/golang:1.27-alpine \
#     --build-arg NODE_IMAGE=registry.internal/library/node:24-alpine \
#     --build-arg RUNTIME_IMAGE=registry.internal/distroless/static:nonroot \
#     --build-arg GOPROXY=https://goproxy.internal \
#     --build-arg SDK_VERSION=0.3.1 \
#     --build-arg NPM_REGISTRY=https://npm.internal/ .
#
# Packing the template generates its package-lock.json against NPM_REGISTRY,
# so @rcs/sdk@SDK_VERSION must already be published there (docs/deployment.md
# §4.1). PACK_SKIP_LOCK=1 skips that step for a local build only: studio
# refuses to start with a template that has no lockfile, so mount a packed
# template over /opt/studio/templates/ts-react-hono to run such an image.
#
# No image, module source or registry has a public default (docs/deployment.md
# §3): GO_IMAGE (Go 1.27.1 or later), NODE_IMAGE (Node 24), RUNTIME_IMAGE (a
# static base with CA certificates and a non-root user) and GOPROXY (the Go
# module mirror) are required. The Go build uses the image's toolchain
# (GOTOOLCHAIN=local) and checks modules against go.sum only (GOSUMDB=off),
# so it contacts nothing but GOPROXY.
ARG GO_IMAGE
ARG NODE_IMAGE
ARG RUNTIME_IMAGE

FROM ${GO_IMAGE} AS build
ARG GOPROXY
RUN test -n "$GOPROXY" || { echo "build arg GOPROXY is required (the Go module mirror)" >&2; exit 1; }
ENV CGO_ENABLED=0 GOFLAGS=-trimpath GOTOOLCHAIN=local GOSUMDB=off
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

FROM ${RUNTIME_IMAGE}
COPY --from=build /out/studio /usr/local/bin/studio
COPY --from=template /out/ts-react-hono /opt/studio/templates/ts-react-hono
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/studio"]
CMD ["--config=/etc/studio/studio.yaml"]
