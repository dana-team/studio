# Studio Plan 1 — capp-backend Support (whoami + ImageBuild) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add the two capp-backend capabilities RCS Studio depends on: a `whoami` endpoint and a namespaced `ImageBuild` resource. Both must work in Kubernetes-RBAC mode and in backend-policy mode.

**Architecture:** `whoami` reads the `auth.ClusterCredential` that authentication already puts on the Gin context. In backend-policy mode it needs a new policy category, `Authenticated`: verify the identity, require no cluster or namespace target. `ImageBuild` is a new namespaced resource handler that follows the existing pattern (`pkg/api/<resource>` DTOs, `internal/resources/namespaced/<resource>` handler, registry toggle, policy route rules, Helm RBAC, OpenAPI). It manages `build.dana.io/v1alpha1` `ImageBuild` objects from `github.com/dana-team/image-builder-operator`.

**Tech Stack:** Go, Gin, controller-runtime fake client, testify. Existing capp-backend conventions apply.

**Spec:** `docs/superpowers/specs/2026-12-07-rcs-studio-design.md` (sections D2, D9, D13). This is plan 1 of 4:
1. capp-backend (this plan);
2. app side (`@rcs/sdk`, template, workspace image);
3. studio core;
4. studio UI, login broker and background functions.

Plans 2 to 4 target `github.com/dana-team/studio`, cloned locally at `/home/dvir/projects/capp/studio`.

> **Status (2026-12-07):** Task 1 (whoami) is **DONE**: capp-backend branch `feat/studio-support`, commit `be7396c`, local and not pushed. Final review passed; one review fix (passthrough whoami audited as "denied", answered 501 by the policy middleware) is amended in. Deferred minors: audit `authority="none"` for allowed whoami; OpenAPI lacks the 503 response; `docs/backend-policy.md` lacks a whoami row; no test of the backend-policy route registration in `server.go`. **Tasks 2 and 3 (ImageBuild) are deferred to another team member.** Their routes and DTOs below are the contract studio (plans 2 to 4) codes against. If the implemented API differs, studio's `Builder` adapter is updated to match.

## Global Constraints

- Work in `/home/dvir/projects/capp/capp-backend` on a new branch `feat/studio-support`, created from an up-to-date `main`.
- Auth modes on `main` are `passthrough`, `openshift` and `ldap`. Authorization is Kubernetes RBAC (`authorization == nil` in `internal/server/server.go`) or backend-policy. Every new route must work in both authorization modes.
- DTOs live in `pkg/api/<resource>` and import only other DTO packages. Handler packages alias them in a `types.go`, as `internal/resources/namespaced/secrets/types.go` does.
- Objects created by the backend carry `consts.ManagedLabelKey: consts.ManagedLabelValue`. Lists show only labelled objects.
- The ImageBuild handler is off by default: config key `resources.imagebuilds.enabled`, default `false`, handler name `imagebuilds`. The ImageBuild CRDs exist only where image-builder-operator is installed.
- Builds are triggered by changing `spec.source.git.revision`. The handler never sets `spec.rebuild` or `spec.onCommit` (spec D9: no webhooks).
- Every new route is documented in `api/openapi.yaml`.
- `make test`, `make lint` and `make vet` pass at the end of every task.

## Review Focus

1. **`whoami` in `passthrough` mode,** where no username is verified. The expected result is `501` with code `NOT_SUPPORTED`, never `200` with an empty username. Tested in Task 1.
2. **A `PUT` that bumps `revision` on an ImageBuild whose status still shows the previous successful build.** The phase must read `Pending`, not `Succeeded`. Studio's publish tracking relies on this. Tested in Task 2.
3. **`whoami` in backend-policy mode for a user with no namespace bindings at all** must still return `200` with their identity. It must not be denied for lacking a target. Tested in Task 1.
4. **`POST` of an ImageBuild whose name already exists** must return `409`, not `500`. Tested in Task 3.
5. **A backend-policy viewer writing an ImageBuild** (`POST`, `PUT` or `DELETE`) must be denied. Reads must be allowed. Tested in Task 3.

