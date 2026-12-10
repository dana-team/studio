# RCS Studio — AI App Generation on the RCS Stack (POC)

## Intent

An open-source, Base44-style platform where a user describes an app in chat, a coding model generates it, and the app runs natively on the RCS stack — as Capps (frontends and backends) and, where it fits, cfunc/Fission functions.

It must run entirely inside an air-gapped environment that already has the full RCS stack deployed and API access to a strong coding model (OpenAI-compatible endpoint). The model itself is out of scope.

Market research (December 2026) found no existing open-source tool that does this: the closest (Cloudflare VibeSDK, Convex Chef, bolt.diy, Dyad, open-lovable, Tinykit, OpenHands) are all tied to an external runtime (Cloudflare, WebContainers, E2B, Convex cloud) or are single-user desktop tools. We borrow ideas, not code:
- **VibeSDK:** separate the live preview sandbox from the deploy pipeline.
- **Chef / Base44:** generate against a *fixed* backend SDK, not a freshly invented backend per app. This is the single biggest lever on output quality.
- **bolt.diy / Dyad:** streaming UX of code being written.

**Why now:** this is a quick-and-dirty POC, but if it lands it may become a large, many-user platform. So the POC is built small but on an architecture that scales and is open for extension, closed for modification (OCP) in every dimension.

## Goals

1. A user picks one of their existing namespaces, describes an app, and watches it being built in real time: chat, files streaming in, and a live running preview side by side.
2. The user keeps refining the app by chat. Every round is a git commit.
3. Generated code is never hidden. It lives in a git repo the user (and their team) can access, clone, and take over.
4. "Publish" makes the app available at a stable URL as a Capp, built in-cluster, with optional Fission functions for scheduled/event-driven work.
5. Generated apps have a persistent data layer behind a stable SDK.
6. Every integration point (model, git, builds, runtime, preview, data, auth, access sync, templates, studio storage) is a port with swappable adapters.

## Non-goals (POC)

- Review / approval environment before going live (day 2).
- Anonymous / public generated apps.
- Horizontal scaling of studio itself and of a single generated app's data layer (the design must allow it; the POC need not do it).
- Multiple stacks for generated apps.
- Choosing, hosting, or serving the LLM.

## Anti-goals

- **No per-app stateful backend instances** (one Convex/Supabase/PocketBase per app). Rejected because it does not scale.
- **Studio must never have more rights than the user** for workloads in the user's namespace.
- **The generator must not invent an architecture per app.** Every app is built on one fixed skeleton.
- **Nothing may require internet access.** Builds and previews use mirrored dependencies only.
- **Studio is not hard-wired to GitLab, ImageBuild, SQLite, etc.** Adding a provider must not mean editing the core.

## Constraints

- Air-gapped. A container registry, an npm mirror, a GitLab instance, and the RCS stack are available inside. Everything a generated app needs (npm packages, base images, the `@rcs/sdk` package) must be in the mirrors.
- Existing RCS stack (all on `main`):
  - **container-app-operator:** Capp with `imageUpdate` (commit `fc644c3`). A Capp tracks `repository` + `tag` via a `credentialsSecretRef`, the tracked container omits `image`, and polling is set cluster-wide by `CappConfig.spec.imageUpdate.pollInterval` (default 5m, min 1m). Capp supports NFS volumes and multiple containers.
  - **capp-backend:** multi-cluster API. Auth modes on `main` are `passthrough`, `openshift` and `ldap`; authorization is Kubernetes RBAC or `backend-policy`. The target environment runs **openshift + Kubernetes RBAC today and is migrating to ldap + backend-policy**, so studio must work with both. There is no whoami endpoint yet. It provides:
    - Capp CRUD, including `imageUpdate` (`pkg/api/capps`);
    - cfunc functions (Fission Function + Package + triggers, code cloned from the configured `resources.cfunc.functions.git.baseURL`);
    - pools;
    - secrets and configmaps;
    - namespace membership: in Kubernetes mode, a `users` list backed by the `<ns>-capp-access` RoleBinding; in backend-policy mode, `users` holds direct editors only and groups/viewers live in policy `bindings`.

    Request/response DTOs are importable from `pkg/api/...`.
  - **image-builder-operator** (`dana-team/image-builder-operator`): `ImageBuild` (`build.dana.io/v1alpha1`) builds from git with Shipwright + Tekton, using buildah when a Dockerfile is present. It pushes to `spec.output.image`, reports `status.latestImage`, and supports `rebuild.mode: OnCommit` via a git webhook. Not fully fleshed out yet; the team wants to use it.
