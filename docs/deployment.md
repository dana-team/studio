# Deploying RCS Studio

This guide lists everything RCS Studio needs to run, and how to configure each piece, in a cluster that may be air-gapped. It grows with the code: every component added to studio adds its section here in the same change.

| Status of this guide | |
|---|---|
| Covers | the app side: `@dana-team/sdk`, the `ts-react-hono` template, the workspace image (implementation plan 2) |
| Also | the studio service (plan 3), the login broker and background functions (plan 4). Studio's UI is the RCS console's Studio section (capp-frontend), §8.11. |

Each command below is marked **verified** (run while writing this guide, with the result shown) or **not verified** (needs a cluster or a registry that was not available).

---

## 1. Overview

```
                ┌──────────────────────── user's browser ───────────────────────┐
                │  Studio UI          preview iframe            generated app    │
                └─────┬───────────────────────┬─────────────────────────┬────────┘
                      │                       │ rcs_preview cookie      │ rcs_session cookie
                      ▼                       ▼                         ▼
 ┌──────────────── studio namespace ───┐ ┌── user's namespace (quota) ──────────────────────┐
 │ studio API (Go)    plan 3           │ │ workspace Capp (one per editing session)          │
 │ login broker (JWKS)        plan 4   │ │   workspace agent :8080 ─► Vite :5173 ─► API :3001│
 │ background functions (cfunc) plan 4 │ │ app main Capp (Hono + React, SQLite on NFS)       │
 └──────┬──────────────┬───────────────┘ │ app functions (cfunc / Fission) ─► main Capp data │
        │              │                 │ ImageBuild (image-builder-operator)               │
        ▼              ▼                 └───────────────────────────────────────────────────┘
   capp-backend      GitLab  ◄── app repos rcs-apps/<cluster>/<namespace>/<app>
   (all cluster      registry ◄── images  rcs-apps/<cluster>/<namespace>/<app>:<commit>
    access)          model API (OpenAI-compatible)
```

| Component | Runs as | Where | Built from |
|---|---|---|---|
| Studio API | a Capp, one replica, Helm chart `deploy/helm/studio` (§8.10) | studio's namespace | the repository's root `Dockerfile` (§4.4) |
| Studio UI | the **Studio** section of the RCS console (capp-frontend), lazy-loaded and shown when the console's `studioUrl` is set (§8.11) | the console's namespace | `capp-frontend/src/studio` |
| Login broker | the studio binary (API, JWKS) and the console's `/app-login` page | studio's namespace | this repository (§8.12) |
| Workspace (live preview) | Capp, one per editing session, `minScale: 1` | the user's namespace | `workspace/Dockerfile` (this guide, §4.2) |
| Generated app | Capp with `imageUpdate` | the user's namespace | the app repo's `Dockerfile`, built by an `ImageBuild` |
| App functions | cfunc functions (Fission) | the user's namespace | `functions/<name>/dist/index.js` in the app repo |
| Background jobs | cfunc functions with cron triggers | studio's namespace | the Helm chart's `files/jobs.js` (§8.13) |

Studio itself never talks to the Kubernetes API directly: every cluster operation goes through **capp-backend**, as the signed-in user. Generated apps go into **existing namespaces**, so they count against those namespaces' quotas.

---

## 2. Platform prerequisites