---

### Task 1: `GET /api/v1/auth/whoami` ✅ DONE (`be7396c`)

**Files:**
- Create: `pkg/api/auth/types.go`
- Create: `internal/server/whoami.go`
- Modify: `internal/server/server.go`: register the route right after `registerAuthRoutes(authGroup, authMgr, cfg.Auth.Mode)`.
- Modify: `internal/middleware/policy/routes.go`: new `Authenticated` category and the route rule.
- Modify: `internal/middleware/policy/policy.go`: handle `Authenticated` after identity verification.
- Modify: `api/openapi.yaml`
- Test: `internal/server/whoami_test.go`, `internal/middleware/policy/routes_test.go`, `internal/server/policy_routes_test.go`

**Interfaces:**
- Produces:
  - `package auth` (`pkg/api/auth`): `type WhoAmIResponse struct { Username string `json:"username"`; Groups []string `json:"groups"`; AuthProvider string `json:"authProvider,omitempty"` }`. `Groups` is never `null` in JSON; an empty identity yields `[]`.
  - The route `GET /api/v1/auth/whoami` → `200 WhoAmIResponse`. Plans 3 and 4 call it to learn the caller's username and groups.

- [x] **Step 1: Write the failing tests** in `internal/server/whoami_test.go`, using `testutil.MockAuthManager` and a Kubernetes-mode server (`authorization == nil`):
  - `TestWhoAmI_ReturnsVerifiedIdentity`: the mock returns `ClusterCredential{ImpersonateUser: "alice", ImpersonateGroups: []string{"team-a"}, AuthProvider: "ldap"}`. Assert `200` and body `{"username":"alice","groups":["team-a"],"authProvider":"ldap"}`.
  - `TestWhoAmI_NoGroupsIsEmptyArray`: the credential has a user and nil groups. Assert the JSON `groups` is `[]`.
  - `TestWhoAmI_PassthroughIsNotSupported`: the credential has an empty `ImpersonateUser`. Assert `501` and error code `apierrors.CodeNotSupported`.
  - `TestWhoAmI_Unauthenticated`: the mock returns `auth.ErrUnauthenticated`. Assert `401`.

- [x] **Step 2: Run the tests to verify they fail**

  Run: `go test ./internal/server/ -run TestWhoAmI -v`
  Expected: FAIL. The route is not registered (404).

- [x] **Step 3: Implement `func whoamiHandler(c *gin.Context)` in `internal/server/whoami.go`**
  - It reads `auth.ClusterCredential` from `c.Get(string(middleware.CredentialKey))`.
  - An empty `ImpersonateUser` → `apierrors.Respond(c, apierrors.NewNotSupported("whoami"))`.
  - In `server.go`:
    - Kubernetes mode: `authGroup.GET("/whoami", middleware.Auth(authMgr), whoamiHandler)`;
    - backend-policy mode: `authGroup.GET("/whoami", whoamiHandler)`, because the global policy chain authenticates.
  - Add the `WhoAmIResponse` DTO.

- [x] **Step 4: Run the tests to verify they pass**

  Run: `go test ./internal/server/ -run TestWhoAmI -v`
  Expected: PASS

- [x] **Step 5: Write the failing policy tests**
  - In `internal/middleware/policy/routes_test.go`: `TestRoutes_WhoAmIIsAuthenticated`. `NewRoutes("")` then `Lookup(http.MethodGet, "/api/v1/auth/whoami")` returns `Rule{Category: Authenticated}` and `true`.
  - In `internal/server/policy_routes_test.go`, following that file's existing backend-policy server setup:
    - `TestPolicy_WhoAmIWithoutBindings`: a verified user with no policy bindings gets `200` and their username.
    - `TestPolicy_WhoAmIUnauthenticated`: no token gets `401`.

- [x] **Step 6: Run them to verify they fail**

  Run: `go test ./internal/middleware/policy/ ./internal/server/ -run 'WhoAmI' -v`
  Expected: FAIL. `Authenticated` is undefined, and the route is denied.