- Resources are governed by namespace quotas. Apps go into **existing** user namespaces.
- capp-backend namespace usernames are identical to GitLab usernames.

## Approaches considered

| | Approach | Trade-off | Verdict |
|---|---|---|---|
| A | Extend capp-backend + capp-frontend with a generator module | Fastest start, reuses auth and routing. But it couples long-running agent sessions and streaming to the CRUD gateway (no independent scaling or releases) and grows capp-backend into a monolith, which violates OCP. | Rejected |
| **B** | **New standalone service, `studio`, with a ports-and-adapters core. It talks to the cluster only through capp-backend, and each app repo carries a declarative `rcs-app.yaml`.** | A new service to run, but it scales and releases independently, and every integration is an adapter. | **Chosen** |
| C | Operator-first: `App`/`Workspace` CRDs, agent writes to git, operator reconciles | Most Kubernetes-native, but real-time streaming fits CRDs badly and it has the largest upfront cost. | Deferred. B's `rcs-app.yaml` lets an operator take over deployment later without changing studio. |

## Decisions

### D1. Topology

A new repository, **`github.com/dana-team/studio`** (cloned next to the other projects as `studio/`):
- repo root: Go API (Gin, matching capp-backend). It imports `capp-backend/pkg/api` DTOs.
- `web/`: React + Vite UI, matching capp-frontend conventions. **Superseded 2026-12-10:** the UI moved into capp-frontend as its Studio section (`src/studio/`), so users log in once and app logins ride the console's session; this repository serves only the API.
- `templates/`: app skeleton(s).
- `sdk/`: the `@rcs/sdk` TypeScript package, published to the internal npm mirror.
- `workspace/`: the preview workspace image.

```
 Browser (studio web)
   │  REST + SSE/WebSocket (session event stream)
   ▼
 studio API ──────► ModelProvider ──► OpenAI-compatible coding model
   │   (agent loop, sessions, ports)
   ├─► GitProvider ─────► GitLab (group per namespace, repo per app)
   ├─► AccessSync ──────► capp-backend namespace users → GitLab group members
   ├─► PreviewProvider ─► workspace Capp in the user's namespace (via capp-backend)
   ├─► Builder ─────────► ImageBuild in the user's namespace (via capp-backend)
   ├─► Runtime ─────────► Capp (imageUpdate) + cfunc functions (via capp-backend)
   ├─► AppAuthProvider ─► studio login broker (tokens for generated apps)
   └─► Store ───────────► studio's own session DB (SQLite in POC)

 Cluster side (unchanged operators):
   publish (merge to main, bump revision) ─► ImageBuild ─► registry ─► Capp imageUpdate poll ─► new revision
   cron cfunc functions (D14): workspace cleanup, AccessSync, publish tracking
```

### D2. Studio identity and permissions

- Studio users log in through capp-backend's own login flow, whatever the auth mode (OpenShift OAuth redirect today, LDAP `/api/v1/auth/login` after the migration). The studio UI holds the capp-backend token, and the studio API forwards it on every capp-backend call. All interactive namespace-scoped work (Capps, functions, ImageBuilds, secrets, preview workspaces) is therefore done **as the user**, under the user's RBAC and quota.
- Studio learns the username (for commit authorship, access sync and preview identity) from a new capp-backend **whoami** endpoint (D13).
- **The one exception: background jobs** (D14) run with studio's own narrowly scoped service credential, because no user is present.
- Studio holds only platform credentials that users must not need:
  - a GitLab service token (create groups and repos, manage members, push commits *authored as the user*);
  - registry robot credentials;
  - the signing key for generated-app login tokens (D11).

### D3. Ports (OCP)

The core (agent loop, session orchestration, event streaming) depends only on these interfaces. Every adapter is registered by name and selected in configuration. Adding a provider means adding an adapter package and changing no core code.