| Dependency | Version (tested or required) | Needed for | Notes |
|---|---|---|---|
| Kubernetes or OpenShift | Kubernetes ≥ 1.28 | everything | image-builder-operator's floor |
| Knative Serving | as required by container-app-operator | Capps | |
| container-app-operator | `main` at `fc644c3` or later (PR #778) | Capp `imageUpdate` (deploy by registry polling) | §5.1 |
| capp-backend | v1.4.0 or later: `GET /api/v1/auth/whoami` (PR #250), the `imagebuilds` resource with rebuild requests (PRs #264 and #265) and client labels with `?filter=` (PR #254) | all cluster access, identity, builds, app labels (§8.9) | §5.2 |
| Fission | the version cfunc supports (capp-backend docs mention v1.27.0) | app functions, background jobs (§8.13) | via capp-backend `resources.cfunc`; the jobs also need studio's namespace labelled `fission.io/enabled=true` under dynamic tenancy |
| image-builder-operator | v0.3.0 or later (tagged rebuild requests, PR #77) | building app images | §5.3 |
| ↳ Tekton Pipelines | v0.68.0 | image-builder-operator | |
| ↳ Shipwright Build | v0.17.0 | image-builder-operator | |
| ↳ cert-manager | v1.16.2 | image-builder-operator | |
| NFS server + export | NFSv4 recommended | app data (SQLite file) | §5.4 |
| GitLab | any recent version with the Groups and Members API | app repos, access sync | §7 |
| Container registry | OCI, with a robot account able to push under `rcs-apps/` | app images | §7 |
| npm registry mirror | Verdaccio, Nexus, Artifactory or similar | image builds, workspace `npm install` | §3.2 |
| OpenAI-compatible model API | a strong coding model, with streaming tool calls | the studio agent | §8.5 |
| Helm | 3.x (chart verified with 3.21) | installing studio | §8.10 |

**Two runtime constraints from the app side:**

- **Node 24** is the runtime for generated apps and for the workspace (your mirrored Node 24 image, §3.1). The SDK uses `node:sqlite`, which needs no native addon.
- **The cfunc Node flavor must run Node ≥ 20.** Function bundles are built for Node 20 and reach the app's data over HTTP with the global `fetch`. They never load `node:sqlite`, which only the main Capp uses.

---

## 3. Air-gapped installation

**Deployed, studio runs with no internet access.** That covers studio itself, the preview workspaces, the in-cluster builds of app images (ImageBuild), the generated apps and their functions: none of them reaches the internet, and every image, package source and endpoint they use is a setting that you point at a mirror or an internal service.

**Building studio's own images is not part of that.** The studio image and the workspace image are built on a connected machine (CI), so their Dockerfiles keep public defaults, and their build args only optionally name mirrors. The images are then pushed to your internal registry. The same holds for the other RCS components' images (§3.7).

This section lists everything the cluster needs mirrored (§3.1 to §3.4), every setting that names a mirror or a service (§3.5), the network paths that remain (§3.6) and the other RCS components' runtime defaults (§3.7).

### 3.1 Container images

Mirror these into your registry. "Setting" is where you give the mirrored reference. The settings used in the cluster have no public default; the build args of studio's own images (`NODE_IMAGE`, `GO_IMAGE`, `RUNTIME_IMAGE`, the workspace `BASE_IMAGE`) do, since those images are built on a connected machine.

| Image | Used by | Setting |
|---|---|---|
| Node 24 (`node:24-alpine`, or your hardened Node 24 base; it must trust your internal CA, §3.6) | template `Dockerfile`, workspace image, studio image's `template` stage | `template.options.baseImage` (§8.4; written into each new app's `Dockerfile`), workspace `--build-arg BASE_IMAGE`, studio `--build-arg NODE_IMAGE` |
| Go 1.27.4 or later (`golang:1.27-alpine`) | studio image `build` stage | `--build-arg GO_IMAGE` (§4.4) |
| a static base with CA certificates and a non-root user (`gcr.io/distroless/static:nonroot`) | studio image runtime | `--build-arg RUNTIME_IMAGE` (§4.4) |
| the studio image | the studio Capp | Helm `image.repository` (§8.10) |
| the workspace image | workspace Capps | `preview.options.image` (§8.6) |
| Fission Node environment image (Fission v2 interface, Node ≥ 20) | the cfunc `node` flavor (app functions) and studio's jobs function | capp-backend `resources.cfunc.registryPrefix` and `flavors.node.image` (§5.2); Helm `jobs.fission.image` (§8.13) |
| buildah, as referenced by the `buildah-strategy-managed-push` ClusterBuildStrategy | app image builds | `kubectl get clusterbuildstrategy buildah-strategy-managed-push -o yaml`, `image:` fields; edit the strategy to the mirror |
| Tekton, Shipwright and cert-manager release images | image-builder-operator | the `image:` fields of their release manifests for the versions in §2; rewrite them to the mirror, or use a registry mirror in the container runtime |
| image-builder-operator and its Helm chart | builds | chart `oci://ghcr.io/dana-team/helm-charts/image-builder-operator`: on a connected machine `helm pull` it, then `helm push` it to your OCI registry and set its image values to the mirror |
| capp-backend, the RCS console (capp-frontend), container-app-operator | the platform | their charts' `image.repository` (§3.7) |
| Buildpacks images (`buildpacks-v3` strategy) | **not needed**: every generated app has a `Dockerfile` (`buildFile: Present`) | — |

### 3.2 npm packages

Every npm package the template and the workspace need is pinned in the repository's `package-lock.json`. This prints the full list as `name@version`, including the native binaries of every platform (esbuild, rolldown, lightningcss, TypeScript 7). Mirror all of them, because the build runs on Alpine (musl) and developers may run on other platforms. **Verified** (211 packages at the time of writing):

```bash
node -e '
const lock = require("./package-lock.json");
const out = new Set();
for (const [path, p] of Object.entries(lock.packages)) {
  if (!path.includes("node_modules/") || p.link || !p.version) continue;
  out.add(path.slice(path.lastIndexOf("node_modules/") + 13) + "@" + p.version);
}
console.log([...out].sort().join("\n"));' > npm-mirror-list.txt
```

Load the list into your mirror the way your mirror expects, for example by running `npm cache add <name>@<version>` for each line on a connected machine and importing the cache. Mirror **`@dana-team/sdk`** too, at the version the studio image pins (§4.1): it is on the public npm registry, and generated apps install it from your mirror.

Packages a generated app adds later are limited to the allow-list in the template's `AGENTS.md`. Adding a package to that list means mirroring it first.

### 3.3 npm install scripts

npm's `allowScripts` blocks esbuild's `postinstall` script. That is harmless: the script only optimizes how the binary is found, and esbuild works without it (verified by every template build in this guide). Do not allow install scripts in the mirror on esbuild's account.

### 3.4 Go modules

Go modules are needed only to build the studio image, on a connected machine; `GOPROXY` is optional. No Go module is downloaded at runtime.

### 3.5 Settings that name a mirror or a service

| Setting | Names | Where |
|---|---|---|
| studio image build arg `NPM_REGISTRY` | the registry the template's lockfile is generated against: the public npm registry in a release, whose URLs npm rewrites to the cluster's mirror; name your mirror here only if it is reachable from the build (the other build args are optional, §4.4) | §4.4 |
| `template.options.baseImage`, `template.options.npmRegistry` | the Node 24 image and npm mirror of every new app: written into its `Dockerfile` (`ARG` defaults) and `.npmrc` | §8.4 |
| `preview.options.image` | the workspace image | §8.6 |
| `registry.host` | the registry app images are pushed to and pulled from | §8.9 |
| `cappBackend.url` | capp-backend | §5.2 |
| `git.options.url` | GitLab | §8.3 |
| `model.options.baseURL` | the OpenAI-compatible model endpoint (in the cluster or on your network) | §8.5 |
| `console.url`, `publicURL` | the console and studio's own URL (app login) | §8.11, §8.12 |
| Helm `image.repository`, `jobs.fission.image`, `trustedCA` | the studio image, the jobs function's environment image, your internal CA | §8.10, §8.13 |
| `@dana-team/sdk` on the npm mirror | the SDK every app installs | §4.1 |

The schema reference at the top of each app's `rcs-app.yaml` points into the app's own `node_modules/@dana-team/sdk`, so editors validate it offline. The schema's `$id` (`https://github.com/dana-team/studio/...`) is an identifier only: studio and the SDK compile the schema from the file and fetch nothing.

### 3.6 What still crosses the network

Only these connections exist, all inside your network:

| From | To | For |
|---|---|---|
| studio | capp-backend, GitLab (HTTPS), the model endpoint | everything studio does (it never calls the Kubernetes API) |
| workspace pods | the npm mirror | `npm install` after the agent adds a dependency (§4.2) |
| image builds (buildah) | GitLab, the registry, the npm mirror | cloning the app, pulling `BASE_IMAGE`, `npm ci`, pushing the image |
| container-app-operator | the registry | `imageUpdate` polling (§5.1) |
| app functions (Fission) | the app's Capp (`RCS_DATA_URL`, cluster-local) | data |
| browsers | the console, studio, apps and workspaces | the UI, app login, previews |

Every one of these can use a private CA: give studio the CA with Helm `trustedCA` (§8.10); bake it into the mirrored Node 24 image so that `npm ci` in builds and `npm install` in workspaces trust the npm mirror; configure buildah's strategy and the container runtime to trust the registry.

Generated code follows the same rule: the template's `AGENTS.md` tells the coding agent that apps load no scripts, styles, fonts or images from another site and call no service outside the cluster.

### 3.7 Other RCS components

Studio depends on capp-backend, the RCS console (capp-frontend) and container-app-operator. Their images are built on a connected machine too; these are the defaults that matter in a disconnected cluster:

| Component | Default that reaches the internet | Set it to your mirror |
|---|---|---|
| capp-backend chart | `image.repository: ghcr.io/dana-team/capp-backend` | `image.repository` |
| capp-backend chart values | `resources.cfunc.registryPrefix: ghcr.io/fission` (the Fission environment images) | `resources.cfunc.registryPrefix` |
| capp-backend `/docs` | the embedded Scalar bundle loads fonts from `fonts.scalar.com` and sends "Send request" calls (with their `Authorization` header) through `proxy.scalar.com` | capp-backend change: `withDefaultFonts: false` and `proxyUrl: ""` in the page's Scalar configuration (`docs/review/2026-12-11-pre-production-review.md`) |
| RCS console chart | `image.repository: ghcr.io/dana-team/capp-frontend` | `image.repository` |
| container-app-operator chart | `ghcr.io/dana-team/container-app-operator` | the chart's image values |

---

## 4. Building and publishing the artifacts

All commands run from the studio repository root.

### 4.1 `@dana-team/sdk`

```bash
npm ci                     # verified
npm test                   # verified: builds the SDK, then 100 SDK + 30 workspace + 15 template tests pass (studio's UI tests live in capp-frontend)
npm run build -w sdk       # verified: sdk/dist, including dist/rcs-app.schema.json
npm pack -w sdk            # dana-team-sdk-0.3.1.tgz (dist + package.json)
```

The package is `@dana-team/sdk`, on the public npm registry. A release (`.github/workflows/release.yaml`) publishes it there under the release's own version (tag `v0.4.1` publishes `0.4.1`; a prerelease such as `v0.5.0-rc.1` goes out under the `next` dist-tag) before it builds the studio and workspace images, which pin that version, and skips the publish when the version is already on npm. The version in `sdk/package.json` is only for local builds. It publishes with npm trusted publishing, so no token is stored: the package's settings on npmjs.com name `dana-team/studio` and the workflow file `release.yaml` as its trusted publisher. The first version is published by hand, because a package has no settings before it exists. In a disconnected cluster, your npm mirror serves it like any other public package (§3.2). The repository's `schema/rcs-app.schema.json` is copied into the package at build time; studio's Go core reads the same file from the repository.

**Version rule:** the template's `package.json` says `"@dana-team/sdk": "*"`. The studio image build packs the template once (the root `Dockerfile`, §4.4, runs it):

```bash
node scripts/pack-template.mjs --sdk-version 0.3.1 --registry "$NPM_REGISTRY" \
  --out /opt/studio/templates/ts-react-hono
```

It copies `templates/ts-react-hono` without `node_modules`, the top `dist/` and `.data/`, pins `"@dana-team/sdk"` to the given version, and runs `npm install --package-lock-only --ignore-scripts` against the registry. Every app studio creates starts from that `package.json` and `package-lock.json`. So **the SDK version must be on that registry before the studio image is built**: the lockfile step fails without it. A release packs against the public npm registry (the repository variable `NPM_REGISTRY` overrides it), so the lockfile names `registry.npmjs.org`, which npm rewrites to whatever registry an app's `.npmrc` configures. Studio refuses to start with a template folder that has no `package-lock.json` ("template is not packed").

### 4.2 Workspace image

```bash
docker build -f workspace/Dockerfile \
  --build-arg BASE_IMAGE=registry.internal/library/node:24-alpine \
  --build-arg NPM_REGISTRY=https://npm.internal/ \
  -t registry.internal/rcs-studio/workspace:<version> .
docker push registry.internal/rcs-studio/workspace:<version>
```

Both build args are optional: `BASE_IMAGE` defaults to `node:24-alpine` and npm uses its public registry without `NPM_REGISTRY`, because the image is built on a connected machine (§3). Verified with the default `BASE_IMAGE` and no `NPM_REGISTRY`, using Docker 29.9.3 (image size 415 MB). The push is not verified.

The image contains:

- the workspace agent in `/opt/agent`, with its own production dependencies (`tar`, `http-proxy-3`) in `/opt/agent/node_modules`;
- the template's dependencies, pre-installed from the lockfile, in `/opt/template/node_modules`. A preview starts without network access.
- an entrypoint that links `/workspace/app/node_modules` to `/opt/template/node_modules` and starts the agent.

When the agent adds a dependency, studio runs `install` (`npm install --prefer-offline`) in the app. npm then replaces the link with the app's own `node_modules` and downloads what is not in the image, so **workspace pods need egress to the npm mirror** (the app's `.npmrc` names it, §8.4). The agent's own dependencies are not affected (verified: `install` in a packed template, then `/opt/agent/node_modules/tar` and `http-proxy-3` still present and the agent still answering).

It runs as user `node` and listens on `PORT` (8080). It also runs as an arbitrary UID with GID 0, as OpenShift assigns: what it writes (`/workspace`, which is also its `HOME`, and `/opt/template`) belongs to group 0 and is group-writable. Where the cluster sets `runAsUser`, leave `runAsGroup` unset or `0`. Verified with the smoke test below plus `-u 1000730000:0`.

| Workspace env | Default | Meaning |
|---|---|---|
| `WORKSPACE_TOKEN` | required | Bearer token for the agent API `/_ws/*`. Studio generates one per session; the agent refuses to start without it. The agent removes it from the environment of the app's processes (the dev server and the allow-listed commands). They run as the same user, so this keeps it out of generated code's reach only by default, not against code that reads `/proc/1/environ`. |
| `PORT` | `8080` | listen port |
| `PROJECT_DIR` | `/workspace/app` | where the app tree lives |
| `PREVIEW_COOKIE_SECURE` | `true` | `rcs_preview` cookie is `SameSite=None; Secure; Partitioned`, so it works inside Studio's iframe even across sites. Set `false` **only** when the workspace is served over plain HTTP. |
| `RCS_PREVIEW_USER`, `RCS_PREVIEW_GROUPS` | `preview`, none | the identity the preview app sees (set by studio to the signed-in user); the agent reports it at `GET /_ws/info` as `{previewUser, previewGroups}` |

The workspace must be reachable by the user's browser on its Knative default hostname with TLS. Only studio calls `/_ws/*`; the browser reaches everything else only after the one-time link login (`/_rcs/preview-login`).

**Smoke test** (verified):

```bash
docker run --rm -d -p 18080:8080 -e WORKSPACE_TOKEN=t -e PREVIEW_COOKIE_SECURE=false --name ws <workspace image>
tar czf - -C templates/ts-react-hono --exclude node_modules --exclude dist --exclude .data . \
  | curl -s -o /dev/null -w '%{http_code}\n' -X PUT -H 'Authorization: Bearer t' --data-binary @- localhost:18080/_ws/tree   # 204
curl -s -H 'Authorization: Bearer t' localhost:18080/_ws/files                                                           # lists rcs-app.yaml
curl -s -H 'Authorization: Bearer t' localhost:18080/_ws/info                                                            # {"previewUser":"","previewGroups":[]}
P=$(curl -s -X POST -H 'Authorization: Bearer t' localhost:18080/_ws/preview-link | sed 's/.*"path":"\([^"]*\)".*/\1/')
C=$(curl -s -o /dev/null -D - "localhost:18080$P" | grep -i set-cookie | sed 's/^[^:]*: \([^;]*\);.*/\1/')
curl -s -b "$C" localhost:18080/api/me                                                                                    # {"username":"preview","groups":[]}
curl -s -X POST -H 'Authorization: Bearer t' -d '{"command":"test"}' localhost:18080/_ws/exec                             # exitCode 0
docker rm -f ws
```

### 4.3 Generated app images

These are built in the cluster by an `ImageBuild` from each app repo's `Dockerfile`, which takes `BASE_IMAGE` and `NPM_REGISTRY` build args. Studio writes your mirrors into each new app's `Dockerfile` (the `ARG` defaults) and `.npmrc` when it creates the repository, from `template.options.baseImage` and `npmRegistry` (§8.4), because the ImageBuild API has no build-args field. Builds therefore use your mirrors with no ClusterBuildStrategy change; moving a mirror later means editing those two lines in each app. The Dockerfile was verified locally: it builds a 265 MB image that runs as `node` and serves the API and the web app. That test used the SDK from a packed tarball in place of the registry.

### 4.4 Studio image

```bash
docker build \
  --build-arg SDK_VERSION=0.3.1 \
  --build-arg NPM_REGISTRY=https://npm.internal/ \
  --build-arg GO_IMAGE=registry.internal/library/golang:1.27-alpine \
  --build-arg NODE_IMAGE=registry.internal/library/node:24-alpine \
  --build-arg RUNTIME_IMAGE=registry.internal/distroless/static:nonroot \
  --build-arg GOPROXY=https://goproxy.internal \
  -t registry.internal/rcs-studio/studio:<version> .
docker push registry.internal/rcs-studio/studio:<version>
```

Stages:

1. **`build`** compiles a static binary (`CGO_ENABLED=0`). Verified: the same `go build` outside Docker gives a statically linked binary.
2. **`template`** runs `scripts/pack-template.mjs` (§4.1) into `/opt/studio/templates/ts-react-hono`. It needs `@dana-team/sdk@SDK_VERSION` on the mirror. `--build-arg PACK_SKIP_LOCK=1` skips the lockfile for a local build only; studio refuses to start with that template unless you mount a packed one over it. Verified outside Docker, with `--skip-lock`.
3. The **runtime** stage contains only the binary (`/usr/local/bin/studio`) and the template. It runs as user 65532 and listens on 8080. Studio runs no other program: git is go-git in the process, SQLite is pure Go.

The image build args are optional (`GO_IMAGE`, `NODE_IMAGE` and `RUNTIME_IMAGE` default to the public images, and Go uses its public proxy without `GOPROXY`), because the image is built on a connected machine (§3). `NPM_REGISTRY` names the registry the template's `package-lock.json` is generated against: the public npm registry, or a mirror the build can reach that holds `@dana-team/sdk` (§4.1). **Verified** with Docker 29.9.3 against the public registries, before those defaults were removed, with `--build-arg PACK_SKIP_LOCK=1` (no mirror holds `@dana-team/sdk` there) and the smoke test below with a packed template mounted over the image's. Plan 4 verified that build; plan 3 could only run the stage commands one by one.

**Smoke test:**

```bash
openssl genpkey -algorithm ed25519 -out /tmp/app-auth.pem
docker run --rm -d -p 18080:8080 --name studio \
  -e STUDIO_GITLAB_TOKEN=x -e STUDIO_GIT_CLONE_TOKEN=x -e STUDIO_REGISTRY_PASSWORD=x \
  -e STUDIO_APP_AUTH_KEY="$(cat /tmp/app-auth.pem)" \
  -v "$PWD/config/studio.example.yaml:/etc/studio/studio.yaml:ro" \
  -v /tmp/studio-data:/var/lib/studio \
  registry.internal/rcs-studio/studio:<version>
curl -s localhost:18080/healthz           # ok
curl -s localhost:18080/api/v1/me         # 401 UNAUTHORIZED: a capp-backend token is required
curl -s localhost:18080/                  # 404 NOT_FOUND: studio serves no UI (the RCS console does, §8.11)
docker rm -f studio
```

The example config's store path is `/var/lib/studio/studio.db`. The mounted directory must be writable by UID 65532. An image built with `PACK_SKIP_LOCK=1` also needs a packed template mounted at `/opt/studio/templates/ts-react-hono`. Verified outside Docker: the binary with the example config, and with the chart's rendered config, answers `/healthz` 200 and shuts down on SIGTERM.

---

## 5. Cluster configuration

### 5.1 container-app-operator: polling interval

Studio deploys by updating an image tag that the Capp tracks (`imageUpdate`), not by editing the Capp. The delay between a finished build and the new version serving is the polling interval. The default is 5 minutes; set it to the minimum, 1 minute. The operator reads the CappConfig named `capp-config` in `container-app-operator-system`:

```yaml
apiVersion: rcs.dana.io/v1alpha1
kind: CappConfig
metadata:
  name: capp-config
  namespace: container-app-operator-system
spec:
  imageUpdate:
    pollInterval: 1m      # minimum 1m; default 5m
```

The `imageUpdate` Secret is used **only** to look up tags in the registry, never to pull. Pulls need an image pull secret or ServiceAccount set-up in the namespace (§6).

### 5.2 capp-backend

Studio calls capp-backend as the signed-in user. It needs the following enabled (Helm values of `helm/capp-backend`):

```yaml
config:
  authorization:
    mode: kubernetes            # or backend-policy; both supported
  auth:
    mode: openshift             # or ldap. passthrough cannot identify users: whoami answers 501 and studio cannot work
  resources:
    namespaces: { enabled: true }
    capps: { enabled: true }
    capprevisions: { enabled: true }
    cfunc:
      enabled: true
      registryPrefix: "registry.internal/fission"   # where the Fission images are mirrored
      imagePullSecret: ""        # Secret name, must exist in every namespace with a pool
      defaultSize: small
      sizes:
        small:
          requests: { cpu: "100m", memory: "128Mi" }
          limits: { cpu: "500m", memory: "256Mi" }
      flavors:
        node:
          image: "node-env:<tag>"      # Fission v2 interface, Node >= 20; no buildImage needed
          runtimeEnv:
            - { name: NODE_EXTRA_CA_CERTS, value: /etc/cfunc/trusted-ca/ca-bundle.crt }   # only with trustedCA
      functions:
        enabled: true
        git:
          baseURL: "https://gitlab.internal"   # the GitLab that holds rcs-apps/…; https only
          username: "oauth2"
    imagebuilds:
      enabled: true
secret:
  cfuncGitToken: "<GitLab token with read access to every rcs-apps repo>"
```

Notes:

- **Functions need no build image.** Each app function is committed as a single bundled file, `functions/<name>/dist/index.js`, under the 256 KiB cfunc literal limit. Studio sends the `dist` folder with `build: false`, so Fission never builds TypeScript. The Node flavor needs only `image`.
- `resources.cfunc.onboardNamespaces: true` only if Fission runs with `tenancy.mode=dynamic`.
- With a private CA, set `resources.cfunc.trustedCA.configMap` and the flavor's `runtimeEnv` as shown. Functions call the app's main Capp over HTTPS only when you route them that way; the default internal URL is plain cluster HTTP.
- In backend-policy mode, users need **editor** bindings in their namespace to create Capps, functions, Secrets and ImageBuilds through studio.

### 5.3 image-builder-operator

1. Install the prerequisites at the versions in §2. Use `make prereq` in the operator repo, or the release manifests with mirrored images.
2. Install the operator. This is **not verified** here:

   ```bash
   helm install image-builder-operator oci://ghcr.io/dana-team/helm-charts/image-builder-operator \
     --version <version> --create-namespace --namespace image-builder-operator-system
   ```

3. Make sure an `ImageBuildPolicy` exists. The Helm chart creates one by default. Generated apps always ship a Dockerfile, so only the `present` strategy is used:

   ```yaml
   apiVersion: build.dana.io/v1alpha1
   kind: ImageBuildPolicy
   metadata:
     name: default
   spec:
     clusterBuildStrategy:
       buildFile:
         present: buildah-strategy-managed-push
         absent: buildpacks-v3        # unused by studio apps
     retention:
       succeededLimit: 10
   ```

4. The buildah strategy needs the mirrored buildah image, and the registry must be reachable from build pods.

Studio never uses ImageBuild push triggers (`rebuild.mode: OnPush`): on publish it sets `spec.source.git.revision` to the merged commit SHA and asks capp-backend for a rebuild tagged with that SHA. Do not configure GitLab webhooks for app repos.

### 5.4 NFS for app data

Each generated app stores its data in one SQLite file on NFS, mounted into its main Capp through `volumesSpec.nfsVolumes`. The main Capp runs **one replica** so that the file has a single writer. Functions reach the data through the main Capp's internal endpoint, never the file.

| Setting | Value |
|---|---|
| Export layout | `<export>/<cluster>/<namespace>/<app>_<id>/`, where `<id>` is the app's GitLab project id, so a new app with a deleted app's name gets a new directory; apps created before studio recorded this id keep `<app>/`. Studio creates the directory through the Capp's NFS volume |
| Permissions | writable by the UID the app runs as (`node`, UID 1000 in `node:24-alpine`), or `root_squash` off with group-writable directories |
| Locking | the SQLite file uses a rollback journal (`journal_mode=DELETE`, not WAL), with a 10 s busy timeout. It needs working POSIX locks on the export: NFSv4, or NFSv3 with `lockd`. |
| Capacity | `nfs.capacity` in studio's config (default `1Gi`), the same for every app, requested in the Capp's NFS volume `data` |
| Mount | `/data` in the main Capp; the database is `/data/app.db` |

If an app logs `database is locked`, see §10.

---

## 6. Per-namespace prerequisites

Generated apps go into namespaces that already exist. Studio checks each namespace and offers to create what is missing, **as the user**, through capp-backend:

- `GET /api/v1/clusters/<cluster>/namespaces/<ns>/prerequisites` lists the items below with `status` `ok`, `missing` or `info`, and whether studio can fix it.
- `POST …/prerequisites/fix` creates only the missing fixable items. An existing Secret is never overwritten, and one failure (for example a 403 because the user may not create Secrets there) does not stop the others; the item shows capp-backend's message.

| Item (`id`) | Created by studio | What it is | Used for |
|---|---|---|---|
| `registry-secret` | yes | Secret `studio-registry`, type `kubernetes.io/dockerconfigjson`, key `.dockerconfigjson` for the registry host | ImageBuild push, Capp `imageUpdate` tag lookup |
| `git-secret` | yes | Secret `studio-git`, type `kubernetes.io/basic-auth`, keys `username`/`password` | ImageBuild clones the app repo |
| `cfunc-pool` | yes | cfunc pool `cfunc.pool` (default `studio-node`) with flavor `cfunc.flavor` (default `node`), `poolSize: 1` | app functions |
| `nfs` | no (`info`) | whether studio's top-level `nfs` is configured | app data; publishing needs it |
| `quota` | no (`info`) | the namespace quota and its usage | the workspace Capp (`minScale: 1` while editing) and the app |

Not checked: the Capp's **image pull** credential. The `imageUpdate` Secret is never used for pulls, so the namespace's default ServiceAccount needs `imagePullSecrets: [studio-registry]` (or a cluster-wide pull credential for the registry). Set it once per namespace:

```bash
kubectl -n <ns> patch serviceaccount default -p '{"imagePullSecrets":[{"name":"studio-registry"}]}'
```

The user who runs the fix needs, in capp-backend: create Secrets and cfunc pools in the namespace (an editor in backend-policy mode). Creating a pool may also label the namespace for Fission when capp-backend's `resources.cfunc.onboardNamespaces` is on.

---

## 7. Credentials and the shared-credential risk

| Credential | Scopes | Used for | Stored in |
|---|---|---|---|
| Registry robot account | push and pull under `rcs-apps/` | ImageBuild push, imageUpdate lookup, pulls | studio env `STUDIO_REGISTRY_PASSWORD`, `credentials.options.registry.username` (`.host` defaults to `registry.host` and must equal it); copied into Secret `studio-registry` in each namespace (§6) |
| GitLab token (studio) | `api`, Owner of the `rcs-apps` top-level group: create groups and projects, manage members, push | creating repos, pushing generated code, access sync | studio env `STUDIO_GITLAB_TOKEN` (§8.3) |
| GitLab clone credential (builds) | `read_repository` on `rcs-apps` | ImageBuild clones the app repo | studio env `STUDIO_GIT_CLONE_TOKEN`, username `credentials.options.git.username`; copied into Secret `studio-git` in each namespace (§6) |
| GitLab token (cfunc) | read on every `rcs-apps` repo | cfunc clones function code | capp-backend `secret.cfuncGitToken` |
| Model API key | the coding model | the studio agent | studio env `STUDIO_MODEL_API_KEY` |
| Login broker signing key | Ed25519 private key (PKCS#8 PEM) | signs the login tokens of generated apps (§8.12) | studio env `STUDIO_APP_AUTH_KEY`; make one with `openssl genpkey -algorithm ed25519`. Rotating it logs every app user out once. |
| Jobs token | shared secret between the jobs' scheduler and studio | authenticates `POST /internal/jobs/:name` (§8.13) | studio env `STUDIO_JOBS_TOKEN`, the same value in the scheduler's Secret `studio-jobs-token`; make one with `openssl rand -hex 32` |
| Studio service credential | the jobs' verbs only (§8.13) | the background jobs, and nothing else: no interactive route uses it | studio env `STUDIO_SERVICE_TOKEN` (a ServiceAccount token), or `jobs.serviceUser` plus `STUDIO_SERVICE_PASSWORD` (an LDAP service user) |

> **Risk (accepted for the POC):** studio's `shared` CredentialProvider copies **one** registry robot and **one** GitLab credential into every namespace that uses studio. Anyone who can create an ImageBuild or read Secrets in one of those namespaces can therefore push over another team's image, or clone another namespace's repository through a build.
>
> **Override:** write another `CredentialProvider` adapter in studio's Go core (`internal/ports.CredentialProvider`: `NamespaceSecrets(ctx, cluster, namespace)` and `Refs()`), e.g. one registry robot per namespace or one GitLab deploy token per group, register it, and select it with `credentials.driver` in studio's configuration. Nothing else changes. The POC adapter is:
>
> ```yaml
> credentials:
>   driver: shared
>   options:
>     registry: { username: studio-robot }   # host: registry.host; password: STUDIO_REGISTRY_PASSWORD
>     git: { username: studio-clone }                                    # token: STUDIO_GIT_CLONE_TOKEN
> ```
>
> Rotating a shared credential: update studio's Secret and restart studio, then delete `studio-registry` / `studio-git` in each namespace and run the fix again (studio never overwrites an existing Secret).

---

## 8. Studio service configuration

Studio reads one YAML file (`studio --config <path>`; every key is shown in [`config/studio.example.yaml`](../config/studio.example.yaml)) plus secrets from environment variables. A secret-looking key (`apiKey`, `token`, `password`, `secret`) under any adapter's `options` is refused at startup. An unknown key fails startup with an error naming it (a typo is never silently a default); keys under a port's `options` are checked by its adapter.

Each integration is a *port* with an adapter chosen by `driver`, and adapter settings under `options`:

```yaml
store:
  driver: sqlite
  options: { path: /var/lib/studio/studio.db }
```

The subsections below (8.2 to 8.9) describe each port's POC adapter; §8.10 installs studio with Helm.

- **Login broker keys and JWKS:** studio signs app login tokens with `STUDIO_APP_AUTH_KEY` and serves the public key at `<publicURL>/.well-known/jwks.json` (§8.12). Generated apps read `RCS_AUTH_ISSUER`, `RCS_AUTH_JWKS_URL` and `RCS_AUTH_LOGIN_URL` from it.
- **Background jobs:** workspace cleanup, access sync and publish tracking (§8.13), and forgetting deleted apps once GitLab has removed their project.

### 8.1 Generated app runtime contract

Studio sets these on every generated app. They are listed here so operators can debug an app.

Functions get no environment variables of their own (cfunc mounts Secrets, it does not set env), so their values come from the files of `/secrets/<namespace>/studio-rt-<app>/`, the runtime Secret `studio-rt-<app>` as Fission mounts it. The SDK reads them at start (`mountedEnv`), and a real environment variable wins over a file. `RCS_SECRETS_ROOT` moves the `/secrets` root (tests only). If the same app's Secret is mounted from two namespaces, the SDK refuses to start.

| Variable | Main Capp | Functions | Workspace (preview) |
|---|---|---|---|
| `PORT` | `8080` | — | — |
| `RCS_APP_ID` | `<cluster>/<namespace>/<app>` | same (file) | — |
| `RCS_DATA_PROVIDER` | `sqlite` | `http` (file) | `sqlite` (throwaway file in `.data/`) |
| `RCS_DATA_SQLITE_PATH` | `/data/app.db` (the NFS volume) | — | default |
| `RCS_DATA_URL` | — | the main Capp's internal URL + `/_rcs/data` (file) | — |
| `RCS_DATA_TOKEN` | from the runtime Secret `studio-rt-<app>` (`secretKeyRef`); the endpoint refuses to start without it | same value (file) | random |
| `RCS_AUTH_MODE` | `broker` | — | `preview` |
| `RCS_AUTH_ISSUER`, `RCS_AUTH_JWKS_URL`, `RCS_AUTH_LOGIN_URL` | `<publicURL>`, `<publicURL>/.well-known/jwks.json`, `<console.url>/app-login` (studio's login broker, §8.12) | — | — |
| `RCS_MANIFEST_PATH` | default `./rcs-app.yaml` | not used: the manifest is built into the bundle | default |

Fixed paths in every app: `/_rcs/data` (internal data endpoint, bearer token), `/_rcs/auth/callback` (login callback), `/api/me` (current user). On the workspace: `/_ws/*` (agent API) and `/_rcs/preview-login`.

**App login (SDK 0.3.0 and later).** A browser without a valid session that asks for a page is sent to `RCS_AUTH_LOGIN_URL?app=<id>&return=<path>&state=<state>`, and the app sets two cookies over the flow:

| Cookie | Holds | Attributes |
|---|---|---|
| `rcs_login_state` | 32 random bytes (base64url), set before the redirect to login | `HttpOnly; Secure; SameSite=None; Path=/_rcs/auth/callback; Max-Age=600` (in `NODE_ENV=development`: `SameSite=Lax`, not `Secure`). Cleared by the callback. |
| `rcs_session` | the broker's token for this app | `HttpOnly; Secure; SameSite=Lax; Path=/; Max-Age` = the token's remaining lifetime (`sessionTTL`, §8.12; capped at 400 days) |

The broker page returns the token by an auto-submitted form: `POST /_rcs/auth/callback` with `token`, `state` and `return`. The callback accepts it only when the state cookie is present, equals the form's `state`, and equals the token's `nonce` claim; otherwise it answers 401 with a page "Your login expired" that links back to `return` (SDK 0.3.1; 0.3.0 answered raw JSON), which happens when the login was started again in another tab or the user stayed on the login page over 10 minutes. On success it answers `303` to `return` (a same-site path, else `/`). `GET` on the callback answers 405, so a token never travels in a URL. An API call without a session gets 401 (no redirect): the template's `api()` helper (`web/src/api.ts`) reloads the page once, which goes through login. If a token cannot be checked at all (the JWKS cannot be fetched, no key matches), the app logs `@dana-team/sdk/auth: could not check a login token: …`; an expired or invalid token is not logged.

**Cross-origin requests (SDK 0.3.1 and later).** Every app and every workspace preview is served under the same apps domain, so another app's page is *same-site*: `SameSite=Lax` does not keep `rcs_session` off its form posts. With auth enabled (broker or preview mode), the middleware therefore answers `403 {"error":"cross-origin request refused"}` to a `POST`, `PUT`, `PATCH` or `DELETE` whose `Sec-Fetch-Site` is not `same-origin` or `none`, or, from a browser that sends no `Sec-Fetch-Site`, whose `Origin` is not the request's host (`Host` or `X-Forwarded-Host`). A client that sends neither header (not a browser) is let through. `/_rcs/data` and the callback are exempt. An app built with SDK 0.3.0 gets this check when it is upgraded to 0.3.1 (`npm install @dana-team/sdk@0.3.1` in the app, then publish).

### 8.2 Store (`store`, driver `sqlite`)

Studio's own state: the app index, sessions and their locks, chat rounds, the session event log, uncommitted edits, and publishes. Generated code lives in git, never here.

| Option | Default | Meaning |
|---|---|---|
| `path` | required | the database file, on a persistent volume |
| `journalMode` | `wal` | `wal` on a local or block volume (RWO PVC); `delete` when the file is on NFS, where WAL is unsafe |

- **Run exactly one studio replica.** SQLite has one writer, and session event fan-out is in memory (spec D12). Scaling out needs a shared Store adapter (e.g. Postgres) and a pub/sub; both are new adapters.
- The schema is created and migrated at startup.
- **Backup:** stop studio (scale to 0) and copy the file, or use `sqlite3 studio.db ".backup out.db"` while it runs.
- Workspace tokens of active sessions are stored in it: protect the volume like a Secret.

### 8.3 Git (`git`, driver `gitlab`) and access sync (`accessSync`, driver `namespace-gitlab`)

Each app is one GitLab project, `<rootGroup>/<cluster>/<namespace>/<app>`, with branches `main` (what is deployed) and `studio/draft` (what sessions edit). Studio creates the groups and the project on first use, all private.

| Option (`git.options`) | Default | Meaning |
|---|---|---|
| `url` | required | GitLab base URL, e.g. `https://gitlab.example.com` |
| `rootGroup` | `rcs-apps` | top group; **create it by hand** before installing studio |
| `keepMembers` | `[]` | usernames access sync never removes or changes (bots, admins) |
| `groupSharePrefix` | `""` | maps a backend-policy group binding `<name>` to the GitLab group `<prefix>/<name>`; empty skips group bindings with a warning |

**Token.** `STUDIO_GITLAB_TOKEN` (env, from a Secret): a group access token or a bot user's personal access token with scope `api`, role **Owner** on `rootGroup` (it creates subgroups and projects and manages members). Studio uses it for the REST API and for git over HTTPS (`oauth2:<token>`). It never appears in errors or logs.

**Commits.** Each commit is authored as the signed-in user, with GitLab's private commit email `<user id>-<username>@users.noreply.<gitlab host>` (looked up by username; a username GitLab does not know gets `<username>@users.noreply.<host>`), and committed by `RCS Studio <studio@users.noreply.<host>>`. Usernames in capp-backend and GitLab must therefore match (both usually come from the same LDAP/AD).

**Git without a git binary.** Studio uses go-git in memory: each operation fetches the repo, writes objects and pushes. At most 4 operations run at once (the rest wait), each bounded to 2 minutes. Repos are small; a repo that grows large (committed build output, media) makes every operation slower and uses that much memory.

**Merging.** go-git v5 only fast-forwards, so studio merges itself, **per file**: a file changed on one side takes that side; changed differently on both sides is a conflict, committed (when the caller allows it) as the whole of both versions between `<<<<<<< <into>` / `=======` / `>>>>>>> <from>`; binary files (any NUL byte) keep the target branch's version. Two edits to different lines of one file conflict, where the git CLI would merge them. Conflicts are handed to the agent to resolve.

**Access sync.** When an app is created (and on demand), studio reads the namespace from capp-backend *as the caller* and sets the direct members of `<rootGroup>/<cluster>/<namespace>`:

| capp-backend reports | GitLab member |
|---|---|
| Kubernetes mode: `users` | Developer (30) |
| backend-policy: `User` binding, role `editor` | Developer (30) |
| backend-policy: `User` binding, role `viewer` | Reporter (20) |
| backend-policy: `Group` binding | the GitLab group `<groupSharePrefix>/<name>` is invited at the same level; skipped with a warning when `groupSharePrefix` is empty |
| no membership (`users` absent: invalid policy, or the caller cannot see it) | nothing changes; a warning |

Other direct members are removed, except `keepMembers`. A user GitLab does not know is skipped and reported. Members inherited from `rootGroup` are not touched: keep that group's membership to the studio token and administrators.

**cfunc functions.** capp-backend clones function code itself with its own token (`resources.cfunc.functions.git`). Its `git.baseURL` must cover `<gitlab url>/<rootGroup>`, and its token needs `read_repository` on `rootGroup`.

### 8.4 Template (`template`, driver `ts-react-hono`)

| Option | Default | Meaning |
|---|---|---|
| `dir` | `/opt/studio/templates/ts-react-hono` | the packed template (§4.1); the studio image has it there |
| `npmRegistry` | required | the npm mirror; written to each new app's `.npmrc` and as the default of `ARG NPM_REGISTRY` in its Dockerfile |
| `baseImage` | required | the mirrored Node 24 image (e.g. `registry.example.com/mirror/node:24-alpine`); written as the default of `ARG BASE_IMAGE` in each new app's Dockerfile |

These are written into an app **when it is created**. Changing them later affects new apps only; edit `Dockerfile` and `.npmrc` in an existing app's repo by hand (the agent may not change them).

The agent may not write `scripts/**`, `Dockerfile`, `tsconfig.json`, `web/vite.config.ts`, `server/main.ts`, `server/production.ts`, `server/dev.ts`, `.npmrc`, `package-lock.json` or `functions/*/dist/**` (the last two are written by `npm install` / `npm run build` in the workspace). Its rules are the template's `AGENTS.md`.

### 8.5 Model (`model`, driver `openai`)

Any endpoint that speaks the OpenAI `POST <baseURL>/chat/completions` API **with streaming tool calls** (`stream: true` plus `tools`, answering `delta.tool_calls`): vLLM (`--enable-auto-tool-choice` and the model's `--tool-call-parser`), Ollama, LiteLLM, most gateways. A model or server without tool calling cannot drive the agent; studio shows the endpoint's 400 message.

| Option | Default | Meaning |
|---|---|---|
| `baseURL` | required | e.g. `https://llm.example.com/v1` (studio appends `/chat/completions`) |
| `model` | required | the model name the endpoint expects |
| `maxTokens` | `8192` | per answer; a `write_file` of a large file needs room. An answer cut at this limit is not run: the agent tells the model to write smaller files |
| `temperature` | `0.2` | |
| `timeout` | `10m` | one model call, including the whole stream |

- **Key:** `STUDIO_MODEL_API_KEY` (env, from a Secret), sent as `Authorization: Bearer`. Optional: leave it unset for an endpoint without auth.
- **Retries:** 429, 5xx and connection failures are retried 3 times (after 1 s, 2 s, 4 s), but only before any of the answer has arrived. A stream that breaks off midway is not retried; the round fails and the user's edits so far are kept (they can send the message again).
- Studio reaches the endpoint from its own pod: allow egress to it, and add its CA to the image's trust store if it uses a private CA.
- Model quality matters more than size limits: the agent needs a coding model that follows tool schemas reliably.

### 8.6 Preview workspaces (`preview`, driver `workspace-capp`)

Each app being edited gets one workspace: a Capp `studio-ws-<app>` from the workspace image (§4.2), in the app's namespace, created **as the user** through capp-backend. Studio creates it when a session starts and deletes it when the session ends or expires.

| Option | Default | Meaning |
|---|---|---|
| `image` | required | the workspace image, e.g. `registry.example.com/rcs-studio/workspace:<version>` |
| `size` | `medium` | a capp-backend Capp size (`cappSizes` in capp-backend's config) |
| `readyTimeout` | `3m` | how long studio waits for a new workspace to answer |

What studio creates, per app:

- Secret `studio-ws-<app>` (Opaque) with `WORKSPACE_TOKEN` (studio's bearer token for `/_ws/*`) and `RCS_DATA_TOKEN`, each 32 random bytes. Created once, read back afterwards; the Capp reads both through `secretKeyRef`, never as plain values.
- Capp `studio-ws-<app>`: the image, `containerPort: 8080`, `minReplicas = maxReplicas = 1` (it holds the session's files in memory and on its disk, so it must neither scale to zero nor run twice), `size`, and env `RCS_APP_ID`, `RCS_AUTH_MODE=preview`, `RCS_PREVIEW_USER`/`RCS_PREVIEW_GROUPS` (the user who started it). It has no `routeSpec`: Knative serves it on its default hostname. An existing workspace Capp is reused as it is, with one exception: when another user takes the app over, studio updates the Capp to the new owner's identity (and so also to the configured image and size), then waits until the new revision reports that user at `GET /_ws/info`; the old revision keeps answering until Knative switches. Otherwise delete the Capp to pick up a new image or size.

**DNS and TLS:** `clusters[].workspaceHostname` (it must contain `{app}` and `{namespace}`, e.g. `studio-ws-{app}-{namespace}.apps.cluster-a.example.com`) must be exactly the hostname Knative gives the Capp `studio-ws-<app>`, that is the cluster's Knative `domain-template` and domain (the example is for `{{.Name}}-{{.Namespace}}.{{.Domain}}`; with Knative's default template it is `studio-ws-{app}.{namespace}.<domain>`). Studio only uses it to build the workspace's URL and does not set it on the Capp. It must resolve to the cluster's ingress and be served over HTTPS with a certificate for the Knative domain (e.g. a wildcard certificate on the ingress); the Capp operator issues none for it. The user's browser loads the preview from it inside studio's page, and **studio's own pod calls `https://<workspaceHostname>/_ws/*`**, so studio needs egress to the ingress and must trust its CA.

**Quota:** every active session holds one `size` pod (plus Knative's queue-proxy) in the app's namespace until the session ends, or until the `workspace-cleanup` job ends it after `jobs.idleTimeout` without a heartbeat (§8.13). A quota error from capp-backend is shown to the user unchanged.

**Readiness:** studio polls `GET /_ws/files` every 2 s (after a takeover, `GET /_ws/info` until it reports the new owner); after `readyTimeout` it reports "no answer from <url>" or "the workspace did not restart for <user>", followed by the Capp's `Ready` condition message (e.g. an image pull error). Workspace images older than plan 4 have no `/_ws/info`: a takeover of such a workspace times out, so roll out the new workspace image before upgrading studio, or delete old workspace Capps.

### 8.7 The coding agent (`agent`)

A round is one message from the user. The model edits the app only through studio's tools: `list_files`, `read_file`, `write_file`, `delete_file`, `run_check`, `add_entity`, `add_function` and `finish`. Every write goes to the session's draft and to the workspace as it happens, so the preview updates live.

| Option | Default | Meaning |
|---|---|---|
| `agent.maxSteps` | `60` | tool calls in one round; more ends the round as `step_limit` |
| `agent.maxCheckAttempts` | `3` | `finish` calls whose checks fail before the round ends as `checks_failed` |
| `agent.historyRounds` | `10` | earlier rounds (request and summary) sent to the model with a new one |
| `agent.maxRoundDuration` | `20m` | wall-clock time of one round; longer ends it as `step_limit` |

- **What the model may write:** paths are relative, without `..`, `.git`, `node_modules`, a top-level `dist/` or `.data/`, a backslash or a control character, at most 512 bytes. The template refuses its own files (`Dockerfile`, `scripts/`, `server/main.ts` and others, see AGENTS.md rule 1) and build output (`functions/*/dist`). A file is at most 1 MiB. A refused call goes back to the model as an error, and nothing is written.
- **Checks:** `finish` runs `install` first when `package.json` changed, then `typecheck`, `test` and `build` in order, stopping at the first failure, and then validates `rcs-app.yaml`. On success studio copies the build output (`package-lock.json`, `functions/*/dist/*`) from the workspace into the draft, and the round is committed to `studio/draft`. Each command runs in the workspace with the workspace's own time limit (5 min). The model sees the last 16 KiB of a failed command's output.
- **When a round fails** (step limit, failing checks, a model or workspace error), nothing is committed; the edits stay in the session's draft and the user can send another message.
- **Sizing:** a round costs at most `maxSteps` model calls plus `maxCheckAttempts` × (install + 3 checks) in the workspace. Raise `maxSteps` for weaker models that read many files; lower `historyRounds` if the model's context window is small (each round adds its request and summary).

### 8.8 Sessions, rounds and the event stream

These have no options; they decide how studio must be exposed and run.

- **One session per app.** A session holds a 2-minute lease on its app, renewed by the UI's heartbeat (`POST /api/v1/sessions/:id/heartbeat`). Another user who opens the app meanwhile gets `409 LOCKED` with the owner's name. Once the lease runs out they can take the app over, which ends the earlier session; its owner's next message gets `409 LOCKED`. While a session is still starting (waiting for its workspace) it holds the app for up to 15 minutes. A start that fails or is cancelled (the browser gave up, or studio is stopping) frees the app at once. The same user in a second tab rejoins the same session.
- **Creating an app** creates the GitLab project, commits the template to `main` as the user, creates `studio/draft`, and syncs repository access (§8.3). Access sync failures do not stop creation; they come back as `warnings` in the response. A repository that already has a `main` branch with a valid `rcs-app.yaml` is adopted as is. One without it is refused with `409 NOT_AN_APP`.
- **Starting a session** merges `main` into `studio/draft`, starts the workspace (§8.6) and uploads the draft. If the merge conflicts, the files are committed with conflict markers and the first round asks the agent to resolve them.
- **Each round** runs in the background with the user's token. On success it commits to `studio/draft` as the user and pushes. A failed round ends with a reason: `step_limit`, `checks_failed`, `model_error`, `auth_expired` (capp-backend answered 401: the user logs in again), `draft_moved` (someone pushed to `studio/draft`; the next round commits on top), `workspace_error`, `cancelled`, `interrupted` (studio restarted mid-round) or `internal_error` (see studio's log). The edits made so far stay in the session either way.
- **The event stream** `GET /api/v1/sessions/:id/events` is Server-Sent Events. It stays open for the whole session, with a comment line every 15 s. Studio's Capp has a request and route timeout of 600 s (Knative's default maximum), so the stream reconnects every 10 minutes. Whatever sits in front of the Capp's route must:
  - not buffer responses (studio sends `X-Accel-Buffering: no`, which ingress-nginx honours);
  - allow idle reads of at least 60 s (an OpenShift Route in front: `haproxy.router.openshift.io/timeout: 1h`).

  A dropped stream resumes from `Last-Event-ID`, so a timeout costs a reconnect, not events.
- **Restarts:** on SIGTERM studio closes event streams, lets other requests in flight finish, cancels running rounds (they end `cancelled`, with their edits kept) and exits within 30 s. A session start still waiting for its workspace by then is cancelled too: it answers `503 SHUTTING_DOWN` and frees the app. One left behind by a studio that was killed is cleaned up the next time someone starts a session on that app. Knative gives the pod its revision timeout (600 s) to stop, which covers that. A workspace is not deleted on restart, and its session continues after it.
- **Workspaces of abandoned sessions:** a session whose tab was closed keeps its workspace until its owner ends it, another user takes the app over, or the `workspace-cleanup` job (§8.13) ends it once it has had no heartbeat for `jobs.idleTimeout` (default 15 minutes) and its lease has expired. Without the jobs, delete abandoned workspaces by hand with `kubectl delete capp studio-ws-<app> -n <namespace>`. Studio recreates the workspace when the app is opened again.

### 8.9 Publishing: image (`builder`, driver `imagebuild`), app (`runtime`, driver `capp`), login (`appAuth`, driver `broker`)

Publishing (`POST …/apps/:app/publish`) merges `studio/draft` into `main` as the user, then builds `main`'s head and deploys it, all through capp-backend as the user. **Sync** (`POST …/apps/:app/sync`) does the same for `main` as it is, with no merge: use it after a change made directly in GitLab. Before anything is pushed, studio checks the namespace prerequisites (§6): `studio-registry` and `studio-git` always, and the cfunc pool only when the app has functions. If one is missing, the answer is `412` with the list. If `main` changed outside studio in a way that conflicts, the answer is `409 MAIN_CONFLICT` and nothing is pushed; starting a session merges `main` into the draft so the conflict can be resolved there. If `main` moved while the publish was merging into it, the answer is `409 MAIN_MOVED`: publish again. An app publishes one at a time: a publish or sync while another of the same app is starting answers `409 PUBLISH_RUNNING`. Publishing and creating an app need **edit rights** in the namespace, not only read access: studio checks, as the user, that they can list the namespace's Secrets (`403 EDIT_FORBIDDEN` otherwise).

| Key | Default | Meaning |
|---|---|---|
| `registry.host` | required | the registry ImageBuild pushes to and Capps pull from |
| `registry.project` | `rcs-apps` | image path prefix: `<host>/<project>/<cluster>/<namespace>/<app>:<commit>` |
| `clusters[].appHostname` | required | the app's public hostname. It must contain `{app}` and `{namespace}`, and be exactly the hostname Knative gives the Capp `<app>`: the cluster's Knative `domain-template` and domain (§8.6). Studio only uses it for the app's URL and login callback and does not set it on the Capp. It must resolve to the cluster's ingress (wildcard DNS) and be served over HTTPS with a certificate for the Knative domain; the Capp operator issues none for it. Every DNS label must be at most 63 characters; studio refuses app names that would break this. |
| `nfs.server`, `nfs.exportPath`, `nfs.capacity` | required, required, `1Gi` | app data (§5.4). Studio refuses to start without the first two, as without `registry.host`. |
| `cfunc.pool` | `studio-node` | the cfunc pool functions run in (§6) |
| `runtime.options.size` | `small` | the Capp size when `rcs-app.yaml` sets no `spec.service.size` |

What a publish creates or updates, per app, in its namespace. The Secret, the Capp and the functions carry the label **`studio.rcs.dana.io/app: <app>`**. The console uses it to link each object to its app and to list an app's objects (`?filter=labels.studio.rcs.dana.io/app=<app>` on capp-backend's namespaced lists). Studio also decides by it whether an object is its app's (see `409 NAME_TAKEN` below):

- **ImageBuild `<app>`** (image-builder-operator): `source.git` with the GitLab clone URL, `revision` = `main`'s head and `cloneSecret: studio-git`; `buildFile.mode: Present` (the template's Dockerfile); `output` with the image repository above and `pushSecret: studio-registry`. A spec change starts no build, so studio then requests a rebuild tagged with the commit SHA, which pushes `<image>:<sha>`. A later publish replaces the spec and requests the next tag; a revision whose image is already built is not built again.
- **Secret `studio-rt-<app>`**: `RCS_DATA_PROVIDER=http`, `RCS_DATA_URL=http://<app>.<namespace>.svc.cluster.local/_rcs/data`, `RCS_DATA_TOKEN` (32 random bytes), `RCS_APP_ID`. It is created once and never regenerated, so the data token stays the same across publishes. Delete it only together with a restart of the app.
- **Capp `<app>`**: container `app`; `imageUpdate` tracks `<image>` at the published commit's tag with `credentialsSecretRef: studio-registry`, so the operator rolls out that build once it is pushed (§5.3 sets the polling interval). It also gets `imagePullSecrets: [studio-registry]`, `containerPort` from `spec.service.port`, the size, and **`maxReplicas: 1`** (one SQLite writer) with `activationScale: 1`, because the webhook rejects a `maxReplicas` below the `CappConfig`'s default activation scale. The NFS volume `data` is mounted at `/data`, at `<exportPath>/<cluster>/<namespace>/<app>_<id>` (§5.4). It has no `routeSpec`: Knative serves it on its default hostname, which `appHostname` must match. Env is `spec.service.env` plus the §8.1 variables. A later publish replaces the whole spec.
- **cfunc functions `<app>-<function>`**: one per function in `rcs-app.yaml`. Each gets `pool`, `source {url, ref: <revision>, path: functions/<name>/dist, build: false}` (the folder with the bundle the build check committed), the runtime Secret as a secret volume, and the triggers (`http` with its path and method, `cron` with its schedule). A function removed from `rcs-app.yaml` is deleted on the next publish.

Refused **before anything is pushed or built** (main does not move):

- `422 INVALID_APP`: `rcs-app.yaml` does not validate, `spec.auth.enabled: false` (generated apps always require login), or `spec.service.env` names starting with `RCS_` or equal to `PORT`;
- `409 UNRESOLVED_CONFLICTS`: a file of the draft still has the `<<<<<<< studio/draft` … `>>>>>>> main` markers of a merge from `main`;
- `409 NAME_TAKEN`: the namespace already has an object of the app's names that is not this app's. A Capp `<app>`, a function `<app>-<function>` or a Secret `studio-rt-<app>` labelled `studio.rcs.dana.io/app` for another app is not this app's. One without the label predates it: a Capp is this app's when it tracks the app's image, a function when it loads the app's repository, and the Secret always. The next publish adds the label to it (the Secret keeps its data). An ImageBuild `<app>` that pushes another image is refused too. Studio never replaces a workload it did not create; creating an app with such a name is refused the same way.

#### Deleting an app

`DELETE /api/v1/clusters/:cluster/namespaces/:namespace/apps/:app` needs edit rights, like publishing. Studio does it in this order, all as the user through capp-backend except the last step:

1. It takes the app's lease. Another user's live session refuses the delete with `409 LOCKED`; the caller's own session is ended (`session.ended`, reason `app_deleted`). If that session is still starting, the delete cancels the start and waits for it to stop, so its workspace is removed in step 2; the start answers `409 APP_DELETED`. A publish that is starting refuses it with `409 PUBLISH_RUNNING`. From here the app is `deleting`: sessions, publishes and syncs answer `409 APP_DELETED`, and the login broker no longer knows the app.
2. It deletes the workspace (`studio-ws-<app>` Capp and Secret), the functions `<app>-<function>` it has deployed, the Capp `<app>`, the Secret `studio-rt-<app>` and the ImageBuild `<app>`. An object of those names that is not this app's (by the rules of `409 NAME_TAKEN` above) is left alone, and a missing one is fine.
3. It marks the GitLab project for deletion with studio's own token (`DELETE /projects/:id`), and keeps the project's id.

The answer is `202` with the app, now `"phase": "pendingDeletion"` and `"deletion": {requestedBy, requestedAt, repoMarkedAt}`, or `204` when the project is already gone. If a step fails, the answer is that step's error and the app stays `deleting` with `deletion.error`; deleting it again resumes where it stopped.

**Pending deletion.** GitLab keeps a deleted project for the instance's deletion delay (an admin setting; delayed deletion is on by default on Premium and Ultimate since GitLab 16.0), then removes it. Until then the app is still listed, as `pendingDeletion`, and its name cannot be reused (`409 APP_PENDING_DELETION`): GitLab may still hold the project's path, and a new app would adopt the project that GitLab is about to remove. Every `jobs.repoDeletionInterval` (default `10m`, at least `1m`) studio looks each such project up by its id, which still finds it if GitLab renamed it when marking it; once GitLab answers 404, studio forgets the app: its row, sessions, rounds, events, overlays and publishes. This check runs inside studio, needs only studio's GitLab token, and runs whether or not the jobs of §8.13 are enabled. A GitLab without delayed deletion removes the project within minutes, and the app goes on the next check.

To free the name sooner, an Owner of the project can delete it permanently in GitLab; studio forgets the app on its next check. Restoring the project in GitLab does not bring the app back: deleting the app again marks the restored project for deletion again (the answer is `202` with a new `repoMarkedAt`), and a delete of an app whose project is gone ends at once (`204`).

**Not deleted:** the app's data on the NFS export (`<exportPath>/<cluster>/<namespace>/<app>_<id>`, §5.4), which studio cannot reach, and the app's images in the registry. Remove them by hand if they should go. A new app with the same name does not see the old data: its project, and so its directory, is new. An app created before studio recorded the project id uses `<app>/`, and a new app of its name after it is deleted starts in `<app>_<id>/`. Creating an app whose GitLab project was marked for deletion outside studio is refused too (`409 REPO_PENDING_DELETION`), for the same reason as above.

If deploying fails after the build has started (a quota, a cfunc error), the answer is the error and the publish is recorded as `failed` with it; functions created before the failure are remembered, so the next publish updates or deletes them. Publishing a revision whose build failed builds it again (studio requests another rebuild with the same tag).

**Publish status** (`GET …/apps/:app/publishes/:id`, which the UI polls) moves through these phases:

- `building`, until the ImageBuild's latest image carries this revision's tag. A failed build run gives `failed` with the build's message, as does an ImageBuild that cannot build at all (`Ready=False`, for example no `ImageBuildPolicy`). The ImageBuild's status does not say which revision a failed run built, so a failure from before the publish started counts as an earlier build's;
- `deploying`, until the Capp is `Ready`, its image update is resolved, and the digest it runs equals the one the build pushed;
- `live`.

A publish that a newer publish or sync of the app replaces before it ends becomes `superseded`.

**`appAuth` / `broker`** points apps at studio's own login broker under `publicURL` (§8.12). Its one option is `sessionTTL` (default `12h`, at most `24h`): how long a login to a generated app lasts. It needs the env var `STUDIO_APP_AUTH_KEY` (§7); without it studio does not start.

### 8.10 Installing studio with Helm

The chart is in `deploy/helm/studio`. It renders `config` into the ConfigMap `studio.yaml`, so every key of §8.1 to §8.9 is set under `config:` in your values. Studio is deployed only as a Capp (container-app-operator); the chart has no Deployment, Service, Ingress or PVC. `scripts/check-helm.sh` lints it and checks what it renders (verified with Helm 3.21).

**1. The Secret** (studio never reads secrets from the config):

```bash
kubectl create namespace rcs-studio
kubectl -n rcs-studio create secret generic studio-secrets \
  --from-literal=STUDIO_GITLAB_TOKEN=<GitLab token: api scope, Owner of the root group (§7)> \
  --from-literal=STUDIO_GIT_CLONE_TOKEN=<read_repository token for ImageBuild clones (§7)> \
  --from-literal=STUDIO_REGISTRY_PASSWORD=<registry robot password (§7)> \
  --from-literal=STUDIO_MODEL_API_KEY=<model endpoint key; omit the key if the endpoint has no auth> \
  --from-file=STUDIO_APP_AUTH_KEY=<(openssl genpkey -algorithm ed25519)
```

**2. Values** (`my-values.yaml`, annotated):

```yaml
image:
  repository: registry.internal/rcs-studio/studio   # §4.4
  tag: "<version>"
existingSecret: studio-secrets
capp:                           # studio's Capp: one replica, never scaled to zero (spec D12)
  hostname: studio.apps.example.com   # its route; publicURL must be https://<this>
  nfs:                          # SQLite store; writable by UID 65532 (§5.4)
    server: nfs.internal
    path: /exports/rcs-studio
    capacity: 1Gi
trustedCA:                      # a ConfigMap with your internal CA, if GitLab, capp-backend,
  configMap: ""                 # the model endpoint or the ingress use one
config:
  publicURL: https://studio.apps.example.com     # required: https://<capp.hostname>
  cappBackend: { url: https://capp-backend.example.com }
  clusters:
    - name: cluster-a                            # as capp-backend names it
      appHostname: "{app}-{namespace}.apps.cluster-a.example.com"
      workspaceHostname: "studio-ws-{app}-{namespace}.apps.cluster-a.example.com"
  registry: { host: registry.internal, project: rcs-apps }
  nfs: { server: nfs.internal, exportPath: /exports/rcs-apps, capacity: 1Gi }
  cfunc: { pool: studio-node, flavor: node }
  agent: { maxSteps: 60, maxCheckAttempts: 3, historyRounds: 10, maxRoundDuration: 20m }
  model:
    driver: openai
    options: { baseURL: https://llm.internal/v1, model: <model name> }
  git:
    driver: gitlab
    options: { url: https://gitlab.internal, rootGroup: rcs-apps, keepMembers: [studio-bot, cfunc-bot] }
  credentials:
    driver: shared
    options:
      registry: { username: studio-robot }   # host: registry.host
      git: { username: studio-clone }
  template:
    driver: ts-react-hono
    options:
      dir: /opt/studio/templates/ts-react-hono   # inside the image; leave as is
      npmRegistry: https://npm.internal/
      baseImage: registry.internal/library/node:24-alpine
  preview:
    driver: workspace-capp
    options: { image: registry.internal/rcs-studio/workspace:<version>, size: medium }
```

Every key not shown keeps the chart's default, which is the example config (`config/studio.example.yaml`).

**3. Install:**

```bash
helm upgrade --install studio deploy/helm/studio -n rcs-studio -f my-values.yaml
kubectl -n rcs-studio get capp studio -w        # until Ready
```

What it creates:

- a ConfigMap with `studio.yaml`, and a Capp with `minReplicas = maxReplicas = 1` and route `capp.hostname` with TLS. The store is on the NFS volume `capp.nfs.server:capp.nfs.path`, which must be writable by UID 65532, and the chart sets `store.options.journalMode: delete` because WAL is unsafe on NFS. The Capp's request timeout is 600 s (Knative's default maximum), so the event stream reconnects every 10 minutes and resumes from `Last-Event-ID`. The route serves the API and the JWKS, which is why the chart refuses a `publicURL` other than `https://<capp.hostname>`. The chart also refuses a render without `config.console.url` (§8.11). **Upgrades:** Knative starts the new revision before the old one stops, so for a moment two studio processes share the store. The newest one claims it at startup; the older one notices within 5 seconds and goes on standby (`a newer studio process claimed the store; on standby until stopped`): it cancels its rounds, closes its event streams and answers `503 STANDBY` to everything but `/healthz` until Knative stops it. It does not exit, because the container would restart and claim the store back. The newer one holds back new rounds for 40 seconds (`STARTING`, 503) so the older one can stop its own. NFS locking must work (§5.4) for that overlap to be safe.
- with `jobs.enabled: true`: the background jobs' Fission function, its three TimeTriggers, and studio's service identity (§8.13).

**Network egress from the studio pod:** capp-backend, GitLab (API and git over HTTPS), the model endpoint, and every `workspaceHostname` (studio calls the workspace agent through the ingress). Studio does not reach the registry or the npm mirror at runtime.

---

### 8.11 The UI: the RCS console's Studio section

Studio has no UI of its own. Its pages are the **Studio** section of the RCS console (capp-frontend, `src/studio/`, added in [capp-frontend#233](https://github.com/dana-team/capp-frontend/pull/233)), next to Capps, Functions, Secrets and ConfigMaps. Users log in once, to the console; the console calls studio's API from the browser with the same capp-backend token it uses for capp-backend.

**Configure both sides:**
- **Studio:** `console.url` in `studio.yaml` (required; the chart's `config.console.url`) is the console's URL, an origin with no path, e.g. `https://console.apps.example.com`. Studio sends CORS headers for that origin (and for `console.extraOrigins`, e.g. `http://localhost:3000` for UI development) on `/api/v1/*` only, refuses other origins' preflights, and allows no cookies: the token travels in the `Authorization` header. It also gives apps `<console.url>/app-login` as their login page (§8.12).
- **Console:** its Helm value `studioUrl` (env `STUDIO_URL`, read at runtime from `/config.js`) is studio's `publicURL`. With it empty, the console shows no Studio section. The console also shows Studio only for clusters listed in studio's `GET /api/v1/clusters`.

**What the console needs from capp-backend:** nothing new. Studio checks each token with capp-backend's `whoami` (§5.2), so studio and the console must use **the same capp-backend**.

**Unsupported mode:** capp-backend's `passthrough` mode is not supported, because it cannot tell studio who the user is (`whoami` answers 501).

**Studio's own address** serves only the API, the JWKS, `/healthz`, `/readyz` and `/internal/jobs/*`; every other path answers a JSON 404. The console's Caddy sends `Content-Security-Policy: frame-ancestors 'none'`, so the UI cannot be framed by another site.

### 8.12 App login broker

Generated apps log their users in through studio (spec D11). Nothing is configured per app.

**The flow:**
1. A user opens an app without a session. The app (SDK `@dana-team/sdk` 0.3.0 or later) sets a short-lived `rcs_login_state` cookie and redirects to the console's `<console.url>/app-login?app=<cluster/namespace/app>&return=<path>&state=<state>`.
2. The console's `/app-login` page makes sure the user is logged in to the console (it sends them through the console's login and back), then calls studio's `POST /api/v1/app-login` as them. A user already logged in to the console sees no form: the page only says "Opening the app…".
3. Studio checks who may use the app:
   - When main's `rcs-app.yaml` lists `spec.auth.allowedUsers` or `allowedGroups`, the lists decide.
   - Otherwise the user needs read access to the app's namespace, checked as them against capp-backend.
   - Anyone else gets "You are not allowed to use this app".
4. Studio signs a token for that one app: EdDSA, `aud` = the app id, `nonce` = the app's state, valid for `sessionTTL`. The page posts it to the app's `/_rcs/auth/callback` **in a form**, never in a URL.
5. The app checks the state cookie against the form and the token's nonce, verifies the token with studio's JWKS, and keeps it as its session cookie until it expires.

**What to configure:**
- `STUDIO_APP_AUTH_KEY` (§7) and, optionally, `appAuth.options.sessionTTL` (§8.9).
- Every app must be able to reach `<publicURL>/.well-known/jwks.json` (public, cached 5 minutes).

**Limits:**
- Access taken away from a user lasts in an app until their token expires (at most `sessionTTL`).
- Studio reads an app's `allowedUsers`/`allowedGroups` from main at most once a minute per app, so a change to them applies to new logins within a minute.
- Rotating the key logs every app user out once.

**Audit:** studio logs `app login` with the app and the user, never the token.

### 8.13 Background jobs (`jobs`)

Some work needs no user present. Studio runs it as three jobs, each triggered from outside through `POST /internal/jobs/<name>` (the scheduler, a cron cfunc function, is installed with the chart). The endpoint is outside `/api/v1` and exists only when `STUDIO_JOBS_TOKEN` is set. It answers 401 without `Authorization: Bearer <STUDIO_JOBS_TOKEN>` (compared in constant time), 404 for an unknown job, 409 while the same job is still running, and 200 with a report `{job, done, skipped, failed, errors}`. A run is capped at 4 minutes.

| Job | What it does |
|---|---|
| `workspace-cleanup` | ends each session that has had no heartbeat for `jobs.idleTimeout` (default `15m`, at least `2m`) **and** whose lease has expired: stops its round, deletes its workspace Capp and Secret, marks it ended (`session.ended`, reason `expired`) and frees the app. A session whose app another session has taken over is ended without touching the workspace, which belongs to the new session. A workspace that cannot be deleted is left for the next run. |
| `access-sync` | syncs every app's GitLab project members with its namespace (§8.3), as the periodic sync of spec D10. |
| `publish-tracking` | advances every publish still `building` or `deploying`, so a publish nobody watches still ends `live` or `failed`. |

One more job runs inside studio itself, on a timer, with no token, route or service credential: every `jobs.repoDeletionInterval` it forgets the deleted apps whose GitLab project is gone (§8.9, Deleting an app). It runs only in the studio process that holds the store, and always, with or without the jobs above.

**Studio's service credential.** The jobs act as studio itself, never as a user. That identity is used by the job runner (`internal/jobs`) and by nothing else: no `/api/v1` route can reach it, and the jobs token is not a capp-backend token (`/api/v1/me` with it answers 401). Give it one of:

- **`STUDIO_SERVICE_TOKEN`:** a long-lived token capp-backend accepts, such as a ServiceAccount token in `openshift` mode (not `passthrough`, which studio does not support, §8.11). Studio resolves its identity through `whoami` once.
- **`config.jobs.serviceUser` + `STUDIO_SERVICE_PASSWORD`:** an LDAP service user, logged in through capp-backend's login and logged in again a minute before its token expires.

With `STUDIO_JOBS_TOKEN` set and neither credential, studio refuses to start.

**Installing the scheduler with the chart** (`jobs.enabled: true`). The chart then adds, in studio's namespace:

- a Fission Environment, Package and Function `studio-jobs`, whose code is `deploy/helm/studio/files/jobs.js` (no packages; Node ≥ 20 `fetch`). It reads studio's URL from ConfigMap `studio-jobs` (default `http://<fullname>.<namespace>.svc`, the Capp's cluster-local address; override with `jobs.url`) and the token from the Secret `jobs.existingSecret` (default `studio-jobs-token`; it finds the key `STUDIO_JOBS_TOKEN` whatever the Secret's name), and posts `/internal/jobs/<job>`;
- three TimeTriggers `studio-jobs-workspace-cleanup` (`*/5 * * * *`), `studio-jobs-access-sync` (`17 * * * *`) and `studio-jobs-publish-tracking` (`*/2 * * * *`), set by `jobs.schedules`. The function takes the job from the trigger's name. There is **no HTTPTrigger**: nothing outside the cluster can call the function. Studio's `/internal/jobs/*` endpoint itself is served on the Capp's public route too, protected only by the 256-bit token;
- without `config.jobs.serviceUser`: ServiceAccount `studio-jobs` and its token Secret `studio-jobs-sa-token` (studio's `STUDIO_SERVICE_TOKEN`; `jobs.serviceAccount.create: false` to bring your own, then create `studio-jobs-sa-token` with key `token` yourself);
- ClusterRole and ClusterRoleBinding `studio-jobs-<namespace>` with the verbs below, bound to that ServiceAccount, or to the user `config.jobs.serviceUser` when it is set (`jobs.rbac.create: false` to bring your own);
- env `STUDIO_JOBS_TOKEN`, and `STUDIO_SERVICE_TOKEN` or, with `config.jobs.serviceUser`, `STUDIO_SERVICE_PASSWORD` from `existingSecret`, on studio's container.

Steps:

1. Under Fission's dynamic tenancy, label studio's namespace so Fission serves functions there: `kubectl label namespace rcs-studio fission.io/enabled=true`.
2. Create the shared token: `kubectl -n rcs-studio create secret generic studio-jobs-token --from-literal=STUDIO_JOBS_TOKEN=$(openssl rand -hex 32)`.
3. Set `jobs.fission.image` to the mirrored Fission Node environment image (§3.1, the same image as cfunc's `node` flavor), and `jobs.enabled: true`:

   ```yaml
   jobs:
     enabled: true
     fission: { image: registry.internal/fission/node-env:<tag>, poolSize: 1 }
   config:
     jobs: { idleTimeout: 15m }
   ```

4. Check a run by hand: `fission fn test --name studio-jobs -n rcs-studio` gives 400 (no timer name), and `kubectl -n rcs-studio logs` of the Fission pool shows a `studio job <name>: 200 …` line every few minutes.

A ServiceAccount token works only when capp-backend forwards a Kubernetes token (`openshift` mode), and has two more limits:

- **Impersonation.** In Kubernetes RBAC mode capp-backend checks the token, then sends each request as `Impersonate-User: system:serviceaccount:<namespace>:studio-jobs`. Kubernetes allows that only to a caller with `impersonate` on that ServiceAccount, and capp-backend's impersonator role grants `users` and `groups` only, so every job request would be refused with 403. Set `jobs.rbac.cappBackend.namespace` and `.serviceAccount` to capp-backend's ServiceAccount: the chart then adds Role and RoleBinding `studio-jobs-impersonation` in studio's namespace, letting it impersonate `studio-jobs` and nothing else. In capp-backend's policy mode this is not needed.
- **One cluster.** capp-backend checks the token with a TokenReview in its own (home) cluster, so studio must run there. In the other clusters capp-backend manages, it impersonates the same ServiceAccount username, which has neither the impersonation grant nor the ClusterRole there, so jobs for apps in those clusters fail with 403. With more than one cluster, use an LDAP service user, or create the ClusterRole, ClusterRoleBinding and impersonation Role for that username in every cluster.

 With an LDAP-only capp-backend, set `config.jobs.serviceUser` to the service user and add its password to `studio-secrets` as `STUDIO_SERVICE_PASSWORD`: the chart then makes no ServiceAccount and binds the ClusterRole to that user (as capp-backend names it to Kubernetes: **to verify**).

**What the credential may do.** The jobs need: get, list and delete on Capps; delete on Secrets; get on ImageBuilds; get on namespaces; get and list on RoleBindings, in every namespace that has apps.
- The chart grants these with a **ClusterRoleBinding**, so in practice the credential may delete **any Capp and any Secret in every namespace**, studio's own `studio-secrets` included. Treat its token or password as a cluster-wide credential. To narrow it, set `jobs.rbac.create: false` and bind the same ClusterRole with a RoleBinding in each namespace that has apps instead (new namespaces then need one too).
- capp-backend's policy mode: a policy subject with only those verbs, in those namespaces.

```yaml
jobs:
  idleTimeout: 15m      # default 15m; at least 2m (a session's lease)
  serviceUser: ""       # only for an LDAP service user
```

**Without Fission:** any scheduler that can POST works, e.g. a Kubernetes CronJob per job running `curl -fsS -X POST -H "Authorization: Bearer $STUDIO_JOBS_TOKEN" http://<fullname>.<namespace>.svc/internal/jobs/<job>` with the token from `studio-jobs-token`. Studio's env vars and the RBAC still come from `jobs.enabled: true`; the chart has no switch to leave out the Fission objects yet, so on a cluster without Fission CRDs that alternative needs a chart change.

All of this, the chart's Fission objects included, is **to verify on first deployment**: no cluster or Fission was available when it was written.

## 9. Verification after install

1. **Workspace image** (§4.2 smoke test). Run it in the cluster too: create a Capp from the image with `WORKSPACE_TOKEN` set, upload the template tree, open a preview link in a browser, and check that edits hot-reload.
2. **`@dana-team/sdk` from the mirror:** run `npm view @dana-team/sdk version --registry "$NPM_REGISTRY"`. It should print the published version.
3. **Template against the mirror:** in a copy of `templates/ts-react-hono` with `@dana-team/sdk` pinned, run `npm install --registry "$NPM_REGISTRY" && npm test && npm run build`. It should pass with no request leaving the mirror.
4. **Polling interval:** run `kubectl get cappconfig capp-config -n container-app-operator-system -o jsonpath='{.spec.imageUpdate.pollInterval}'`. It should print `1m`.
5. **capp-backend identity:** run `curl -H "Authorization: Bearer <token>" https://<backend>/api/v1/auth/whoami`. It should return your username and groups. 501 means the backend is in passthrough mode.
6. **Studio:** open `publicURL` in a browser. The login page appears; log in with your username and password (or paste a token), and the home page lists your namespaces. Without a browser: `curl -s https://<capp.hostname>/readyz` should print `ok`, and `curl -s -H "Authorization: Bearer <token>" https://<capp.hostname>/api/v1/me` your username.
7. **Namespace prerequisites:** `curl -s -H "Authorization: Bearer $T" $S/api/v1/clusters/<cluster>/namespaces/<ns>/prerequisites` should list `registry-secret`, `git-secret` and `cfunc-pool` as `ok`; `POST …/prerequisites/fix` creates the missing ones (§6).

### 9.1 End-to-end procedure

No cluster was available when this was written, so **every step below is to verify on first deployment**.

**In the browser** (the normal way):

1. Open the RCS console, log in, and go to **Studio**. Choose a namespace in the top bar. If a banner lists missing prerequisites, press **Fix** (§6).
2. **New app** → name `todo` → **Create**. Warnings, if any, appear in the dialog. A GitLab project `rcs-apps/<cluster>/<ns>/todo` exists with `main` and `studio/draft`.
3. Open the app and press **Open editor**. The editor shows chat, files and the live app; the live app loads once the workspace is ready (press **New link** if it shows an expired link).
4. Ask "add a Ticket entity with a list page". The box stays disabled while the round runs; files stream into the file pane, the checks run, and the round ends with a summary. `studio/draft` has a commit authored by you.
5. Press **Publish**. On the app page the publish goes `building` → `deploying` → `live` (a build takes minutes; the Capp picks the image up within `pollInterval`, §5.1).
6. Open `https://todo-<ns>.<apps domain>`: it sends you through the console's `/app-login` and back, logged in (§8.12).
7. Back in the editor, press **End session**: the workspace Capp and its Secret are deleted.

**With curl** (the reference; the UI makes these same calls). `S` is studio's URL and `T` a capp-backend token.

```bash
A=$S/api/v1/clusters/<cluster>/namespaces/<ns>/apps
# 1. Create an app: a GitLab project rcs-apps/<cluster>/<ns>/todo with main and studio/draft.
curl -s -X POST -H "Authorization: Bearer $T" -H 'Content-Type: application/json' -d '{"name":"todo"}' $A        # 201 {app, warnings: []}
# 2. Start a session: the workspace Capp studio-ws-todo becomes Ready and gets the tree.
SID=$(curl -s -X POST -H "Authorization: Bearer $T" $A/todo/sessions | sed 's/.*"id":"\([^"]*\)".*/\1/')          # 201
# 3. Follow the events in a second terminal.
curl -sN -H "Authorization: Bearer $T" $S/api/v1/sessions/$SID/events
# 4. Ask for a change.
curl -s -X POST -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -d '{"text":"add a Ticket entity with a list page"}' $S/api/v1/sessions/$SID/messages                                # 202 {"round":1}
```

Expected while the round runs: `tool.call`, `file.streaming`, `file.written`, then `check.started`/`check.finished` for typecheck, test and build, and finally `round.committed {sha}`. The GitLab project's `studio/draft` has a commit `studio: add a Ticket entity…` authored by you. Keep the session alive with `POST $S/api/v1/sessions/$SID/heartbeat` at least every minute.

```bash
# 5. Preview: open the link in a browser within 60 s; edit a file through another message and watch it hot-reload.
curl -s -X POST -H "Authorization: Bearer $T" $S/api/v1/sessions/$SID/preview-link                                  # {"url": "https://studio-ws-todo-<ns>…/_rcs/preview-login?…"}
# 6. Publish, then poll until live (a build takes minutes; the Capp picks the image up within pollInterval, §5.1).
P=$(curl -s -X POST -H "Authorization: Bearer $T" $A/todo/publish | sed 's/.*"id":"\([^"]*\)".*/\1/')                # 202, phase building
watch -n 10 "curl -s -H 'Authorization: Bearer $T' $A/todo/publishes/$P"                                               # building → deploying → live
# 7. Open https://todo-<ns>.<apps domain>: it redirects to the console's /app-login, which sends you back logged in (§8.12).
# 8. End the session: the workspace Capp and its Secret are deleted.
curl -s -X DELETE -H "Authorization: Bearer $T" $S/api/v1/sessions/$SID                                               # 204
```

Then in the namespace: `kubectl get imagebuild todo` (`Succeeded`), `kubectl get capp todo` (`Ready`), `kubectl get secret studio-rt-todo`.

### 9.2 Fission checks left from the app side

Plan 2 wrote the function runtime against Fission's documented behaviour. Two points need a real Fission to confirm (**to verify on first deployment**), with an app that has an HTTP function `hook` (`POST /hook`) published:

1. **Does the router strip the function's route prefix from `request.path`?** The SDK expects `req.path` to be the trigger's own path (`/hook`), without cfunc's `/<namespace>/<function>` prefix. Have the function return `{ body: { path: req.path } }`, publish, and call it through the Fission router: `curl -s -X POST http://<router>/<ns>/todo-hook/hook`. Expected: `{"path":"/hook"}`. If it shows the prefix, the SDK must strip it (one line in `sdk/src/functions.ts`).
2. **Does the router drop `X-Fission-Timer-Name` from outside HTTP calls?** Call the same URL with `-H 'X-Fission-Timer-Name: fake'` and return `req.trigger`. If it answers `cron`, outside callers can make a request look like the scheduler's. The SDK already documents that `trigger` must never be used for access decisions, so this is informational; record the answer in this section.

---

## 10. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| Capp condition `ImageUpdateResolved=False`, reason `NoMatchingTag` | no image with the tracked tag yet (first build not finished or failed) | check the ImageBuild's `BuildSucceeded` condition and its BuildRun logs |
| `ImageUpdateResolved=False`, reason `CredentialNotFound` or `CredentialInvalid` | the `credentialsSecretRef` Secret is missing, or not a valid `kubernetes.io/dockerconfigjson` | recreate the namespace's registry Secret (§6) |
| `ImageUpdateResolved=False`, reason `RegistryUnauthorized` | the registry rejects the robot's credentials | check the robot account and its access to `rcs-apps/` |
| `ImageUpdateResolved=False`, reason `RegistryUnavailable` | the operator cannot reach the registry | network policy or proxy settings between the operator and the registry |
| new version built but not serving | waiting for the next poll | wait up to `pollInterval`, which should be 1m (§5.1) |
| pods `ImagePullBackOff` while `ImageUpdateResolved=True` | no pull secret: the imageUpdate Secret is not used for pulls | add an image pull secret or ServiceAccount set-up (§6) |
| ImageBuild condition reason `MissingPolicy` | no `ImageBuildPolicy` | create it (§5.3) |
| ImageBuild condition reason `BuildStrategyNotFound` | the policy names a ClusterBuildStrategy that is not installed | install Shipwright's `buildah-strategy-managed-push` (§5.3) |
| ImageBuild condition reason `BuildRunFailed` | the app's Docker build failed (often: a package missing from the npm mirror) | read the BuildRun's pod logs; mirror the package (§3.2) |
| function create or update refused with `the code in source.path … is N bytes as it is stored; the limit is 262144 bytes` | bundle over the 256 KiB cfunc literal limit | the app's `npm run build` already fails with `bundle is N bytes, over the 262144-byte cfunc limit`; remove large imports from the function |
| function fails to load, with a syntax error or `fetch is not defined` | the Node flavor's image runs Node < 20 | use a Node ≥ 20 environment image (§2) |
| function gets 401 from the data endpoint | `RCS_DATA_TOKEN` differs between the function and the main Capp | set the same token on both (studio does this) |
| app logs `database is locked` | NFS locking unavailable, or two writers (main Capp scaled above 1) | NFSv4 or NFSv3 with `lockd`; keep the main Capp at one replica (§5.4) |
| main Capp crash-loops with `RCS_DATA_TOKEN must be set` / `RCS_AUTH_MODE must be …` | runtime env missing | check the app's env against §8.1 |
| preview shows "Open this preview from Studio" | no valid `rcs_preview` cookie: link expired (60 s, single use), session expired (12 h), workspace restarted, or the browser blocked the cookie | open the preview from Studio again; behind plain HTTP set `PREVIEW_COOKIE_SECURE=false` |
| preview shows "The preview is starting" | Vite is not up yet, or the dev process crashed | the page reloads itself every second until Vite answers. If it stays, check the workspace logs (`/_ws/logs`). The agent starts a crashed dev process again by itself (after 1 s, doubling up to 30 s), so a round that fixes the code brings the preview back; `POST /_ws/restart` restarts it at once |
| tree upload answers 400 | the archive has a symlink, hard link, absolute path or `..` entry, or is not a tar.gz | upload regular files and directories only |
| `whoami` answers 501 | capp-backend runs `auth.mode: passthrough` | use `openshift` or `ldap` (§5.2) |
| `POST …/apps` answers 400 `INVALID_NAME` | the name is not 1–40 lowercase letters, digits and dashes, starts with `studio-`, or makes a hostname label longer than 63 | choose a shorter name; check `appHostname`/`workspaceHostname` (§8.9) |
| `POST …/apps` answers 409 `NOT_AN_APP` | a GitLab project with that path exists and its `main` has no valid `rcs-app.yaml` | use another name, or remove the project |
| `POST …/apps` answers 409 `APP_PENDING_DELETION` or `REPO_PENDING_DELETION` | an app of that name was deleted and GitLab still keeps its project for the deletion delay | use another name, wait, or delete the project permanently in GitLab (§8.9, Deleting an app) |
| an app stays `deleting`, with `deletion.error` | a step of the delete failed (often: capp-backend refused a delete) | fix the cause and delete the app again; it resumes |
| an app stays `pendingDeletion` past the deletion delay | studio's log has `checking apps pending deletion` warnings, or the project was restored in GitLab | check studio's GitLab token and egress; delete the restored project again in GitLab |
| `POST …/sessions` answers 409 `LOCKED` | another user's session holds the app | wait until `expiresAt`; the lease frees 2 minutes after their last heartbeat |
| round ends `auth_expired` | the user's capp-backend token expired during the round | log in again and send the message again; edits are kept |
| round ends `workspace_error` | the workspace did not answer: not Ready (quota, image pull), or studio cannot reach `workspaceHostname` | `kubectl describe capp studio-ws-<app>`; check studio's egress and CA trust (§8.6, §8.10) |
| round ends `model_error` | the model endpoint failed, refused tool calls, or the stream broke | studio's log has the endpoint's answer; check §8.5 |
| round ends `checks_failed` / `step_limit` | the model could not make the checks pass, or kept going | `round.failed` lists the failing check's output; rephrase the request, or raise `agent.maxSteps` or `agent.maxRoundDuration` (§8.7) |
| event stream stops every 60 s or so | a proxy closes idle or buffered responses | the route settings of §8.8; the UI reconnects with `Last-Event-ID` |
| the console shows no **Studio** section | the console's `studioUrl` is empty, or the selected cluster is not in studio's `clusters` | set `studioUrl` (§8.11); check `GET /api/v1/clusters` |
| the browser console shows a CORS error for studio's URL | studio's `console.url` is not the console's exact origin (scheme, host and port) | fix `console.url`, or add the origin to `console.extraOrigins` (§8.11) |
| publish answers 412 `PREREQUISITES_MISSING` | `studio-registry`, `studio-git` or the cfunc pool is missing in the namespace | `POST …/prerequisites/fix` (§6) |
| publish answers 409 `MAIN_MOVED` or `PUBLISH_RUNNING` | someone pushed to `main`, or another publish of the app was starting | publish again |
| publish answers 409 `MAIN_CONFLICT` | `main` was changed outside studio in a way that conflicts with the draft | start a session (it merges `main` into the draft) and let the agent resolve it |
| publish answers 422 `INVALID_APP` | `spec.auth.enabled: false`, or `spec.service.env` sets `RCS_*` or `PORT` | fix `rcs-app.yaml` in a session and publish again |
| publish answers 409 `UNRESOLVED_CONFLICTS` | a merge from `main` left conflict markers that no round resolved | open a session and ask the agent to resolve the listed files |
| create or publish answers 409 `NAME_TAKEN` | a Capp, ImageBuild, function or runtime Secret of that name exists that studio did not create, or that is labelled for another studio app | choose another app (or function) name, or remove the old workload |
| create, session or publish answers 403 `EDIT_FORBIDDEN` | the user can read the namespace but not change it | ask a namespace admin for edit rights |
| publish `failed`: "the image build was deleted" or "the app's Capp was deleted" | the ImageBuild or Capp was deleted while the publish was building or deploying (checked from 2 minutes after it started) | publish again; it recreates both |
| publish stays `building` | the ImageBuild has not observed this revision yet, or the BuildRun is queued | `kubectl get imagebuild <app> -o yaml` (`revision`, conditions) |
| studio pod fails to start with `template … is not packed` | the image was built with `PACK_SKIP_LOCK=1`, or the template folder was replaced | rebuild the image with the SDK on the mirror (§4.4) |
| studio pod fails with a `store:` or `database is locked` error | the NFS export is not writable by UID 65532, or `journalMode` is `wal` | fix the export permissions; the chart forces `delete` |
| a job's log line shows `401` | `STUDIO_JOBS_TOKEN` in studio and in the function's Secret differ, or studio was not restarted after the Secret changed | both read `studio-jobs-token`; restart studio's Capp (bump the revision) after changing it |
| jobs never run: no `studio job` lines in the Fission pool's log | studio's namespace lacks `fission.io/enabled=true` under dynamic tenancy, or the TimeTriggers were not admitted | label the namespace (§8.13) and check `kubectl -n rcs-studio get timetriggers` |
| a job answers `JOB_FAILED` with `studio's service credential` | `STUDIO_SERVICE_TOKEN` is rejected by capp-backend (wrong auth mode, or the token Secret is empty) | check `studio-jobs-sa-token` has a `token`, and capp-backend forwards Kubernetes tokens (§8.13) |
| a job's report has `failed` > 0 with `forbidden` | the ClusterRole `studio-jobs-<namespace>` lacks a verb, or backend-policy mode has no subject for it | grant the §8.13 verbs |