- [x] **Step 7: Add `Authenticated Category = "authenticated"`**
  - In `routes.go`, declare `GET /api/v1/auth/whoami` with `Rule{Category: Authenticated}`.
  - In `policy.go`, once `decision.identity` is verified and before the `clusterName == "" && !decision.isGlobalDiscovery()` denial, an `Authenticated` rule stores the credential under `middleware.CredentialKey`, logs the decision as allowed, and calls `c.Next()` without resolving a target.
  - Add the `/api/v1/auth/whoami` path to `api/openapi.yaml` with the `WhoAmIResponse` schema and its `401` and `501` responses.

- [x] **Step 8: Run all affected packages**

  Run: `go test ./internal/middleware/policy/... ./internal/server/... && make lint`
  Expected: PASS, no lint findings.

- [x] **Step 9: Commit**

```bash
git add pkg/api/auth internal/server/whoami.go internal/server/whoami_test.go internal/server/server.go internal/middleware/policy api/openapi.yaml internal/server/policy_routes_test.go
git commit -m "feat(auth): add whoami endpoint for both authorization modes"
```

---

### Task 2: ImageBuild scheme, DTOs and conversion

**Files:**
- Modify: `go.mod`, `go.sum`: add `github.com/dana-team/image-builder-operator` (`go get github.com/dana-team/image-builder-operator@main`). Import only its `api/v1alpha1` package.
- Modify: `pkg/k8s/helpers.go`: register `buildv1alpha1.AddToScheme` in `BuildScheme`, and add it to the doc comment.
- Create: `pkg/api/imagebuilds/types.go`
- Create: `internal/resources/namespaced/imagebuilds/types.go` (aliases)
- Create: `internal/resources/namespaced/imagebuilds/convert.go`
- Test: `internal/resources/namespaced/imagebuilds/convert_test.go`, `pkg/k8s/helpers_test.go`

**Interfaces:**
- Produces (`pkg/api/imagebuilds`):
  - `type ImageBuildRequest struct`, with:
    - `Name string` (json `name`, binding `required`);
    - `GitURL string` (`gitUrl`, required);
    - `Revision string` (`revision`);
    - `ContextDir string` (`contextDir`);
    - `CloneSecret string` (`cloneSecret`);
    - `BuildFileMode string` (`buildFileMode`, `"Present"` or `"Absent"`, empty means `"Present"`);
    - `OutputImage string` (`outputImage`, required);
    - `PushSecret string` (`pushSecret`).
  - `type ImageBuildUpdateRequest struct`: the same fields minus `Name`. It is a full replacement of the spec.
  - `type ImageBuildCondition struct { Type, Status, Reason, Message string }`, json lower-camel.
  - `type ImageBuildResponse struct`, with:
    - `Name`, `Namespace` and every request field;
    - `Phase string` (`phase`: one of `"Pending"`, `"Building"`, `"Succeeded"`, `"Failed"`);
    - `Message string`;
    - `LatestImage string` (`latestImage`);
    - `LastBuildRun string` (`lastBuildRun`);
    - `Generation int64`, `ObservedGeneration int64`;
    - `Conditions []ImageBuildCondition`;
    - `CreatedAt string`, `ResourceVersion string`.
  - `type ImageBuildListResponse struct { Items []ImageBuildResponse; Total int }`.
- Produces (handler package):
  - `func toImageBuild(namespace string, req ImageBuildRequest) *buildv1alpha1.ImageBuild`;
  - `func applyUpdate(ib *buildv1alpha1.ImageBuild, req ImageBuildUpdateRequest)`;
  - `func toResponse(ib *buildv1alpha1.ImageBuild) ImageBuildResponse`;
  - `func derivePhase(ib *buildv1alpha1.ImageBuild) (phase, message string)`;
  - `func validateRequest(name string, spec ImageBuildUpdateRequest) error`. It returns an `*apierrors.APIError` (400).