| Port | Responsibility | POC adapter |
|---|---|---|
| `ModelProvider` | chat-completion with tool calls, streaming | OpenAI-compatible HTTP |
| `GitProvider` | create group/repo, commit and push, read tree | GitLab API + go-git |
| `AccessSync` | make repo-group membership match a membership source | two membership sources: Kubernetes-mode namespace `users`, and backend-policy `bindings` (users + groups); one sink: GitLab group (Developer) |
| `PreviewProvider` | create/destroy a live workspace; write files; run commands; stream logs; preview URL | workspace Capp (D6) |
| `Builder` | ensure a build for app repo → image; report status | `ImageBuild` via capp-backend (D9) |
| `Runtime` | ensure the app's deployed resources from `rcs-app.yaml` | Capp + cfunc via capp-backend |
| `AppAuthProvider` | log users in to generated apps | studio as login broker (D11) |
| `Template` | app skeleton, system prompt, agent tool set, validation commands | `ts-react-hono` |
| `Store` | sessions, chat history, app ↔ repo ↔ namespace index | SQLite |
| `CredentialProvider` | the registry and git credentials placed in a namespace (push/pull/discovery Secret, clone Secret) | `shared`: one configured robot + one GitLab credential for every namespace |

The generated-app data layer has its own port, on the app side rather than in studio: `DataProvider` inside `@rcs/sdk` (D8).

### D4. App = git repo + `rcs-app.yaml`

- **The repo is the source of truth.** Studio deploys what is in git, so an engineer editing the repo by hand gets the same deploy path as the generator.
- **Repo location:** GitLab group `rcs-apps/<cluster>/<namespace>`, project `<app-name>`.
- **`rcs-app.yaml`** is versioned (`apiVersion: studio.rcs.dana.io/v1alpha1`) and declares:
  - app name and template id/version;
  - the main service: path, port, env, and resource size within namespace quota;
  - functions: name, source path, triggers (http/cron);
  - data entities: name and JSON-schema fields;
  - auth: enabled, and allowed groups/users (default: namespace members).

  Unknown fields are rejected by studio's validator. New capabilities are added as new optional sections plus the adapters that act on them. That keeps it open for extension, and it is also the contract a future operator (Approach C) would reconcile.

### D5. Generated app skeleton (template `ts-react-hono`)

TypeScript end to end, chosen because coding models are strongest there and the UI and API share types:
- `web/`: React + Vite UI.
- `server/`: Hono on Node. It serves the built UI and the app API in **one main Capp per app** (always present, even for job-style apps, so there is a place for status and logs).
- `functions/<name>/`: optional Node functions for cron/webhook/event work, deployed as cfunc functions. The model adds them only when the request calls for scheduled or event-driven behavior.
- `Dockerfile`: always present, so ImageBuild uses the buildah strategy, never buildpacks. Buildpacks fetch from the internet. The Dockerfile installs from the internal npm mirror.
- `rcs-app.yaml`.

The model only edits inside this skeleton. A template version bump is a new template, not an edit to existing apps.

### D6. Live preview (real-time experience)

- **One workspace per editing session:** a Capp in the user's namespace, created via capp-backend, so it counts against quota.
  - `minScale: 1` while the session is active.
  - Deleted (or `state: disabled`) after an idle timeout.
- **The workspace image** (`studio/workspace/`) contains:
  - Node and the template's dependencies, pre-installed from the mirror;
  - a small **workspace agent**: an HTTP API for writing and reading files, running allow-listed commands (typecheck, build, test, dev-server restart), and streaming logs;
  - the Vite dev server with HMR, plus the Hono server in watch mode.
- **Functions run in preview through a local shim** that mounts each function as a route and runs cron triggers on demand. They do not deploy to Fission during preview.
- **Data in preview** uses a throwaway SQLite file inside the workspace.
- **Session start:** studio clones the app repo into the workspace. A crashed workspace is rebuilt from git plus the uncommitted edits that studio keeps in its `Store`.
- **Access control (my call):** the workspace agent API is reachable only by studio (shared per-session token). The workspace agent also fronts the dev server as a reverse proxy, HMR websockets included. It admits a browser only with a session cookie, obtained from a one-time link that studio gives the logged-in user. The preview URL alone grants nothing.

### D7. Agent loop

- The model works through tools only. It never returns free-form code blocks.
- **Tools:**
  - `list_files`, `read_file`;
  - `write_file`, streamed to the UI as it is written;
  - `delete_file`;
  - `run_check`: typecheck/build/test via the workspace;
  - `add_function`, `add_entity`: these edit `rcs-app.yaml` through a validator;
  - `finish`.

  The tool set comes from the `Template`.
- **A round ends only when** `run_check` passes and `rcs-app.yaml` validates (bounded retries). Studio then commits with the user as author, and the commit message is derived from the user's request.
- **Branches (my call):** every round is committed and pushed to `studio/draft`, so rounds are durable but never go live. **Publish** merges `studio/draft` into `main`. At session start, studio merges `main` into `studio/draft`, so hand edits on `main` are picked up; a conflict is shown to the user and handed to the agent to resolve.
- **One active editing session per app (my call):** a lock in `Store`, with a lease that expires if the session dies.
- **Every model token, tool call, file write, command output and status change** is an event on the session stream (SSE or WebSocket), which drives the three-pane UI:

