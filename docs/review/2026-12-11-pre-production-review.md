# Pre-production review: open findings (2026-12-11)

A pre-production review covered studio's code and documentation, and how studio fits into the RCS platform (container-app-operator, capp-backend, the RCS console). This file lists what the review found and did **not** fix, so it can be reviewed and fixed later.

What it fixed is already in studio's history, from `ccbf81c` to `c09ebc2`. Each commit says what was wrong. Two of those changes matter when you read this file:
- Apps refuse cross-origin writes, but only from SDK 0.3.1, so existing apps get this when they upgrade the SDK.
- Studio's own images keep public build defaults, because they are built on a connected machine; the deployed service runs disconnected (`docs/deployment.md` §3).

**Verdict: don't ship yet.** Inside studio the code is in good shape. Two cross-repo blockers (B1, B2) stop the product from working safely end to end. Ship once those are fixed and the architecture items A1 to A3 are decided.

Sections:
- [Blockers](#blockers)
- [Architecture proposals](#architecture-proposals): these change several repositories; decide before building
- [Disconnected operation](#disconnected-operation): runtime only
- [Open findings by severity](#open-findings-by-severity)
- [Pull request follow-ups](#pull-request-follow-ups)

## Blockers

### B1. capp-backend has no `imagebuilds` resource

Studio's builder (`internal/adapters/builder/imagebuild`) creates and reads ImageBuilds through capp-backend (`internal/cappbackend/client.go`: `GetImageBuild`, `CreateImageBuild`, `UpdateImageBuild`, `DeleteImageBuild`). capp-backend's `main` has no such resource, so every publish fails at the build step. `docs/deployment.md` §2 lists it as pending (another team).

**Needs:** capp-backend: an `imagebuilds` namespaced resource (CRUD, plus status) matching `cappbackend.ImageBuildRequest`/`ImageBuildResponse`.

### B2. Any Capp author can mount any app's data

Nothing restricts the server and path of Capp `nfsVolumes`:
- operator: `internal/kinds/capp/resourcemanagers/nfspvc.go:45-46` and `api/v1alpha1/capp_types.go:186-190`;
- capp-backend: passes them through.

Studio keeps each app's data at `<exportPath>/<cluster>/<namespace>/<app>` (`internal/adapters/runtime/capp/runtime.go`), and its own store on the same export. So anyone who can create a Capp in any namespace can mount another namespace's app data, or studio's store, which holds workspace tokens, chats and overlays. `docs/deployment.md` §5.4 even suggests turning `root_squash` off.

**Needs:** see A1.

## Architecture proposals

Each of these changes more than one repository. Decide before building.

### A1. Data isolation and NFS ownership (operator, capp-backend, studio). Recommended first.

**Problem:** B2. App data security relies on NFS paths that nothing enforces.

**Options:**
- (a) An admission check in the operator (webhook): an allow-list of NFS servers and path prefixes per namespace, held in CappConfig, for example `<exportPath>/<cluster>/<namespace>/`. Studio's store path stays outside every namespace's prefix.
- (b) Studio provisions a PVC per app, and the Capp mounts the PVC instead of raw NFS.
- (c) Per-app storage through a CSI driver with subPath isolation.

**Recommendation:** (a) now, since it is small and closes B2. Consider (c) later. Also drop the `root_squash` advice from §5.4.

### A2. Background jobs are overbuilt (studio, capp-backend RBAC). High.

**Problem:**
- A Fission cron function (`deploy/helm/studio/files/jobs.js`) calls studio's public `/internal/jobs` route with a shared token.
- The jobs then run as a service identity whose ClusterRole (`deploy/helm/studio/templates/jobs*.yaml`) allows cluster-wide delete on every Capp and Secret.
- The identity is a ServiceAccount token, which works only in capp-backend's home cluster (A8).

**Options:**
- An in-process scheduler in the single studio replica. This removes the token, the route, the Fission dependency and one hop.
- `publish-tracking` is redundant: publish status is computed when it is read. Drop it.
- `workspace-cleanup`: let workspace Capps scale to zero (Knative) instead of deleting them. Studio already re-uploads the tree when a workspace restores. This removes the cluster-wide delete permission.

**Recommendation:** an in-process scheduler, plus scale-to-zero workspaces, and drop publish-tracking.

### A3. Shared credentials copied into every namespace (studio, platform). High.

**Problem:** `internal/adapters/credentials/shared` and the prerequisites "fix" copy one registry robot and one GitLab clone token into every namespace that uses studio. A leak from any namespace exposes the credential for all of them.

**Recommendation:** credential distribution belongs to the platform. For example: per-namespace registry robot accounts and GitLab deploy tokens, issued by a platform controller or the operator. Studio then only checks that they exist.

### A4. GitLab access sync lives in studio (studio, platform). Medium.

**Problem:** `internal/adapters/accesssync/namespacegitlab` shares GitLab groups with the users of a namespace.
- It never removes a share.
- It fails every hour for namespaces that were deleted.

**Recommendation:** use GitLab's LDAP group sync, or a platform controller that owns the namespace → GitLab mapping. At the least, remove stale shares and skip deleted namespaces.

### A5. No app lifecycle: apps cannot be deleted (studio, capp-backend). Medium.

**Problem:** nothing deletes an app's repository, Capp, ImageBuild, functions, runtime Secret or NFS data. Ended sessions' events and overlays are never purged, so the store grows without bound.

**Needs:**
- A studio `DELETE` app route.
- capp-backend deletes by label selector; the labels come from capp-backend PR #254 and studio PR #1.
- A retention policy for ended sessions.

### A6. App login broker vs platform OIDC. Low.

The broker is reasonable while the platform has no OIDC provider. If the platform adds one, apps should log in through it and the broker should go.

### A7. Public function triggers and the data endpoint (operator, studio). Medium.

**Problem:** function HTTP triggers are public and unauthenticated. `/_rcs/data` is served on each app's public route, protected only by a bearer token.

**Options:** block `/_rcs/data` on the public hostname at the route (operator or Knative), so only cluster-local callers reach it; and authenticate function HTTP triggers.

### A8. Multi-cluster jobs and high availability (studio, capp-backend). Low.

- The jobs' ServiceAccount token works only where capp-backend does its TokenReview, its home cluster, so jobs cannot act on other clusters (documented in §8.13). Use an LDAP service user, or a per-cluster identity.
- Studio runs one replica on SQLite over NFS. High availability needs a shared store and pub/sub for session events.

### A9. Log streaming is duplicated (studio, capp-backend). Low.

capp-backend's Capp `/logs` and studio's workspace log streaming overlap. Consider one log path.

## Disconnected operation

The deployed system must run without internet access; builds may use it (`docs/deployment.md` §3). Studio itself has no runtime internet dependency. These remain elsewhere.

### capp-backend `/docs` reaches the internet and leaks tokens. High.

`internal/server/ui/ui.go:47-50`: the embedded Scalar bundle (`scalar.min.js`) defaults to:
- `proxyUrl: https://proxy.scalar.com`, so "Send request" goes through Scalar's proxy with the user's `Authorization` header;
- `withDefaultFonts: true`, so fonts load from `fonts.scalar.com`.

**Fix:** add `withDefaultFonts: false` and `proxyUrl: ""` to the configuration in `ui.go`.

### Chart image defaults. Low.

These must be overridden in a disconnected cluster; they are values, not code:
- capp-backend chart: `image.repository` (`helm/capp-backend/values.yaml:6`) and `resources.cfunc.registryPrefix: ghcr.io/fission` (line 190);
- capp-frontend chart: `image.repository: ghcr.io/dana-team/capp-frontend`;
- container-app-operator chart: `values.yaml:22`.

`docs/deployment.md` §3.7 lists them.

## Open findings by severity

### High

- **H1. The jobs ClusterRole allows cluster-wide delete** on Capps and Secrets: see A2.
- **H2. The capp-backend Scalar proxy leaks tokens:** see [Disconnected operation](#disconnected-operation).

### Medium

- **M1. One lock serialises every session's events.** `internal/session`: `emitMu` is held across `Store.AppendEvent`. One slow write (SQLite over NFS) delays every session's events.
  - **Fix:** a lock per session, or take the sequence number under the lock and write outside it.
- **M2. Ended sessions are never purged:** see A5.
- **M3. Access sync** never removes shares and fails hourly for deleted namespaces: see A4.
- **M4. Publish merges what it did not check.**
  - Publish validates the draft tree, then merges whatever the draft branch holds at merge time. A round committed in between is not re-checked, for example for conflict markers.
  - **Fix:** merge the exact commit that was validated, and refuse when the draft moved since.
- **M5. Console session events** (capp-frontend `src/studio/pages/StudioSessionPage.tsx:83` and `src/studio/session/reducer.ts`):
  - `file.deleted` is not handled, so a deleted file stays in the tree;
  - `round.cancelled` is handled, but studio never emits it (dead code, or a missing event in studio);
  - a `file.streaming` entry without a matching `file.written` stays listed as being written.

### Low

- **L1.** A user who returns while cleanup holds the session lock briefly sees "studio is editing" (`internal/session/service.go:502`).
- **L2.** `config.publicURL` is not checked as an `https` URL in Go; only the Helm chart checks it.
- **L3.** The SQLite DSN path is not escaped (`internal/adapters/store/sqlite`). A path with `?` or `#` breaks the DSN.
- **L4.** The new error codes `MAIN_MOVED`, `PUBLISH_RUNNING` and `STANDBY` show the server's message in the console. Add friendly texts to capp-frontend `src/studio/lib/messages.ts`.
- **L5.** Same-user code in a workspace can still read `WORKSPACE_TOKEN` from `/proc/1/environ`. Since `7fc6c0d` the app's processes no longer inherit it, but only a separate user or PID namespace would fully isolate it (§4.2 documents this).

Apart from M5 and L4, the console's types, routes, SSE event types and reason codes match studio's API.

## Pull request follow-ups

- **studio#1** (`feat/app-labels`, draft):
  - It touches `go.mod`/`go.sum`, which `0b9a4f2` also changed. Rebase it on `main`.
  - It depends on capp-backend#254. Bump capp-backend to the release that contains #254 before merging.
- **capp-backend#254** (client labels) must merge first for studio#1 and for the console's app links in capp-frontend#233.