- [ ] **Step 1: Write the failing tests** in `convert_test.go`:
  - `TestToImageBuild_Defaults`: a request with empty `BuildFileMode` gives `Spec.BuildFile.Mode == "Present"`, `Spec.Source.Type == "Git"`, the managed label set, and `Spec.Rebuild == nil`, `Spec.OnCommit == nil`. `CloneSecret: "git-creds"` gives `Spec.Source.Git.CloneSecret.Name == "git-creds"`. An empty `CloneSecret` gives `nil`, and the same for `PushSecret`.
  - `TestDerivePhase`, table-driven:

| `generation` / `observedGeneration` | `Ready` | `BuildSucceeded` | Expected phase |
|---|---|---|---|
| 2 / 1 | any | `True` | `Pending` (Review Focus 2) |
| 1 / 1 | `False`, message `MissingPolicy…` | none | `Failed`, with Ready's message |
| 1 / 1 | `True` | none | `Pending` |
| 1 / 1 | `True` | `Unknown` (`BuildRunRunning`) | `Building` |
| 1 / 1 | `True` | `True` | `Succeeded` |
| 1 / 1 | `True` | `False` | `Failed`, with BuildSucceeded's message |

  - `TestApplyUpdate_ReplacesSpecKeepsMetadata`: labels and name are unchanged; revision, output image and secrets are replaced.
  - `TestValidateRequest`:
    - name `Bad_Name` → 400;
    - empty `gitUrl` → 400;
    - `outputImage` containing `@sha256:` → 400;
    - `buildFileMode: "Other"` → 400;
    - a valid request → nil.

  Add `TestBuildScheme_RegistersImageBuild` in `pkg/k8s/helpers_test.go`: the scheme recognises the GVK `build.dana.io/v1alpha1, Kind=ImageBuild`.

- [ ] **Step 2: Run the tests to verify they fail**

  Run: `go test ./internal/resources/namespaced/imagebuilds/ ./pkg/k8s/ -v`
  Expected: FAIL. Package and types are undefined.

- [ ] **Step 3: Implement the DTOs, aliases, scheme registration and the five functions above.**

  `derivePhase` checks in the table's order: generation first, then `Ready=False`, then `BuildSucceeded` absent / Unknown / True / False. Condition types are `"Ready"` and `"BuildSucceeded"`, as strings: the operator's constants live in its `internal` package and can't be imported.

- [ ] **Step 4: Run the tests to verify they pass**

  Run: `go test ./internal/resources/namespaced/imagebuilds/ ./pkg/k8s/ -v && make lint`
  Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add go.mod go.sum pkg/k8s pkg/api/imagebuilds internal/resources/namespaced/imagebuilds