```
┌ Chat ─────────────┬ Files / Code (streaming) ──┬ Live app ────────────┐
│ > build a ticket  │ ▸ web/                     │ ┌──────────────────┐ │
│   tracker with... │   ▸ src/Tickets.tsx  ▌     │ │ Tickets   [+New] │ │
│ ✓ schema created  │ ▸ server/routes.ts         │ │ #12 VPN down  ●  │ │
│ ✓ UI generated    │ ▸ functions/daily/index.ts │ │ #11 Disk full ○  │ │
│ … deploying       │                            │ └──────────────────┘ │
└───────────────────┴────────────────────────────┴──────────────────────┘
```

### D8. Data layer: `@rcs/sdk`

- Generated code reaches data only through `@rcs/sdk`. Entity CRUD and queries are typed from the `rcs-app.yaml` entities, and the SDK also exposes the current user (D11). This fixed SDK surface is what the model is prompted against.
- **The SDK has a `DataProvider` interface.**
  - **POC adapter:** SQLite on an NFS volume mounted into the main Capp, which runs as a **single replica** (max scale 1). Migrations derive from the entity schemas and run at startup.
  - **Rollout overlap (my call, accepted for the POC):** during a Knative rollout the old and new revisions can briefly both run against the SQLite file. Startup migrations take an exclusive lock and are idempotent. The overlap disappears with the shared data API.
  - **NFS location (my call):** one NFS server and export path in studio's configuration, with a subdirectory per app (`<export>/<cluster>/<namespace>/<app>`).
  - **Functions never open the database.** Their SDK uses an HTTP `DataProvider` that calls the main Capp's internal data endpoint, so SQLite keeps one writer.
- **Scale path (not in POC):** a shared, multi-tenant, stateless data API (a Capp) on a shared HA Postgres (CloudNativePG), with a schema per app and more clusters added as cells. Moving an app means swapping its `DataProvider` to the HTTP adapter pointing at that service. Generated code does not change. Per-app stateful backends are an anti-goal.

### D9. Publish pipeline

1. **On the first publish of an app,** studio ensures (via `Builder` and `Runtime`):
   - an `ImageBuild` in the user's namespace with:
     - `source.git.url` = app repo, `revision` = the merged commit SHA;
     - `source.git.cloneSecret` = the namespace's git clone Secret (D10);
     - `buildFile.mode: Present`;
     - `output.image: <registry>/rcs-apps/<cluster>/<namespace>/<app>:latest`;
     - `pushSecret`;
   - a main Capp with `imageUpdate` (`containerName`, `repository`, `tag: latest`, `credentialsSecretRef`), plus:
     - the NFS volume;
     - a hostname;
     - the app's OIDC env (D11).
   - one cfunc function for each entry in `rcs-app.yaml`, with source = app repo and path = `functions/<name>`, on the git server cfunc is configured with.
2. **On every later publish,** studio merges `studio/draft` into `main` and sets the ImageBuild `revision` to the new commit SHA. That spec change triggers the rebuild, and the Capp operator picks up the new digest on its next poll. Studio re-applies every function (cfunc copies the code at create/update time) and applies any other `rcs-app.yaml` changes.
3. **The UI shows progress** from ImageBuild conditions, then Capp `ImageUpdateResolved` and `RolloutSucceeded`. Expected latency is build time plus up to one poll interval; recommend `pollInterval: 1m`.
4. **No webhooks (my call).** Builds are triggered only by the revision bump on publish. Mixing `OnCommit` webhooks with revision bumps is broken: the operator matches webhook refs against `refs/heads/<revision>`, so a SHA revision never matches again.
5. **Hand edits pushed to `main`** deploy on the next publish, or through a **Sync** action in studio that runs step 2 without a merge. Auto-deploy on push is out of scope for the POC.

### D10. Namespaces and access

- **Choosing a namespace:** the user picks one of their existing namespaces, listed by capp-backend the same way capp-frontend does.
- **Prerequisite check on first use** in a namespace. Studio checks for, and offers to create via capp-backend's secrets API as the user:
  - a registry `dockerconfigjson` Secret (push + `imageUpdate` discovery, from studio's robot credentials);
  - a git clone Secret for ImageBuild (from studio's GitLab credentials);
  - an image pull secret or ServiceAccount setup (the `imageUpdate` secret is not used for pulls);
  - a cfunc pool with a Node flavor;
  - NFS availability.
- **Shared credentials (POC, accepted and documented risk):** the `CredentialProvider` port's `shared` adapter copies one registry robot and one GitLab credential into every namespace that uses studio. Any team could therefore push over another team's image or clone another namespace's repo through a build. Overriding this later means writing a new `CredentialProvider` adapter (e.g. a registry robot per namespace, a GitLab deploy token per group) and selecting it in configuration; nothing else changes. The risk must also be stated in studio's README and admin docs.
- **`AccessSync`:** the namespace is the single source of truth for who can touch an app.
  - The GitLab group `rcs-apps/<cluster>/<namespace>` human members are made to equal the namespace members (role: Developer). Service accounts (studio's own, cfunc's git account) are excluded from the comparison and always kept.
  - Membership source: Kubernetes mode reads namespace `users`. Backend-policy mode reads `bindings`: users and groups with edit rights become Developer, viewers become Reporter.
  - It runs one-way, on app creation and periodically (D14).
  - Usernames are identical on both sides, so no mapping is needed.

### D11. Generated apps' own login

- **`AppAuthProvider` (POC adapter: studio as login broker; my call).** This works with any capp-backend auth mode and needs no per-app OIDC client or extra Dex.
  1. An unauthenticated request to a generated app is redirected to studio's `/app-login?app=<id>&return=<url>`.
  2. Studio authenticates the user through capp-backend's login flow, the same as studio's own login.
  3. Studio checks the user against the app's allowed users/groups, then issues a short-lived signed token for that app (audience = app id) and redirects back.
- **`@rcs/sdk/auth`:** middleware in the Hono server. It verifies tokens against studio's public key (JWKS endpoint), sets a session cookie, and exposes the current user to app code.
- **Default allowed users** are the namespace members (same source as D10). `rcs-app.yaml` can narrow or widen this.
- **Preview:** the workspace skips login and injects the studio user's identity (D6 access control applies).
- **Why a broker:** the environment has no OIDC provider today.
- **Later:** a real OIDC provider (Keycloak or Dex on the same LDAP) can replace the broker as a new adapter.

### D12. Studio's own state

- Git holds the apps.
- `Store` holds sessions, chat history, uncommitted edits, and the app index (app ↔ repo ↔ cluster/namespace). POC: SQLite.
- The studio API is otherwise stateless. Scaling it out later needs a shared `Store` adapter (e.g. Postgres) and a pub/sub for session event fan-out. Both are new adapters, not core changes.

### D13. Changes to existing projects

- **capp-backend:**
  - Add a namespaced `ImageBuild` resource (CRUD + status), following the existing handler/DTO pattern (`pkg/api/imagebuilds`). It needs entries in the backend-policy role table and the consolidated ClusterRole.
  - Add a **whoami** endpoint (username and groups of the caller) that works in both openshift and ldap modes.
  - Capp `imageUpdate`, cfunc, secrets and namespaces already exist.
- **container-app-operator:** none.
- **image-builder-operator:** none required. Webhooks are not used in the POC (D9).
- **Environment:**
  - `@rcs/sdk`, the template's dependencies, and the workspace and base images must be in the internal mirrors;
  - a Node Fission flavor must be configured in capp-backend cfunc;
  - CappConfig `imageUpdate.pollInterval` should be set to 1m.

### D14. Background jobs as RCS functions

Work that runs with no user present is deployed as **cron-triggered cfunc functions** in a studio-owned namespace. They run with studio's own service credential, scoped to exactly these jobs:
- **Idle workspace cleanup:** disable or delete preview workspaces whose session lease expired.
- **AccessSync:** the periodic reconciliation of GitLab group members against namespace membership.
- **Publish tracking:** follow ImageBuild and Capp status for publishes still in progress, and record the outcome in `Store`.

The interactive studio API never uses this credential. In backend-policy mode it is a policy subject with only the verbs these jobs need.

## Left to the builder

- The exact `rcs-app.yaml` schema fields, beyond the sections named in D4.
- Event stream transport (SSE vs WebSocket) and the event schema.
- Workspace agent API shape, command allow-list details, and the idle timeout value.
- Agent prompt wording, retry limits, and how much file context is sent per turn.
- UI layout details and styling.
- Exact registry path scheme and image tag naming, provided it matches between ImageBuild and Capp `imageUpdate`.
- `@rcs/sdk` API ergonomics, provided all data and auth access goes through it.