git commit -m "feat(imagebuilds): add ImageBuild DTOs, conversion and phase derivation"
```

---

### Task 3: ImageBuild handler, routes, config, policy, RBAC, OpenAPI

**Files:**
- Create: `internal/resources/namespaced/imagebuilds/handler.go`
- Modify: `internal/config/config.go`:
  - `Imagebuilds ResourceToggle `mapstructure:"imagebuilds"`` in `ResourcesConfig`;
  - `v.SetDefault("resources.imagebuilds.enabled", false)`.
- Modify: `config/config.yaml`: a commented `imagebuilds:` block explaining that it requires image-builder-operator.
- Modify: `cmd/server/main.go`: `"imagebuilds": cfg.Resources.Imagebuilds.Enabled` in `enabledResources`, and `registry.Register(imagebuildhandler.New())`.
- Modify: `internal/middleware/policy/routes.go`: add `"imagebuilds"` to the resource loop that also holds `"cfunc/functions"`.
- Modify: `helm/capp-backend/templates/clusterrole.yaml` and `helm/capp-backend/templates/capp-user-cr.yaml`. When `config.resources.imagebuilds.enabled`, add apiGroup `build.dana.io`, resource `imagebuilds`, with verbs:
  - backend: `get, list, create, update, delete`;
  - user ClusterRole: `get, list, watch, create, update, patch, delete`.

  This mirrors the existing fission blocks.
- Modify: `api/openapi.yaml`
- Test: `internal/resources/namespaced/imagebuilds/handler_test.go`, `internal/middleware/policy/routes_test.go`

**Interfaces:**
- Consumes: Task 2's `toImageBuild`, `applyUpdate`, `toResponse` and `validateRequest`; `namespaced.ExtractClient`; `namespaced.ListAll`.
- Produces: `func New() *Handler`, `Name() == "imagebuilds"`, with these routes (relative to `/api/v1/clusters/:cluster`):
  - `GET /imagebuilds` → `ImageBuildListResponse` (all namespaces, managed only);
  - `GET /namespaces/:namespace/imagebuilds` → `ImageBuildListResponse`;
  - `GET /namespaces/:namespace/imagebuilds/:name` → `ImageBuildResponse`;
  - `POST /namespaces/:namespace/imagebuilds` (`ImageBuildRequest`) → `201 ImageBuildResponse`;
  - `PUT /namespaces/:namespace/imagebuilds/:name` (`ImageBuildUpdateRequest`) → `200 ImageBuildResponse`;
  - `DELETE /namespaces/:namespace/imagebuilds/:name` → `204`.

  Plan 3's `Builder` adapter calls POST once per app and PUT with a new `revision` on every publish.

- [ ] **Step 1: Write the failing tests** in `handler_test.go`, using `testutil.NewEngineHelper(t, testutil.FakeClient(t, seeds...), New())`:
  - `TestCreate_Returns201AndManagedObject`: the created object has the managed label and the request's spec.
  - `TestCreate_DuplicateNameIs409` (Review Focus 4).
  - `TestCreate_InvalidRequestIs400`: missing `outputImage`.
  - `TestList_OnlyManaged`: seed one labelled and one unlabelled ImageBuild. Only the labelled one is listed, and `total == 1`.
  - `TestGet_NotFoundIs404`.
  - `TestUpdate_BumpsRevision`: seed with revision `aaa`, generation 1, observed 1, `BuildSucceeded=True`. PUT revision `bbb`. The stored spec has `bbb`.
  - `TestUpdate_UnmanagedIs404`: an unlabelled object can't be updated through the API, consistent with lists.
  - `TestDelete_Returns204ThenGet404`.

  In `routes_test.go`, add `TestRoutes_ImageBuildRoles` (Review Focus 5). `POST`, `PUT` and `DELETE` on the namespaced imagebuild paths allow only `RoleEditor`. The `GET` paths allow `RoleViewer` and `RoleEditor`.

- [ ] **Step 2: Run the tests to verify they fail**

  Run: `go test ./internal/resources/namespaced/imagebuilds/ ./internal/middleware/policy/ -v`
  Expected: FAIL. `New` is undefined, and the route rules are missing.

- [ ] **Step 3: Implement the handler and the wiring listed under Files.**
  - The handler follows `secrets/handler.go` without drift tracking.
  - Kubernetes errors go through `apierrors.Respond`. AlreadyExists maps to 409 there already; confirm, and map it explicitly if not.
  - `GET`, `PUT` and `DELETE` on an object without the managed label respond `404`.
  - Document all six routes and the DTO schemas in `api/openapi.yaml`.

- [ ] **Step 4: Run the full suite and render the chart**

  Run: `make test && make lint && helm template helm/capp-backend --set config.resources.imagebuilds.enabled=true | grep -A3 "build.dana.io"`
  Expected: tests and lint PASS. The rendered output shows the `build.dana.io` / `imagebuilds` rules in both ClusterRoles.

- [ ] **Step 5: Commit**

```bash
git add internal/resources/namespaced/imagebuilds internal/config cmd/server/main.go config/config.yaml internal/middleware/policy helm/capp-backend/templates api/openapi.yaml
git commit -m "feat(imagebuilds): expose namespaced ImageBuild CRUD behind resources.imagebuilds"
```
