# Studio Plan 3 — Studio Core (Go API, ports and adapters) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **Progress tracking:** tick each step's checkbox as it completes, and keep the **Status** line below current. That line is where to pick back up if a session stops.

**Status:** ✅ **Plan 3 complete (2026-12-10).** Tasks 1–15 done; final whole-plan review done and its 9 Important findings (plus 4 re-graded minors) fixed in one pass, each with a test that failed first (last commit `fix(agent): package.json scripts stay the template's`). The review, the deferred minors and every ruling are in **Implementation record** at the end of this file. **Next: plan 4** (web UI, login broker incl. R5, background functions) — to be drafted and approved before implementation.

**Goal:** Build the `studio` service: a Go API that lets a logged-in capp-backend user create an app in one of their namespaces, edit it by chat with a coding model against a live preview workspace, commit every round to git, and publish it as a Capp (plus cfunc functions) built by an ImageBuild.

**Architecture:**
- A Gin API at the repo root (`cmd/studio`, `internal/...`, Go module `github.com/dana-team/studio`).
- The core (`internal/agent`, `internal/session`, `internal/api`) depends only on the port interfaces in `internal/ports`.
- Every adapter is its own package under `internal/adapters/<port>/<name>`. It registers a factory by name in `init()`; `config` selects it by `driver`. `cmd/studio/adapters.go` blank-imports the adapters. Adding a provider means adding a package and one import line, and changes no core code (spec D3).
- All interactive cluster work goes through capp-backend **with the caller's own token** (spec D2). Plan 3 holds no Kubernetes service credential.

**Tech Stack:** Go 1.27, Gin v1.12, `modernc.org/sqlite` (pure Go, no cgo), `github.com/santhosh-tekuri/jsonschema/v6`, `gopkg.in/yaml.v3`, `github.com/dana-team/capp-backend/pkg/api/...` (DTOs only), `github.com/go-git/go-git/v5` (v5.19.3, as capp-backend), `net/http` + `httptest` for every HTTP adapter and its tests.

**Spec:** `docs/specs/2026-12-07-rcs-studio-design.md` (D1–D7, D9, D10, D12; the env side of D11). Plan 1 (`…-plan-1-capp-backend.md`) defines the whoami and ImageBuild APIs; plan 2 (`…-plan-2-app-side.md`) defines the SDK, the template, the workspace agent API and the environment contract. Plan 4 builds the web UI, the login broker endpoints and the background functions (D14).

## Global Constraints

- Code lives in `/home/dvir/projects/capp/studio`. Commits go **directly to `main`** in this repo (user-authorised). Never commit to `main` in any other repo.
- **Update `docs/deployment.md` in the same commit as each component a task adds** (user requirement). §8 "Studio service configuration" is written by this plan.
- Go tests run with `go test ./cmd/... ./internal/... ./schema/...` (never `./...`: it would walk `node_modules`). `go vet` on the same patterns and `gofmt -l .` (empty) pass at the end of every task. The root `npm test` and `npm run typecheck` keep passing.
- No cgo. The binary builds with `CGO_ENABLED=0`.
- Every HTTP adapter takes a base URL and an `*http.Client`, and is tested against `httptest.Server`. No test needs a cluster, GitLab or a model.
- Secrets come from environment variables only, never from the config file: `STUDIO_MODEL_API_KEY`, `STUDIO_GITLAB_TOKEN`, `STUDIO_REGISTRY_PASSWORD`, `STUDIO_GIT_CLONE_TOKEN`. No secret appears in logs, events, error messages, process arguments or URLs.
- Names studio creates in a user namespace (app name `<app>`, which may not start with `studio-`):
  - main Capp `<app>`; ImageBuild `<app>`;
  - runtime Secret `studio-rt-<app>`;
  - workspace Capp and Secret `studio-ws-<app>` (one active session per app, so one name);
  - functions `<app>-<function>`;
  - cfunc pool `studio-node`;
  - shared credential Secrets `studio-registry` (dockerconfigjson) and `studio-git` (basic-auth).
- App id = `<cluster>/<namespace>/<app>`. GitLab project `<rootGroup>/<cluster>/<namespace>/<app>` (`rootGroup` default `rcs-apps`). Image `<registry.host>/<registry.project>/<cluster>/<namespace>/<app>:latest` (`project` default `rcs-apps`).
- Branches: `main` (published) and `studio/draft` (every round). Publish merges draft into main.
- Environment contract: plan 2's table, plus `RCS_SECRETS_ROOT` for functions (Task 13).

## Review Focus

1. **Another user's valid token on someone else's session** (events, files, messages, preview link, cancel, end) must get 404, and app routes in a namespace the caller cannot read must get capp-backend's 403/404, never Store data. Tested in Tasks 5 and 12.
2. **Hostile tool arguments from the model** (`../x`, `/etc/passwd`, `.git/config`, `node_modules/x`, `Dockerfile`, `scripts/x`, `functions/a/dist/index.js`, a NUL byte, a 2 MiB file) must come back to the model as a tool error, with the overlay and the workspace untouched. Tested in Task 11.
3. **A round that does not converge**: the model never calls `finish`, the stream drops in the middle of a tool call, checks keep failing, or the caller's token expires mid-round. The round must end `failed` with a reason event after the configured limits, with no commit, the overlay kept, and the session still usable. Tested in Tasks 9, 11 and 12.
4. **Concurrent use of one app**: a second user starting a session gets 409 naming the owner; the same user in a second tab reattaches; an expired lease can be taken over; two messages sent at once give one 202 and one 409. Tested in Tasks 3 and 12.
5. **Publishing again, and hand edits**: a second publish updates (never duplicates) the ImageBuild, Capp and functions; a function removed from `rcs-app.yaml` is deleted; the runtime data token is never regenerated; `main` changed by hand since the session started merges cleanly or gives 409 with nothing pushed. Tested in Task 14.

---

### Task 1: Go module, config, adapter registry, ports

**Files:**
- Create: `go.mod` (`module github.com/dana-team/studio`, `go 1.27`), `cmd/studio/main.go`, `cmd/studio/adapters.go`, `internal/config/config.go`, `internal/registry/registry.go`, `internal/ports/*.go` (one file per port plus `types.go`), `config/studio.example.yaml`, `Makefile` (`test-go`, `vet`, `fmt-check`, `build`).
- Modify: `.gitignore` (`/bin/`), `README.md` (layout: Go service at the root).
- Test: `internal/config/config_test.go`, `internal/registry/registry_test.go`

**Interfaces:**
- Produces `internal/ports` (all later tasks code against these):
  - `type Caller struct { Token, Username string; Groups []string }`
  - `type RepoRef struct { Cluster, Namespace, App string }`, method `ID() string` (`cluster/namespace/app`).
  - `type FileTree map[string][]byte` (POSIX relative path → content).
  - `type Changes struct { Write FileTree; Delete []string }`
  - `type Author struct { Username, Name, Email string }`
  - `type Repo struct { Ref RepoRef; CloneURL, WebURL string }`
  - `type MergeResult struct { SHA string; Conflicts []string }`
  - `GitProvider`: `EnsureRepo(ctx, RepoRef) (Repo, bool /*created*/, error)`; `ReadTree(ctx, Repo, branch string) (FileTree, string /*head*/, error)`; `Commit(ctx, Repo, branch, base string, Changes, Author, message string) (string, error)`; `Merge(ctx, Repo, from, into string, Author, message string, allowConflicts bool) (MergeResult, error)`; `CreateBranch(ctx, Repo, name, from string) error` (no-op when it exists). Errors: `ErrBranchNotFound`, `ErrBaseMoved`, `ErrMergeConflict`.
  - `AccessSync`: `Sync(ctx, Caller, RepoRef) (SyncReport, error)`; `type SyncReport struct { Added, Removed, Updated, Skipped []string; Warnings []string }`.
  - `ModelProvider`: `Stream(ctx, ChatRequest, func(Delta)) (Message, error)`, with `Message{Role, Content string; ToolCalls []ToolCall; ToolCallID string}`, `ToolCall{ID, Name, Arguments string}`, `ToolDef{Name, Description string; Parameters json.RawMessage}`, `ChatRequest{Messages []Message; Tools []ToolDef}`, `Delta{Text string; ToolIndex int; ToolID, ToolName, ArgsDelta string}`.
  - `PreviewProvider`: `Ensure(ctx, Caller, WorkspaceSpec) (Workspace, error)`; `Destroy(ctx, Caller, RepoRef) error`; `Agent(Workspace) WorkspaceAgent`. `WorkspaceSpec{Ref RepoRef; Owner Caller}`; `Workspace{Ref RepoRef; URL, Token string}`.
  - `WorkspaceAgent`: `PutTree(ctx, FileTree) error`; `PutFile(ctx, path string, data []byte) error`; `DeleteFile(ctx, path string) error`; `GetFile(ctx, path string) ([]byte, error)`; `ListFiles(ctx) ([]string, error)`; `Exec(ctx, command string) (ExecResult, error)`; `Restart(ctx) error`; `PreviewLink(ctx) (string /*absolute URL*/, error)`; `Logs(ctx, func(line string)) error`. `ExecResult{ExitCode int; Output string; TimedOut bool}`.
  - `Builder`: `Ensure(ctx, Caller, BuildSpec) error`; `Status(ctx, Caller, RepoRef) (BuildStatus, error)`. `BuildSpec{Ref RepoRef; GitURL, Revision, OutputImage, CloneSecret, PushSecret string}`; `BuildStatus{Phase, Message, LatestImage string}` (`Pending|Building|Succeeded|Failed`).
  - `Runtime`: `Apply(ctx, Caller, Deploy) (DeployResult, error)`; `Status(ctx, Caller, RepoRef) (RuntimeStatus, error)`. `Deploy{Ref RepoRef; Repo Repo; Revision string; Manifest *manifest.Manifest; Image string; PreviousFunctions []string}`; `DeployResult{Functions []string; URL string}`; `RuntimeStatus{Ready, ImageResolved bool; ResolvedDigest, Message string}`.
  - `AppAuthProvider`: `AppEnv(RepoRef) []EnvVar` (`EnvVar{Name, Value string}`).
  - `Template`: `ID() string`; `Version() string`; `Skeleton(appName string) (FileTree, error)`; `SystemPrompt() string`; `Checks() []string`; `InstallCommand() string`; `GeneratedPaths() []string` (globs); `Writable(path string) error`.
  - `CredentialProvider`: `NamespaceSecrets(ctx, cluster, namespace string) ([]SecretSpec, error)`; `Refs() CredentialRefs`. `SecretSpec{Name, Type string; Data map[string]string}`; `CredentialRefs{Registry, Git string}`.
  - `Store` (Task 3 defines its methods in the same package).
- Produces `internal/registry`: `func Register[T any](port, name string, f func(Deps, yaml.Node) (T, error))`, `func Build[T any](port, name string, d Deps, opts yaml.Node) (T, error)` (unknown name → error listing the registered names), and `type Deps struct { Config *config.Config; Backend *cappbackend.Client; Log *slog.Logger; Git ports.GitProvider }` (fields filled as wiring proceeds; Task 4 adds `Backend`).
- Produces `internal/config`: `Load(path string, env func(string) string) (*Config, error)`. Each port section is `{driver: <name>, options: <yaml>}`. Top-level fields: `listen` (default `:8080`), `publicURL` (required), `cappBackend.url` (required), `cappBackend.timeout` (default 30s), `clusters[] {name, appHostname, workspaceHostname}` (templates with `{app}` and `{namespace}`), `registry {host, project}`, `cfunc {pool: studio-node, flavor: node}`, `nfs {server, exportPath, capacity}` (platform facts shared by prerequisites and the runtime), `agent {maxSteps: 60, maxCheckAttempts: 3, historyRounds: 10}`, and the port sections `store, model, git, accessSync, credentials, template, preview, builder, runtime, appAuth`.

- [x] **Step 1: Write the failing tests**
  - `TestLoad_Defaults`: a minimal file gives `Listen == ":8080"`, `Agent.MaxSteps == 60`, `Agent.MaxCheckAttempts == 3`.
  - `TestLoad_RequiresPublicURLAndBackend`: each missing → error naming the key.
  - `TestLoad_HostnameTemplatesNeedPlaceholders`: an `appHostname` without `{app}` → error.
  - `TestLoad_RejectsSecretsInFile`: a key named `apiKey`, `token` or `password` anywhere under a port's `options` → error "secrets come from environment variables".
  - `TestRegistry_BuildUnknownListsKnown`: register `fake` under port `model`; `Build("model","nope")` → error containing `fake`.
  - `TestRegistry_PassesOptions`: the factory receives the `options` node and decodes it.
- [x] **Step 2:** Run `go test ./internal/config/ ./internal/registry/` → FAIL (packages missing).
- [x] **Step 3:** Implement `config`, `registry`, the `ports` types above, `cmd/studio/main.go` (flags `--config`; loads config, builds the slog JSON logger, exits non-zero on a config error; wiring grows in later tasks) and `config/studio.example.yaml` (every key, commented).
- [x] **Step 4:** Run the tests, `go vet`, `gofmt -l .` → PASS, clean.
- [x] **Step 5:** Commit `feat(core): Go module, config, adapter registry and ports`.

---

### Task 2: Manifest validation in Go, shared fixtures with the SDK

**Files:**
- Create: `schema/schema.go` (`package schema`, `//go:embed rcs-app.schema.json`, `var JSON []byte`), `internal/manifest/manifest.go`, `schema/testdata/valid/*.yaml`, `schema/testdata/invalid/*.yaml` (each invalid file starts with a comment line `# expect: <substring of the error>`).
- Modify: `sdk/test/manifest.test.ts`: add a test that loads every fixture and checks the same verdicts.
- Test: `internal/manifest/manifest_test.go`

**Interfaces:**
- Produces `internal/manifest`:
  - `type Manifest struct` mirroring the schema: `APIVersion, Kind string`, `Metadata{Name}`, `Spec{Template{Name, Version}; Service{Port int; Size string; Env []EnvVar}; Functions []Function; Entities []Entity; Auth{Enabled *bool; AllowedUsers, AllowedGroups []string}}`, `Function{Name string; Triggers []Trigger}`, `Trigger{Type, Method, Path, Schedule string}`, `Entity{Name string; Fields map[string]Field}`, `Field{Type string; Required bool; Enum []string}`.
  - `func Parse(data []byte) (*Manifest, error)`: YAML → JSON → schema validation (`jsonschema/v6`, draft 2020-12) → the code checks the SDK makes (reserved fields `id`, `createdAt`, `updatedAt`; every `Object.prototype` name — hard-code the list `constructor, hasOwnProperty, isPrototypeOf, propertyIsEnumerable, toLocaleString, toString, valueOf, __proto__, __defineGetter__, __defineSetter__, __lookupGetter__, __lookupSetter__`; duplicate entity names; duplicate function names). Returns `*ValidationError{Issues []string}`.
  - `func AddEntity(src []byte, e Entity) ([]byte, error)` and `func AddFunction(src []byte, f Function) ([]byte, error)`: edit the YAML node tree (comments kept), then `Parse` the result; any issue → error, source unchanged.

- [x] **Step 1: Write the fixtures and the failing tests.**
  - Fixtures: `valid/template.yaml` (the template's `rcs-app.yaml`), `valid/full.yaml` (service, two functions, http + cron, auth lists); `invalid/` one each for: unknown top-level key, wrong apiVersion, bad app name `Bad_Name`, reserved field `id`, prototype field `constructor`, duplicate entity, duplicate function, http trigger without `path`, field type `date`.
  - `TestParse_Fixtures`: every `valid/` parses; every `invalid/` fails with an issue containing its `# expect:` text.
  - `TestAddEntity_KeepsCommentsAndValidates`: adding `Ticket{title: string required}` to the template keeps the header comment; adding an entity named `Note` again → error, and the returned bytes are nil.
  - `TestAddFunction_Validates`: a cron function is added; a function with zero triggers → error.
  - SDK: `"agrees with the shared fixtures"` iterates `../../schema/testdata`.
- [x] **Step 2:** Run `go test ./internal/manifest/ ./schema/` and `npm test -w sdk` → Go FAIL (package missing); SDK may already pass — if it fails on a fixture, the SDK and Go disagree: stop and fix the fixture or the side that is wrong.
- [x] **Step 3:** Implement `schema/schema.go` and `internal/manifest`.
- [x] **Step 4:** Run both suites → PASS.
- [x] **Step 5:** Commit `feat(core): rcs-app.yaml validation in Go, fixtures shared with the SDK`.

---

### Task 3: Store (SQLite)

**Files:**
- Create: `internal/ports/store.go`, `internal/adapters/store/sqlite/sqlite.go`, `…/migrations.go`
- Test: `internal/adapters/store/sqlite/sqlite_test.go`

**Interfaces:**
- Produces in `ports`:
  - Records: `App{ID, Cluster, Namespace, Name, CloneURL, WebURL, Template, TemplateVersion, CreatedBy string; CreatedAt time.Time; Functions []string}`; `Session{ID, AppID, Owner, Status, WorkspaceURL, WorkspaceToken, DraftHead string; CreatedAt, LastSeen time.Time}` (`Status`: `starting|active|ended|failed`); `Lock{AppID, SessionID, Owner string; ExpiresAt time.Time}`; `Round{SessionID string; N int; Request, Status, Summary, CommitSHA, Reason string; StartedAt time.Time; EndedAt *time.Time}` (`running|committed|failed|cancelled`); `Event{SessionID string; Seq int64; Type string; Data json.RawMessage; At time.Time}`; `Publish{ID, AppID, Kind, CommitSHA, Phase, Message, StartedBy string; StartedAt, UpdatedAt time.Time}` (`Kind`: `publish|sync`; `Phase`: `building|deploying|live|failed`).
  - `Store` methods: `CreateApp`, `GetApp(id)`, `ListApps(cluster, ns)`, `SetAppFunctions(id, []string)`; `CreateSession`, `GetSession(id)`, `UpdateSession(Session)`, `ActiveSessionFor(appID)`; `AcquireLock(appID, sessionID, owner string, ttl time.Duration, now time.Time) (Lock, bool, error)` (true when acquired or already held by this session; false returns the current holder); `ReleaseLock(appID, sessionID)`; `StartRound(sessionID, request) (Round, error)` (fails with `ErrRoundRunning` if one is `running`); `FinishRound(Round)`; `ListRounds(sessionID)`; `AppendEvent(sessionID, type string, data any) (Event, error)` (seq increases by 1 per session); `EventsAfter(sessionID string, seq int64) ([]Event, error)`; `PutOverlay(sessionID, path string, data []byte)`, `DeleteOverlay(sessionID, path)` (records a deletion), `Overlay(sessionID) (ports.Changes, error)`, `ClearOverlay(sessionID)`; `CreatePublish`, `UpdatePublish`, `GetPublish(id)`, `ListPublishes(appID)`. Errors `ErrNotFound`, `ErrExists`, `ErrRoundRunning`.
- Options: `path` (required), `journalMode` (`wal` default; `delete` for NFS).

- [x] **Step 1: Write the failing tests** (each on a temp file):
  - `TestLock_SecondSessionDenied` / `TestLock_SameSessionRenews` / `TestLock_ExpiredTakenOver` (Review Focus 4): with an injected `now`.
  - `TestLock_Concurrent`: 20 goroutines acquire for different sessions at once → exactly one true.
  - `TestStartRound_OneAtATime` (Review Focus 4).
  - `TestEvents_SeqAndAfter`: three appends → seq 1,2,3; `EventsAfter(…,1)` returns 2 and 3.
  - `TestOverlay_WriteDeleteClear`: write a, write b, delete b, delete c → `Changes{Write:{a}, Delete:[b,c]}`; clear → empty.
  - `TestApp_DuplicateIsErrExists`, `TestReopen_KeepsData` (migrations run twice without error).
- [x] **Step 2:** Run `go test ./internal/adapters/store/sqlite/` → FAIL.
- [x] **Step 3:** Implement with `modernc.org/sqlite`, `busy_timeout=10000`, one `*sql.DB` with `SetMaxOpenConns(1)` (single writer; the service runs one replica, spec D12). Register as `store`/`sqlite`.
- [x] **Step 4:** Run → PASS. Add the Store section to `docs/deployment.md` §8 (PVC, `journalMode`, single replica, backup = copy the file while studio is stopped).
- [x] **Step 5:** Commit `feat(core): SQLite store for apps, sessions, locks, rounds, events and publishes`.

---

### Task 4: capp-backend client

**Files:**
- Create: `internal/cappbackend/client.go`, `…/imagebuilds.go` (local copy of plan 1's ImageBuild DTOs, with a comment to switch to `pkg/api/imagebuilds` once it lands), `…/errors.go`
- Modify: `go.mod` (`go get github.com/dana-team/capp-backend@main`; import only `pkg/api/...`)
- Test: `internal/cappbackend/client_test.go`

**Interfaces:**
- Produces `cappbackend`:
  - `New(baseURL string, hc *http.Client) *Client`. Every method takes `ctx` and `ports.Caller` first and sends `Authorization: Bearer <caller.Token>`.
  - `WhoAmI(ctx, token string) (auth.WhoAmIResponse, error)`.
  - `GetNamespace(ctx, c, cluster, ns) (namespaces.NamespaceItem, error)`; `ListNamespaces(ctx, c, cluster)`.
  - Capps: `GetCapp`, `CreateCapp(capps.CappRequest)`, `UpdateCapp(name, capps.CappRequest)`, `DeleteCapp`.
  - Secrets: `GetSecret`, `CreateSecret(secrets.SecretRequest)`, `DeleteSecret`, `SecretNames(ctx, c, cluster, ns) ([]string, error)`.
  - cfunc: `GetPool`, `CreatePool(cfunc.PoolRequest)`, `GetFunction`, `CreateFunction`, `UpdateFunction`, `DeleteFunction`.
  - ImageBuilds: `GetImageBuild`, `CreateImageBuild(ImageBuildRequest)`, `UpdateImageBuild(name, ImageBuildUpdateRequest)`.
  - `type Error struct { Status int; Code, Message string }` parsed from capp-backend's error body; helpers `IsNotFound(err)`, `IsConflict(err)`, `IsUnauthorized(err)`, `IsForbidden(err)`.

- [x] **Step 1: Write the failing tests** against an `httptest.Server` that records requests:
  - `TestClient_ForwardsCallerToken`: the server sees `Bearer t-alice` and the exact path `/api/v1/clusters/c1/namespaces/ns1/capps/app`.
  - `TestClient_ErrorMapping`: 404/409/401/403 bodies → `IsNotFound` … true, and `Error()` includes capp-backend's message, never the token.
  - `TestClient_EscapesPathSegments`: a name with `/` is escaped, not a new path segment.
  - `TestWhoAmI_501IsUnsupported`: passthrough mode → error `ErrIdentityUnsupported` ("capp-backend runs in passthrough mode; studio needs openshift or ldap").
- [x] **Step 2:** Run `go test ./internal/cappbackend/` → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run → PASS.
- [x] **Step 5:** Commit `feat(core): capp-backend client acting as the caller`.

---

### Task 5: HTTP server, identity and namespace access

**Files:**
- Create: `internal/api/server.go`, `…/auth.go`, `…/errors.go`
- Modify: `cmd/studio/main.go` (serve)
- Test: `internal/api/auth_test.go`

**Interfaces:**
- Consumes: `cappbackend.Client.WhoAmI`, `GetNamespace`.
- Produces:
  - `func NewServer(d Deps) *gin.Engine` with `GET /healthz` (200), `GET /readyz` (Store ping), `GET /api/v1/me` → `{username, groups}`.
  - Middleware `Identity()`: `Authorization: Bearer` required (401 otherwise); calls whoami, cached 60 s by SHA-256 of the token (at most 10 000 entries); puts `ports.Caller` on the context (`CallerFrom(c *gin.Context) ports.Caller`).
  - `GET /api/v1/clusters` → the configured cluster names; `GET /api/v1/clusters/:cluster/namespaces` → capp-backend's list as the caller (the UI picks a namespace here, spec D10, without calling capp-backend across origins).
  - Middleware `NamespaceAccess()` for `/api/v1/clusters/:cluster/namespaces/:namespace/*`: the cluster must be in config (404), then `GetNamespace` as the caller, cached 30 s per (token hash, cluster, ns); capp-backend's 401/403/404 are passed through with its message.
  - Error body everywhere: `{"error": {"code": "...", "message": "..."}}`.

- [x] **Step 1: Write the failing tests** (fake capp-backend):
  - `TestIdentity_NoToken401`, `TestIdentity_WhoAmI401Is401`, `TestIdentity_CachesByToken` (two requests, one whoami call), `TestIdentity_PassthroughIs503WithReason`.
  - `TestNamespaceAccess_ForbiddenPassesThrough` (Review Focus 1): capp-backend says 403 → studio says 403 and the handler never runs.
  - `TestNamespaceAccess_UnknownCluster404`.
  - `TestNamespaces_ListedAsCaller`.
- [x] **Step 2:** Run `go test ./internal/api/` → FAIL.
- [x] **Step 3:** Implement; `main.go` starts the server with graceful shutdown on SIGTERM (30 s).
- [x] **Step 4:** Run → PASS.
- [x] **Step 5:** Commit `feat(core): API server with capp-backend identity and namespace access`.

---

### Task 6: GitLab GitProvider and AccessSync

**Files:**
- Create: `internal/adapters/git/gitlab/api.go` (REST), `…/repo.go` (go-git), `…/merge.go` (three-way merge on go-git objects), `…/gitlab.go` (factory), `internal/adapters/accesssync/namespacegitlab/sync.go`
- Test: `internal/adapters/git/gitlab/api_test.go`, `…/repo_test.go`, `internal/adapters/accesssync/namespacegitlab/sync_test.go`

**Interfaces:**
- Produces: `gitlab.New(Options, token string, hc *http.Client) *Provider` implementing `ports.GitProvider`, plus (used by AccessSync, not a port) `GroupMembers(ctx, groupPath) ([]Member, error)`, `SetMember(ctx, groupPath, username string, level int) error`, `RemoveMember(…)`, `UserID(ctx, username) (int, bool, error)`, `ShareGroup(ctx, groupPath, withGroupPath string, level int) error`. Options: `url`, `rootGroup` (default `rcs-apps`), `keepMembers []string`, `groupSharePrefix` (default empty = group bindings are skipped with a warning).
- Register `git`/`gitlab` and `accessSync`/`namespace-gitlab`.
- Author email: `<gitlab user id>-<username>@users.noreply.<gitlab host>` (GitLab's private commit email). Committer: `RCS Studio <studio@users.noreply.<host>>`.

- [x] **Step 1: Write the failing tests.**
  - API (fake GitLab): `TestEnsureRepo_CreatesNestedGroupsAndProject` (creates `rcs-apps/c1/ns1` level by level with `parent_id`, then project `app`, `created == true`); `TestEnsureRepo_ExistingIsIdempotent` (`created == false`, no POST).
  - Repo (a real bare repo in a temp dir, created with go-git, used through a `file://` URL): `TestCommit_AuthorAndBase` (author = the user, committer = studio; `ErrBaseMoved` when `base` is stale); `TestReadTree_MissingBranch` → `ErrBranchNotFound`; `TestMerge_FastForward` (draft only ahead of main → main moves to draft's commit, no merge commit); `TestMerge_ThreeWayClean` (main changed `a.txt`, draft changed `b.txt` → merge commit with two parents, both changes present; a file deleted on one side and untouched on the other is deleted; a file changed identically on both sides is kept); `TestMerge_ConflictAllowed` (both sides changed `a.txt` differently → the committed `a.txt` is `<<<<<<< studio/draft\n<draft version>=======\n<main version>>>>>>>> main\n`, `Conflicts == ["a.txt"]`; changed on one side and deleted on the other is a conflict too, with the surviving version between the markers); `TestMerge_BinaryConflictTakesInto` (a file containing a NUL byte is never wrapped in markers: the `into` version is kept and it is listed in `Conflicts`); `TestMerge_ConflictNotAllowed` (`ErrMergeConflict`, nothing pushed — the target branch head is unchanged); `TestCreateBranch_FromMainAndIdempotent`.
  - Token safety: `TestRepoOps_TokenNeverInErrors`: a push rejected by the server with token `SECRET-123` → the returned error text does not contain it.
  - AccessSync (fake capp-backend + fake GitLab): `TestSync_KubernetesModeUsers` (namespace `users: [alice, bob]`, group has `alice, carol, studio-bot` with `keepMembers: [studio-bot]` → add bob Developer, remove carol, keep studio-bot); `TestSync_PolicyBindings` (editor → Developer 30, viewer → Reporter 20, group binding skipped with a warning when no prefix); `TestSync_UnknownGitLabUserSkipped`; `TestSync_MembershipUnavailableIsWarning` (`users` nil → no changes, a warning, no error).
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3: Implement.**
  - Repo operations clone into memory (`memory.NewStorage()`, no worktree; the repos are small) with `http.BasicAuth{Username: "oauth2", Password: token}`, build trees and commits with go-git's object API, and push. Errors are wrapped with the token and its base64 form replaced by `***`.
  - `Merge(from, into)`: if `into`'s head is an ancestor of `from`'s (`Commit.IsAncestor`), fast-forward `into`. If `from` is already contained in `into`, do nothing. Otherwise do a three-way merge: base = `Commit.MergeBase` (the first one when there are several); for each path in base ∪ from ∪ into compare the blob hashes:
    - unchanged on one side → take the other side (including deletion);
    - the same on both sides → keep;
    - different on both sides → conflict: text files get whole-file markers as in the test above; binary files (any NUL byte) keep `into`'s version.
  - Then write one merge commit with parents `[into, from]`. With conflicts and `allowConflicts == false` → `ErrMergeConflict`, nothing pushed.
  - go-git's own `Repository.Merge` supports only fast-forward (`ErrUnsupportedMergeStrategy` otherwise, v5.19.3), hence this function. Conflicts are per file, not per line: two edits to different lines of one file conflict where the git CLI would merge them. Conflicts go to the agent anyway (Task 12), so this is accepted for the POC; line-level merging can be added inside `merge.go` later.
- [x] **Step 4:** Run → PASS. Add GitLab to `docs/deployment.md` §8 (token scope `api` on the root group, `keepMembers`, `groupSharePrefix`) and note that the cfunc git base URL must cover `<gitlab>/<rootGroup>`.
- [x] **Step 5:** Commit `feat(core): GitLab repos via go-git, and namespace → GitLab access sync`.

---

### Task 7: Template adapter `ts-react-hono` and template packing

**Files:**
- Create: `internal/adapters/template/tsreacthono/template.go`, `…/prompt.go`, `scripts/pack-template.mjs`, `internal/adapters/template/tsreacthono/testdata/skeleton/` (a trimmed copy: `rcs-app.yaml`, `Dockerfile`, `package.json`, `package-lock.json`, `AGENTS.md`, `server/app.ts`)
- Test: `internal/adapters/template/tsreacthono/template_test.go`, `templates/ts-react-hono/test/pack-template.test.ts`

**Interfaces:**
- Produces: `template`/`ts-react-hono` with options `dir` (the packed template; default `/opt/studio/templates/ts-react-hono`), `npmRegistry`, `baseImage` (both required).
  - `ID() == "ts-react-hono"`, `Version()` = `spec.template.version` from the packed `rcs-app.yaml`.
  - `Skeleton(app)`: every file under `dir` except `node_modules/`, `dist/`, `.data/`; sets `metadata.name: <app>` in `rcs-app.yaml` (YAML node edit); rewrites the Dockerfile lines `ARG BASE_IMAGE=…` → `ARG BASE_IMAGE=<baseImage>` and `ARG NPM_REGISTRY` → `ARG NPM_REGISTRY=<npmRegistry>` (error if either line is missing); adds `.npmrc` with `registry=<npmRegistry>`. Refuses a `dir` without `package-lock.json` ("template is not packed; run scripts/pack-template.mjs").
  - `Checks() == ["typecheck","test","build"]`, `InstallCommand() == "install"`.
  - `GeneratedPaths() == ["package-lock.json","functions/*/dist/index.js","functions/*/dist/package.json"]`.
  - `Writable(p)`: error for `scripts/**`, `Dockerfile`, `tsconfig.json`, `web/vite.config.ts`, `server/main.ts`, `server/production.ts`, `server/dev.ts`, `.npmrc`, `package-lock.json`, `functions/*/dist/**` (AGENTS.md rule 1, plus files only the build writes).
  - `SystemPrompt()`: `AGENTS.md` from `dir`, then the tool rules: work only through tools; call `run_check` before `finish`; `finish` with a one-paragraph summary.
- `scripts/pack-template.mjs --sdk-version <v> --registry <url> --out <dir>`: copies `templates/ts-react-hono` (without `node_modules`, `dist`, `.data`), sets `"@rcs/sdk": "<v>"`, runs `npm install --package-lock-only --ignore-scripts --registry <url>` in `<dir>`. This is the plan-2 obligation (pin the SDK and generate the lockfile), done once per studio image instead of per app.

- [x] **Step 1: Write the failing tests.**
  - Go: `TestSkeleton_RendersNameRegistryAndImage`; `TestSkeleton_UnpackedDirRefused`; `TestSkeleton_DockerfileWithoutArgLineRefused`; `TestWritable` (table: each protected path → error; `web/src/App.tsx`, `functions/x/index.ts`, `rcs-app.yaml` → nil).
  - Node: `"pack-template copies the template and pins the SDK"`: run the script with `--skip-lock` (a flag that skips only the `npm install` step); the output has no `node_modules`/`dist`, and `package.json` says `"@rcs/sdk": "0.2.0"`. The lockfile step needs a registry with `@rcs/sdk` published, so it is verified in Task 15's image build.
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run → PASS. Update `docs/deployment.md` §4.1 (the version rule now happens in the studio image build) and §8 (`npmRegistry`, `baseImage`).
- [x] **Step 5:** Commit `feat(core): ts-react-hono template adapter and template packing`.

---

### Task 8: Shared credentials and namespace prerequisites

**Files:**
- Create: `internal/adapters/credentials/shared/shared.go`, `internal/prereq/prereq.go`, `internal/api/prereq.go`
- Test: `internal/adapters/credentials/shared/shared_test.go`, `internal/prereq/prereq_test.go`

**Interfaces:**
- Produces `credentials`/`shared` (options `registry.host`, `registry.username`, `git.username`; secrets from `STUDIO_REGISTRY_PASSWORD`, `STUDIO_GIT_CLONE_TOKEN`): `NamespaceSecrets` → `studio-registry` (`kubernetes.io/dockerconfigjson`, `.dockerconfigjson` for the registry host) and `studio-git` (`kubernetes.io/basic-auth`, `username`/`password`). `Refs() == {Registry: "studio-registry", Git: "studio-git"}`.
- Produces `prereq.Check(ctx, Caller, cluster, ns) ([]Item, error)` and `prereq.Fix(ctx, Caller, cluster, ns) ([]Item, error)`. `Item{ID, Status, Message string; Fixable bool}`; `Status` `ok|missing|info`. Items: `registry-secret`, `git-secret` (by name via `SecretNames`), `cfunc-pool` (`cfunc.pool`, created with flavor `cfunc.flavor`, `poolSize: 1`), `nfs` (`info`: whether top-level `nfs` is configured; never created), `quota` (`info`: the namespace quota and usage from `GetNamespace`). `Fix` creates only missing fixable items, as the caller; an existing Secret is never overwritten.
- Routes: `GET /api/v1/clusters/:cluster/namespaces/:namespace/prerequisites`, `POST …/prerequisites/fix`.

- [x] **Step 1: Write the failing tests:** `TestShared_DockerConfigJSON` (decodes to the host with base64 `user:pass`); `TestCheck_ReportsMissing`; `TestFix_CreatesOnlyMissing` (an existing `studio-git` is not touched; the pool request has `flavor: node`, `poolSize: 1`); `TestFix_ForbiddenIsReturned` (capp-backend 403 on secret create → that item `missing` with capp-backend's message, the others still attempted).
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run → PASS. Update `docs/deployment.md` §6 (the names and types above) and §7 (the override setting: `credentials.driver`).
- [x] **Step 5:** Commit `feat(core): shared credential provider and namespace prerequisites`.

---

### Task 9: OpenAI-compatible ModelProvider

**Files:**
- Create: `internal/adapters/model/openai/openai.go`, `internal/agent/stream.go` (partial `write_file` decoding)
- Test: `internal/adapters/model/openai/openai_test.go`, `internal/agent/stream_test.go`

**Interfaces:**
- Produces `model`/`openai`, options `baseURL`, `model` (required), `maxTokens` (default 8192), `temperature` (default 0.2), `timeout` (default 10m); key from `STUDIO_MODEL_API_KEY` (optional: some gateways need none).
  - `Stream` posts `{model, messages, tools, tool_choice:"auto", stream:true, max_tokens, temperature}` to `<baseURL>/chat/completions`, reads SSE `data:` lines until `[DONE]`, calls the callback per delta, and returns the assembled message (tool-call arguments concatenated per index).
  - Retries 429/5xx up to 3 times (1 s, 2 s, 4 s) **only before the first streamed byte**. A stream that ends without `[DONE]` or a `finish_reason` → `ErrStreamInterrupted`.
- Produces `agent.FileStreamer`: `Feed(argsDelta string) (path string, textDelta string)`. It finds `"path":"…"` and then decodes the `"content":"…` JSON string incrementally (escapes, `\uXXXX` including surrogate pairs split across chunks), so the UI sees the file as it is written (spec D7).

- [x] **Step 1: Write the failing tests:** `TestStream_TextAndToolCalls` (a recorded two-tool-call stream assembles both calls with full arguments); `TestStream_SendsToolsAndAuth`; `TestStream_RetriesBeforeFirstByte` (500, 500, then OK → success, 3 requests); `TestStream_NoRetryAfterFirstByte` + `TestStream_CutMidToolCall` → `ErrStreamInterrupted` (Review Focus 3); `TestFileStreamer` (table: content split at every byte boundary of `"a\"b\\né😀"` reassembles exactly; `content` before `path` still yields the path once known).
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run → PASS. Add the model section to `docs/deployment.md` §8 (endpoint, key env var, that the model must support tool calls with streaming).
- [x] **Step 5:** Commit `feat(core): OpenAI-compatible streaming model provider`.

---

### Task 10: Workspace PreviewProvider (workspace Capp + agent client)

**Files:**
- Create: `internal/adapters/preview/workspacecapp/provider.go`, `…/agentclient.go`
- Modify: `workspace/Dockerfile`: the agent gets its own `node_modules` (`/opt/agent/node_modules` copied, not a symlink to `/opt/template/node_modules`), because studio now runs `install` in the app (plan 2 deferred minor, now live).
- Test: `internal/adapters/preview/workspacecapp/provider_test.go`, `…/agentclient_test.go`

**Interfaces:**
- Produces `preview`/`workspace-capp`, options `image` (required), `size` (default `medium`), `readyTimeout` (default 3m).
  - `Ensure`: (1) Secret `studio-ws-<app>` with `WORKSPACE_TOKEN` and `RCS_DATA_TOKEN` (32 random bytes, base64url), created if missing, read if present; (2) Capp `studio-ws-<app>` created if missing (never updated while it exists): image, `containerPort: 8080`, `scaleSpec {minReplicas: 1, maxReplicas: 1}`, size, `routeSpec {hostname: <workspaceHostname>, tlsEnabled: true}`, env `WORKSPACE_TOKEN` and `RCS_DATA_TOKEN` via `valueFrom.secretKeyRef`, `RCS_APP_ID`, `RCS_AUTH_MODE=preview`, `RCS_PREVIEW_USER`, `RCS_PREVIEW_GROUPS` (comma-joined); (3) polls `GET https://<host>/_ws/files` with the token every 2 s until 200 or `readyTimeout` (`ErrWorkspaceNotReady`, with the Capp's `Ready` condition message).
  - `Destroy`: deletes the Capp and the Secret; 404s are fine.
  - Agent client: plan 2's `/_ws/*` API. `PutTree` sends a gzip tar of the `FileTree` (regular files only, mode 0644, sorted paths). `PreviewLink` returns `https://<host>` + the agent's path. `Logs` reads the SSE stream. Every request has the bearer token and a 30 s timeout, except `Exec` (6 min) and `Logs` (none).
- Quota or admission errors from capp-backend come back unchanged (status and message), so the UI can show them.

- [x] **Step 1: Write the failing tests:** `TestEnsure_CreatesSecretThenCapp` (the recorded Capp request has the env above, min = max = 1, TLS hostname; the token is not in plain `value`); `TestEnsure_ReusesExisting` (no POSTs, the token is read back); `TestEnsure_QuotaErrorPassesThrough`; `TestEnsure_TimesOutNotReady`; agent client against a fake agent: `TestPutTree_ValidGzipTar`, `TestExec_ReturnsResult`, `TestPreviewLink_Absolute`, `TestLogs_Lines`.
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3:** Implement. Rebuild the workspace image and check in a container that `POST /_ws/exec {"command":"install"}` in a packed template keeps `/opt/agent/node_modules/tar` and `http-proxy-3`.
- [x] **Step 4:** Run → PASS. Add the workspace settings to `docs/deployment.md` §8 (image, size, `workspaceHostname` DNS and TLS, quota per active session).
- [x] **Step 5:** Commit `feat(core): workspace Capp preview provider and agent client`.

---

### Task 11: Agent loop and tools

**Files:**
- Create: `internal/agent/agent.go`, `…/tools.go`, `…/paths.go`, `…/prompt.go`
- Test: `internal/agent/agent_test.go`, `…/tools_test.go`, `…/paths_test.go`

**Interfaces:**
- Consumes: `ports.ModelProvider`, `ports.WorkspaceAgent`, `ports.Template`, `manifest.Parse/AddEntity/AddFunction`, `FileStreamer`.
- Produces:
  - `type Files interface { Tree() FileTree; Write(path string, data []byte) error; Delete(path string) error }` (the session's draft tree plus its overlay; Task 12 implements it over the Store).
  - `type Emit func(eventType string, data any, persist bool)`.
  - `type Round struct { Request string; History []ports.Message }`.
  - `func Run(ctx context.Context, d Deps, r Round, files Files, emit Emit) (Result, error)`; `Result{Summary string; Changed bool}`. Error kinds: `ErrStepLimit`, `ErrChecksFailed` (with the last outputs), `ErrModel` (wraps the provider error).
  - `func CleanPath(p string) (string, error)`: rejects empty, absolute, `\`, control characters, `..` segments, any `.git` or `node_modules` segment, top-level `dist/`, `.data/`, longer than 512 bytes; strips a leading `./`.
  - Tools (JSON Schemas in `tools.go`): `list_files {}`; `read_file {path}` (max 256 KiB returned, larger → truncated with a note); `write_file {path, content}` (max 1 MiB; `CleanPath` then `Template.Writable`; writes `Files` then `WorkspaceAgent.PutFile`); `delete_file {path}`; `run_check {check}` (`check` ∈ `Template.Checks()`, output tail 16 KiB to the model); `add_entity {name, fields}`; `add_function {name, triggers}` (both edit `rcs-app.yaml` through `manifest.Add*`, then write it like `write_file`); `finish {summary}`.
  - Loop: system prompt = `Template.SystemPrompt()` + the file list + `rcs-app.yaml`; then `History` (earlier rounds as user request / assistant summary pairs, last `historyRounds`); then the request. Each model turn's tool calls run in order; each result goes back as a `tool` message; a bad call returns `{"error": "..."}` to the model, never aborts the round. On `finish`: if `package.json` changed this round, run `InstallCommand()` first; run every check in order, stopping at the first failure; parse `rcs-app.yaml`. All pass → read every `GeneratedPaths()` match from the workspace into `Files` and return. Otherwise the failures are the `finish` result and the loop continues, up to `maxCheckAttempts` finishes. More than `maxSteps` tool calls → `ErrStepLimit`. A model turn with no tool calls gets one reminder ("use tools; call finish when done"); a second → `ErrStepLimit`.
  - Events: `model.text` (transient), `tool.call {id, name, path?}`, `file.streaming {path, delta}` (transient), `file.written {path, bytes}`, `file.deleted {path}`, `check.started {name}`, `check.finished {name, exitCode, timedOut, outputTail}`, `tool.error {name, message}`.

- [x] **Step 1: Write the failing tests** with a scripted fake model (a queue of responses) and a fake workspace agent:
  - `TestCleanPath` (table; Review Focus 2): `../x`, `a/../../x`, `/etc/passwd`, `a\b`, `.git/config`, `x/.git/y`, `node_modules/x`, `dist/x`, `a\x00b` → error; `./web/a.tsx` → `web/a.tsx`.
  - `TestWriteFile_HostileArgsRejected` (Review Focus 2): each bad path, `Dockerfile`, `scripts/x`, `functions/a/dist/index.js`, and a 2 MiB content → the next model message contains a tool error; `Files` and the fake agent saw no write.
  - `TestRun_HappyPath`: write, run_check, finish → checks run in order, generated paths read back, `Result.Changed`.
  - `TestRun_InstallWhenPackageJSONChanged`.
  - `TestRun_ChecksFailThenFix`: first finish fails typecheck, model writes a fix, second finish passes.
  - `TestRun_ChecksNeverPass` → `ErrChecksFailed` after 3 finishes (Review Focus 3).
  - `TestRun_NeverFinishes` → `ErrStepLimit` (Review Focus 3).
  - `TestRun_StreamInterrupted` → `ErrModel` wrapping `ErrStreamInterrupted`, `Files` keeps the writes made before.
  - `TestRun_InvalidManifestBlocksFinish`.
  - `TestAddEntity_InvalidLeavesManifest`.
- [x] **Step 2:** Run `go test ./internal/agent/` → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run → PASS. Add the `agent` settings to `docs/deployment.md` §8.
- [x] **Step 5:** Commit `feat(core): agent loop with template tools and bounded checks`.

---

### Task 12: Sessions, rounds, event stream and the app/session API

**Files:**
- Create: `internal/session/service.go`, `…/files.go` (`agent.Files` over git tree + Store overlay), `…/events.go` (fan-out bus), `internal/api/apps.go`, `internal/api/sessions.go`
- Modify: `cmd/studio/main.go` (wire every port through the registry)
- Test: `internal/session/service_test.go`, `internal/api/sessions_test.go`

**Interfaces:**
- Produces `session.Service` (all methods take `ctx, ports.Caller` first):
  - `CreateApp(cluster, ns, name string) (ports.App, error)`: name must match the manifest pattern, must not start with `studio-`, and the rendered `appHostname` and `workspaceHostname` must have every DNS label ≤ 63 (400 otherwise); 409 if the Store has it. `EnsureRepo`; if created, or `main` is missing, commit `Template.Skeleton(name)` to `main` as the caller, then `CreateBranch(studio/draft, from: main)`; if the repo already had a `main` with an `rcs-app.yaml`, adopt it as is. Then `AccessSync.Sync` (a failure or warnings become part of the response, never fail creation). Then `Store.CreateApp`.
  - `StartSession(appID) (ports.Session, bool /*reattached*/, error)`: the caller's own active session for the app is returned with `true`. Otherwise `AcquireLock` (TTL 2 min) → 409 `{owner, expiresAt}` when held; `Merge(main → studio/draft, allowConflicts: true)`; `PreviewProvider.Ensure`; `PutTree(draft tree + overlay)`; status `active`. With merge conflicts: event `session.conflict {files}` and an automatic first round with the request "Resolve the git merge conflict markers in: <files>".
  - `SendMessage(sessionID, text) (int /*round*/, error)`: owner only (else `ErrNotFound`); `StartRound` (409 when one is running); runs the round in a goroutine with a context that keeps the caller's token, is cancelled by `Cancel`, and is not tied to the HTTP request. Before running: `Ensure` the workspace and re-upload the tree if `ListFiles` lacks `rcs-app.yaml` (crash rebuild, spec D6). After `agent.Run` succeeds with changes: `Commit(studio/draft, base: session.DraftHead, overlay)` with message `studio: <first line of the request, ≤ 72 chars>` + blank line + request + summary; push; `ClearOverlay`; update `DraftHead`; event `round.committed {round, sha}`. Any failure: event `round.failed {round, reason}` (`reason` ∈ `step_limit, checks_failed, model_error, auth_expired, draft_moved, workspace_error, cancelled`), the overlay is kept. A capp-backend 401 anywhere in the round → `auth_expired`.
  - `Cancel`, `Heartbeat` (renews the lock and `LastSeen`), `EndSession` (cancels a running round, `Destroy`s the workspace, releases the lock, status `ended`), `PreviewLink` (a fresh one-time link per call: needed for a new tab, plan 2 Task 9 ruling), `Files(sessionID)` and `File(sessionID, path)`.
  - `Subscribe(sessionID string, after int64) (<-chan ports.Event, func())`: replays persisted events after `after` from the Store, then live ones; transient events have `Seq == 0`. Slow subscribers are dropped (buffer 256), never block the round.
  - The workspace's `/_ws/logs` lines are forwarded as transient `preview.log {line}` while the session is active.
- Produces routes:
  - `GET|POST /api/v1/clusters/:cluster/namespaces/:namespace/apps`, `GET …/apps/:app`, `POST …/apps/:app/sessions` (201 new, 200 reattached, 409 locked).
  - `GET|DELETE /api/v1/sessions/:id`, `POST …/messages {text}` (202 `{round}`, 409 running), `POST …/cancel`, `POST …/heartbeat`, `GET …/events` (SSE: `id: <seq>` on persisted events, resumes from `Last-Event-ID` or `?after=`; heartbeat comment every 15 s; plan 4's UI reads it with `fetch`, because `EventSource` cannot send `Authorization`), `GET …/files`, `GET …/files/*path`, `POST …/preview-link` → `{url}`.
  - Session routes return 404 unless the caller owns the session (Review Focus 1).

- [x] **Step 1: Write the failing tests** with in-memory fakes of every port (put them in `internal/ports/portstest`, reused by Task 14) and the real SQLite store:
  - `TestCreateApp_SkeletonOnMainAndDraft`; `TestCreateApp_AdoptsExistingRepo`; `TestCreateApp_NameRules` (`studio-x`, `Bad`, too-long hostname label → 400); `TestCreateApp_AccessSyncFailureIsWarning`.
  - `TestStartSession_LockedByOther409` / `TestStartSession_ReattachSameUser` / `TestStartSession_TakeoverAfterExpiry` (Review Focus 4).
  - `TestStartSession_ConflictStartsResolveRound`.
  - `TestRound_CommitsAsCallerAndClearsOverlay`; `TestRound_FailureKeepsOverlay` (Review Focus 3); `TestRound_AuthExpired` (fake backend returns 401 mid-round → `round.failed` reason `auth_expired`); `TestRound_DraftMoved`; `TestRound_RebuildsCrashedWorkspace` (fake agent reports an empty tree → tree re-uploaded with the overlay); `TestSendMessage_ConcurrentOneWins` (Review Focus 4).
  - API: `TestSessionRoutes_OtherUser404` for every session route (Review Focus 1); `TestEvents_ResumeFromLastEventID`; `TestEvents_LiveAfterReplay`.
- [x] **Step 2:** Run `go test ./internal/session/ ./internal/api/` → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run the full Go suite → PASS.
- [x] **Step 5:** Commit `feat(core): sessions, rounds, event stream and the app and session API`.

---

### Task 13: SDK reads the runtime Secret Fission mounts for functions

Fission functions get no environment variables of their own (cfunc's `FunctionRequest` has `secretVolumes`, not `env`), and Fission mounts a function's Secret at `/secrets/<namespace>/<secret>/<key>`. Functions therefore read their settings from the runtime Secret `studio-rt-<app>`.

**Files:**
- Modify: `sdk/src/data/env.ts`, `sdk/package.json` (version `0.2.0`), `docs/deployment.md` §8.1 (functions row: "from the files of `/secrets/<namespace>/studio-rt-<app>/`").
- Test: `sdk/test/data-env.test.ts`, `templates/ts-react-hono/test/build-functions.test.ts`

**Interfaces:**
- Produces `export function mountedEnv(appName: string, root = process.env.RCS_SECRETS_ROOT ?? "/secrets"): Record<string, string>`: reads every file in `<root>/*/studio-rt-<appName>/` (exactly one match, else `{}` when none and an error naming the matches when more than one); keys are file names. `dataFromEnv` uses `{ ...mountedEnv(manifest.metadata.name), ...env }` (real env wins).
- The runtime Secret keys (Task 14 writes them): `RCS_DATA_PROVIDER=http`, `RCS_DATA_URL`, `RCS_DATA_TOKEN`, `RCS_APP_ID`.

- [x] **Step 1: Write the failing tests:** `"reads the mounted runtime secret"` (temp root `ns1/studio-rt-app/RCS_DATA_URL` …); `"real env wins over files"`; `"no mount gives {}"`; `"two namespaces with the same app is an error"`; the build test `"data function bundle stays under 64 KiB and never loads node:sqlite"` still passes.
- [x] **Step 2:** Run `npm test -w sdk` → FAIL.
- [x] **Step 3:** Implement with `node:fs` sync calls.
- [x] **Step 4:** Run root `npm test` and `npm run typecheck` → PASS.
- [x] **Step 5:** Commit `feat(sdk): functions read the runtime secret Fission mounts`.

---

### Task 14: Builder (ImageBuild), Runtime (Capp + functions) and publish

**Files:**
- Create: `internal/adapters/builder/imagebuild/imagebuild.go`, `internal/adapters/runtime/capp/runtime.go`, `internal/adapters/appauth/broker/broker.go`, `internal/session/publish.go`, `internal/api/publish.go`
- Test: `internal/adapters/builder/imagebuild/imagebuild_test.go`, `internal/adapters/runtime/capp/runtime_test.go`, `internal/session/publish_test.go`

**Interfaces:**
- `builder`/`imagebuild`: `Ensure` = `CreateImageBuild` (name `<app>`, `gitUrl`, `revision`, `cloneSecret`, `buildFileMode: "Present"`, `outputImage`, `pushSecret`); on 409, `UpdateImageBuild` with the same spec (a new `revision` triggers the build, spec D9). `Status` maps the response's `phase`, `message`, `latestImage`.
- `appAuth`/`broker`: `AppEnv` → `RCS_AUTH_ISSUER=<publicURL>`, `RCS_AUTH_JWKS_URL=<publicURL>/.well-known/jwks.json`, `RCS_AUTH_LOGIN_URL=<publicURL>/app-login` (plan 4 serves these).
- `runtime`/`capp`, option `size` (default `small`); uses the top-level `nfs` (required for publishing) and `cfunc.pool`:
  - Runtime Secret `studio-rt-<app>`: created once with `RCS_DATA_PROVIDER=http`, `RCS_DATA_URL=http://<app>.<namespace>.svc.cluster.local/_rcs/data`, `RCS_DATA_TOKEN` (32 random bytes, base64url), `RCS_APP_ID`; **never regenerated** when it exists.
  - Capp `<app>` (create, or full update on 409/existing): `containerName: app`, `imageUpdate {repository: <image without tag>, credentialsSecretRef: studio-registry, tag: latest}`, `containerPort` = `spec.service.port`, size = `spec.service.size` or the default, `scaleSpec.maxReplicas: 1` (SQLite has one writer, spec D8), env = `spec.service.env` + `RCS_APP_ID`, `RCS_DATA_PROVIDER=sqlite`, `RCS_DATA_SQLITE_PATH=/data/app.db`, `RCS_DATA_TOKEN` via `secretKeyRef`, `RCS_AUTH_MODE=broker` + `AppAuthProvider.AppEnv` (`spec.auth.enabled: false` → error "generated apps always require login": anonymous apps are a spec non-goal); a `spec.service.env` name starting with `RCS_` or equal to `PORT` → error (Knative sets `PORT` from `containerPort`); `nfsVolumes [{name: data, server, path: <exportPath>/<cluster>/<namespace>/<app>, capacity}]`, `volumeMounts [{data, /data}]`, `routeSpec {hostname: <appHostname>, tlsEnabled: true}`, `imagePullSecrets [studio-registry]`.
  - Functions: each manifest function → `<app>-<fn>` (create, or update when it exists): pool `cfunc.pool`, `source {url: <repo clone URL>, ref: <revision>, path: functions/<fn>/dist/index.js, build: false}`, `secretVolumes [{secretName: studio-rt-<app>}]`, triggers `http` → `{name: http-<i>, type: http, path, methods: [method]}`, `cron` → `{name: cron-<i>, type: cron, schedule}`. Names in `PreviousFunctions` and not in the manifest are deleted. Returns the deployed names.
  - `Status`: `GetCapp` → `Ready` and `ImageUpdateResolved` condition statuses, `status.imageUpdate.resolvedDigest`.
- `session.Service`:
  - `Publish(appID) (ports.Publish, error)`: no running round for the app (409); prerequisites `registry-secret`, `git-secret`, `cfunc-pool` (only if the manifest has functions) must be `ok` (412 with the missing items); `Merge(studio/draft → main, allowConflicts: false)` (`ErrMergeConflict` → 409 "main changed outside studio; start a session to merge it", nothing pushed); read `main`'s `rcs-app.yaml`; `Builder.Ensure`; `Runtime.Apply`; `SetAppFunctions`; Store publish with phase `building`.
  - `Sync(appID)`: the same without the merge (revision = `main` head).
  - `PublishStatus(appID, id)`: phase `building` until the build is `Succeeded` (`Failed` → `failed` with its message); then `deploying` until the Capp is `Ready` and `ImageUpdateResolved` with `resolvedDigest` equal to the digest in `latestImage`; then `live`. Each call updates the Store.
- Routes: `POST …/apps/:app/publish` (202), `POST …/apps/:app/sync` (202), `GET …/apps/:app/publishes`, `GET …/apps/:app/publishes/:id`.

- [x] **Step 1: Write the failing tests** (Review Focus 5 throughout):
  - Builder: `TestEnsure_CreateThenUpdateOn409`.
  - Runtime: `TestApply_FirstPublishCreatesAll` (the recorded Capp and function requests match the spec above, including `maxReplicas: 1`, `build: false`, the secret volume); `TestApply_SecondPublishUpdatesNotDuplicates`; `TestApply_RuntimeSecretNeverRegenerated`; `TestApply_RemovedFunctionDeleted`; `TestApply_ReservedEnvRejected`; `TestApply_AuthDisabledRejected`.
  - Publish: `TestPublish_MergesAndBuildsAtMainHead`; `TestPublish_MainConflict409NothingPushed`; `TestPublish_MissingPrereqs412`; `TestPublish_DuringRound409`; `TestPublishStatus_Phases` (building → deploying → live; a failed build → failed).
- [x] **Step 2:** Run → FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run the full Go suite and root `npm test` → PASS. Update `docs/deployment.md` §5.4 (the NFS path per app), §8 (runtime and builder settings, `registry`, `appHostname` DNS and TLS) and §8.1 (the main Capp column as implemented).
- [x] **Step 5:** Commit `feat(core): ImageBuild builder, Capp and cfunc runtime, and publish`.

---

### Task 15: Studio image, Helm chart, deployment guide and end-to-end checks

**Files:**
- Create: `Dockerfile` (repo root; stages: `golang` build with `CGO_ENABLED=0`; `node` stage running `scripts/pack-template.mjs` with build args `SDK_VERSION` and `NPM_REGISTRY`; final stage `FROM ${RUNTIME_IMAGE}` (default `gcr.io/distroless/static:nonroot`; studio needs no binaries besides itself), user 65532, the binary at `/usr/local/bin/studio`, the packed template at `/opt/studio/templates/ts-react-hono`), `deploy/helm/studio/` (`Chart.yaml`, `values.yaml`, templates: ConfigMap from `.Values.config`, Deployment or Capp per `deployAs` (`Deployment` default), Service, PVC (`persistence.enabled`, RWO; Capp mode uses an NFS volume and `journalMode: delete`), env from `existingSecret` keys `STUDIO_MODEL_API_KEY`, `STUDIO_GITLAB_TOKEN`, `STUDIO_REGISTRY_PASSWORD`, `STUDIO_GIT_CLONE_TOKEN`; `replicas` fixed at 1 with a comment citing spec D12).
- Modify: `.dockerignore`, `docs/deployment.md` (§1 table: studio API now exists; §3 images and Go module mirroring; §4 "Studio image"; §8 complete with an annotated `values.yaml`; §9 end-to-end checks; §10 new troubleshooting rows), `README.md`.
- Test: `helm lint` and `helm template` output checks; a local end-to-end smoke run.

- [x] **Step 1: Write the failing check:** `scripts/check-helm.sh` asserts that `helm template deploy/helm/studio --set config.publicURL=x …` renders one Deployment with `replicas: 1`, the four secret env vars from `existingSecret`, the PVC, and that `--set deployAs=Capp` renders a Capp and no Deployment. Run it → FAIL (no chart).
- [x] **Step 2:** Implement the Dockerfile and the chart; run `scripts/check-helm.sh` and `helm lint` → PASS. Build the image with `docker.exe build` (with a reachable registry for `NPM_REGISTRY` and a published `SDK_VERSION`, or `--build-arg PACK_SKIP_LOCK=1` for a local build only) and run `studio --config config/studio.example.yaml` → `/healthz` 200.
- [x] **Step 3: Write the end-to-end procedure** in §9, for a real cluster (no cluster is available here, so each line is marked "to verify on first deployment"): create an app, start a session, send "add a Ticket entity with a list page", see the round commit on `studio/draft`, open the preview link (HMR works through the agent's proxy — plan 2 carried this check), publish, watch phases to `live`. Also the two checks plan 2 left for a real Fission: does the router strip the function's route prefix from `request.path`, and does it strip `X-Fission-Timer-Name` from outside HTTP calls. Mark them "to verify on first deployment" with the commands to run.
- [x] **Step 4:** Run the full Go suite, root `npm test`, `npm run typecheck`, `scripts/check-helm.sh` → PASS.
- [x] **Step 5:** Commit `feat(deploy): studio image, Helm chart and deployment guide`.

---

## Rulings made while planning

- **go-git with studio's own three-way merge** (Task 6): go-git v5.19.3's `Repository.Merge` does fast-forward only. Studio fast-forwards when it can and otherwise merges per file on go-git's `MergeBase` and tree objects. *Cost if wrong:* edits to different lines of the same file count as a conflict and go to the agent to resolve; line-level merging can be added in one file later.
- **The template is packed once per studio image** (Task 7): `@rcs/sdk` is pinned and `package-lock.json` generated against the mirror at image build time, so studio needs no npm at runtime and every new app gets the same lockfile. *Cost if wrong:* an SDK upgrade needs a new studio image; that is also the version rule plan 2 wrote.
- **Build-time mirrors are baked into each app's Dockerfile** (`ARG` defaults) and `.npmrc` at repo creation (Task 7), because the ImageBuild API has no build-args field. They are visible in git and an engineer can change them. *Cost if wrong:* a mirror move needs a one-line edit per app.
- **Functions read their settings from the mounted runtime Secret** (Task 13): cfunc functions have no env. The SDK convention is `/secrets/*/studio-rt-<app>/`. *Cost if wrong:* if Fission's mount path differs on the target version, functions fail to reach data; `RCS_SECRETS_ROOT` overrides the root.
- **Fixed names with a reserved `studio-` prefix** for everything studio owns in a namespace; app names may not start with `studio-`. One active session per app means one workspace name per app.
- **Access sync at app creation runs as the user and may find membership unavailable** (a user who cannot read the RoleBinding): it then warns and leaves the periodic job (plan 4, service credential) to finish it.
- **Group bindings** (backend-policy mode) are synced only as GitLab group shares with a configured path prefix; with no prefix they are reported as skipped. GitLab has no generic way to add an LDAP group as a member.
- **Publish tracking is on demand** in plan 3 (`GET …/publishes/:id` refreshes the phase as the caller). Plan 4's background function tracks publishes nobody is watching.
- **Published apps need plan 4's broker to log in**: plan 3 sets the broker env (`appAuth`/`broker`), but `/app-login` and the JWKS are plan 4. Until then a published app redirects to a page that does not exist yet.

## Implementation record (final review and rulings)

**Final review** (fresh reviewer, 2026-12-10, range c94f31a..a0894a2): no Critical findings, 9 Important, 13 Minor. All 9 Important and 4 re-graded Minors were fixed in one pass, each with a test that failed first (commits 6ec1ded..6c897b4).

### Fixed in the final pass

- I1 session outlives access / ended session reads live draft — TestSessionRoutes_LostNamespaceAccess403, TestSessionRoutes_EndedSessionFiles409 RED→GREEN, go suite green
- I4 namespace read access triggers studio-credential writes — TestMutatingRoutes_ViewerForbidden RED→GREEN, go suite green
- I2 refused publish still deploys — TestPublish_InvalidAppRefusedBeforeMerge, TestCheck_InvalidManifest, TestPublish_ApplyFailureRecorded RED→GREEN, go suite green
- I3 conflict markers published — TestPublish_UnresolvedConflicts409 RED→GREEN, go suite green
- I5 foreign workload of the same name replaced — TestPublish_NameTaken409, TestCreateApp_NameTaken409, TestCheck_ForeignCappNameTaken, TestCheck_ForeignFunctionNameTaken, TestCheck_ForeignImageBuildNameTaken RED→GREEN, go suite green
- I9 failed build not retryable — TestEnsure_RetriesFailedBuildOfSameRevision RED→GREEN, go suite green
- M2 (re-graded Important: a replaced publish showed building forever) — TestPublishStatus_Superseded RED→GREEN; TestPublishRoutes updated to the new phase
- M3 (re-graded Important: functions of a failed deploy orphaned, a cron one keeps running) — TestPublish_ApplyFailureRecorded, TestCheck_ForeignFunctionNameTaken (partial result) RED→GREEN
- M11 part (registry.host and nfs required at startup; the runtime's NFS check was a 500 after the merge) — TestLoad_RequiresRegistryAndNFS RED→GREEN
- I6 file/directory clash wedges the session; workspace behind the overlay after a failed round — TestWriteFile_FileDirectoryCollision, TestRound_AfterWorkspaceErrorTreeReuploaded RED→GREEN, go suite green
- I7 lease expires mid-start; taken-over session revived — TestStartSession_SlowStartKeepsApp, TestStartSession_TakenOverWhileStartingStaysEnded, TestSendMessage_LeaseHeldElsewhere, TestUpdateSession_NeverRevivesEnded RED→GREEN, go suite green
- I8 two studio processes on one store during Capp-mode upgrades — TestInstanceClaim, TestClaim_Grace, TestWatch_LostCallsOnLost, TestSendMessage_DuringTakeoverGrace503 RED→GREEN; verified with two real processes on one store (older exits after 5 s), go suite green
- M9 (re-graded Important: the model could disable the checks through package.json scripts) — TestCheckContent_PackageScriptsLocked, TestWriteFile_TemplateContentRule RED→GREEN, go suite green
- M1 (re-graded Important: every date field cost a failed tool call) — TestAddEntity_DescribesSchemaTypes RED→GREEN

### Deferred minors

- readGenerated trusts the workspace file list (functions/../dist/index.js matches the glob); apply CleanPath to listed paths
- finish_reason "length" reads as invalid JSON to the model; say the reply was cut at maxTokens
- no wall-clock limit on a round (up to ~60 model calls x timeout)
- abandoned sessions keep a log goroutine and cached tree for the life of the process (plan 4's cleanup job ends them)
- empty commits when the overlay equals the base tree
- file.streaming events stream content for paths Writable will refuse
- unknown YAML config keys are ignored silently
- guide §8.6 says the workspace is deleted on expiry; nothing deletes it until plan 4's cleanup job
- POST bodies are read whole before the 64 KiB check; wrap in http.MaxBytesReader

### Rulings made during implementation

Each is a decision taken without asking, with what it costs if wrong. Prefixes name the task (T1–T15) or the final pass (F).

- **?:** - T1 ports.Deploy.Manifest (*manifest.Manifest) ↔ T2 produces internal/manifest. T1 declares Deploy without the Manifest field; T2 adds it when the package exists — avoids a forward reference — costs nothing.
- **T1:** ports.Deploy has no Manifest field yet (added in T2) — no forward reference — none.
- **T1:** config keeps the env func on Config.Env (plan's Load(path, env) signature had no stated use) — adapters read their secret env vars through it, testable — none.
- **T2:** fixtures expect the instance path (schema errors) or the custom-check text, because ajv and jsonschema/v6 word schema messages differently; 'additional properties' is common to both — costs nothing.
- **T3:** every Store method takes ctx, and Store has Ping/Close (plan listed neither) — idiomatic database/sql; /readyz needs Ping — none.
- **T4:** WhoAmIResponse is a local copy too (pkg/api/auth is only on capp-backend PR #250, not main); capp-backend pinned to main bcbccc9 — switch both local DTO files when PR #250 and the ImageBuild work land — a field drift would show up as a decode or 400 error.
- **T5:** NewServer returns *api.Server{Engine, API, Namespace} instead of *gin.Engine plus NamespaceRoutes(e) — later route files attach to its groups without a global — none.
- **T6:** SetMember(ctx, group, userID, level, existing) and RemoveMember(ctx, group, userID) take GitLab ids, not usernames — the sync already holds the id from the member list or UserID, saving a lookup per call — none.
- **T6:** added Provider.AuthorFor(ctx, username) (GitLab private commit email) outside the port; Task 12 reaches it through a small optional interface — the brief fixes the email format but names no function for it — a second git adapter must provide its own. Its test was written after the code (passed on first run).
- **T6:** per the user ("we already use go-git in the capp-backend"), followed internal/cfuncsource: memory storage, BasicAuth, ErrRepositoryNotFound → ErrRepoNotFound, at most 4 in-memory operations (ErrBusy when the context ends first), a per-operation timeout (2 min: fetch + push, vs. cfuncsource's 60 s clone). Unlike cfuncsource's tests, ours serve file:// in process (server.DefaultServer) so no git binary is needed — none.
- **T6:** pushes are never forced; a branch that moved after the fetch is refused by go-git's fast-forward check (and the server's old-value check) and returned as ErrBaseMoved — callers retry from a fresh read — none.
- **T6:** keepMembers are neither removed nor re-levelled by access sync — a bot's level is the admin's choice — none.
- **T7:** the pack-template test lives in templates/ts-react-hono/test/ as the brief says, and pack-template.mjs leaves that file (and package-lock.json, .test-* folders) out of what it packs — the test reaches up to studio's scripts/ and would fail inside every generated app — none.
- **T7:** "except node_modules/, dist/, .data/" read as node_modules and .data at any depth but only the top dist/ — functions/*/dist bundles are committed (AGENTS.md rule 4, GeneratedPaths) — a template that adds another build dir must skip it too.
- **T7:** added manifest.SetName(src, name) (YAML node edit, validated like AddEntity) for the skeleton's metadata.name — reuses the comment-keeping editor instead of a second one — none.
- **T7:** Writable also refuses paths that are not clean and relative ("", absolute, "..", backslashes), .git/** and node_modules/** — the agent's file tools pass paths straight through — none.
- **T8:** prereq is a Checker{backend, creds, cfg} with Check/Fix methods (the brief's prereq.Check/prereq.Fix need those collaborators); the routes take a small api.Prerequisites interface via api.RegisterPrereq(srv, p), wired in main — keeps the API test on a stub — none.
- **T8:** Check returns an error only for 401 (so the API answers 401 and the UI re-logs in); any other capp-backend failure becomes that item's message, and a 409 on create counts as ok — the brief says one failure must not stop the others — none.
- **T8:** the image pull credential is documented (patch the default ServiceAccount with imagePullSecrets: [studio-registry]) but not checked or fixed — the brief's item list leaves it out and capp-backend has no ServiceAccount route — an app's first deploy fails with ImagePullBackOff when an operator skips it; plan 4 or Task 14 can add a check.
- **T9:** ErrStreamInterrupted lives in ports (model.go), not the adapter — the agent loop must recognise it whatever the model adapter — none.
- **T9:** "retries up to 3 times" = 4 attempts at most; connection failures are retried like 429/5xx; other 4xx fail at once with the endpoint's message; an `error` event inside the stream fails the call — none.
- **T9:** FileStreamer holds back a trailing incomplete UTF-8 sequence and turns lone surrogates into U+FFFD, so every text delta is valid UTF-8 (json.Marshal would otherwise rewrite broken bytes in the event) — none.
- **T10:** ErrWorkspaceNotReady lives in ports (preview.go); config.Cluster gains AppHost/WorkspaceHost(app, ns) — Tasks 12 and 14 need both — none.
- **T10:** the agent's own node_modules holds only its production closure (npm ls --omit=dev -w workspace: tar, http-proxy-3, debug, ms, follow-redirects), copied in the build stage — image 410 → 415 MB — a new agent dependency is picked up by the same npm ls.
- **T10:** container check done with @rcs/sdk pinned as file:/opt/template/node_modules/@rcs/sdk (0.2.0 is not published anywhere reachable): install exit 0, replaced the app's node_modules link with a real folder, the agent's tar/http-proxy-3 stayed and /_ws/files answered 200 — documented that workspace pods need egress to the npm mirror — none.
- **T10:** the agent client turns a 404 into ports.ErrNotFound (DeleteFile treats it as done) — none.
- **T11:** agent.Deps is {Model, Workspace, Template, Limits{MaxSteps, MaxCheckAttempts, HistoryRounds}} (zero → 60/3/10) — the brief named Run(ctx, d Deps, …) without fields — Task 12 builds it from config.Agent.
- **T11:** added ErrWorkspace: a workspace PutFile/DeleteFile/Exec/ListFiles/GetFile failure ends the round instead of going back to the model (the model cannot fix it; Task 12's workspace_error reason needs it) — none.
- **T11:** run_check also runs install first when package.json changed since the last install (otherwise the model sees spurious missing-module errors) — one extra install per package.json change.
- **T11:** CleanPath also rejects empty/"." segments ("a//b", "a/./b", trailing "/") and invalid UTF-8 — canonical paths only; Template.Writable already refused non-clean paths — none.
- **T11:** a write whose content equals the current file is a no-op (no event, Changed unchanged); generated files are written back only when they differ — keeps "nothing changed" rounds from committing — none.
- **T11:** the "no tool calls" reminder counts consecutive tool-less turns (reset by a turn with tool calls); the step limit still bounds the round — none.
- **T11:** CheckFailure/ChecksError (errors.Is ErrChecksFailed) carry the last finish's failures; a manifest parse failure is reported as check "rcs-app.yaml" — none.
- **T12:** CreateApp returns (App, warnings []string, error); the API answers 201 {app, warnings} — the brief said access-sync problems "become part of the response" without a shape — none.
- **T12:** an existing repo whose main has no (or an invalid) rcs-app.yaml is refused with 409 NOT_AN_APP instead of committing the skeleton over it — never overwrite someone's repository — a user must pick another name or fix the repo.
- **T12:** commit authors come from an optional AuthorFor(ctx, username) on the git provider (gitlab.Provider has it); otherwise <user>@users.noreply.studio — GitProvider port unchanged — none.
- **T12:** draft_moved fails the round but moves the session onto the new draft head (overlay kept, workspace re-uploaded), so the next round commits on top with the overlay's files winning — otherwise every later round fails draft_moved forever — a hand edit to the same file on studio/draft is overwritten by the session's version.
- **T12:** added reasons `interrupted` (a round left running by a previous process is ended on the next message; studio runs one replica) and `internal_error` (store/unexpected errors; details only in the log) — none.
- **T12:** a round with no changes ends `committed` with an empty sha and emits round.committed {sha: ""} — the UI still shows the summary — none.
- **T12:** SSE data line is {seq, type, at, data} with an `event: <type>` line and `id: <seq>` only for persisted events; Subscribe takes (ctx, caller, id, after) and reads the replay before returning so live events always follow it — none.
- **T12:** taking over an expired session ends it (session.ended taken_over) but reuses the existing workspace Capp, whose RCS_PREVIEW_USER/GROUPS still name the earlier user until it is deleted — workspacecapp.Ensure never changes an existing Capp (Task 10) and changing it would roll the pod mid-upload — the new user previews the app as the earlier user (preview data only); fix in plan 4 (update env + wait for the new revision) — flagged to the user.
- **T12:** no reaper for abandoned sessions' workspaces — deleting a workspace needs the user's token, which studio does not keep — a closed tab keeps a pod until the owner ends the session or someone takes over; documented in guide §8.8 with the kubectl command.
- **T12:** session routes check ownership only (not namespace access again) — the owner had access when the session started — a user removed from the namespace keeps their open session until it ends.
- **T12:** messages are capped at 64 KiB; the same user starting a second session while the first is still `starting` gets 409 naming themselves — none.
- **T12:** API routes (apps.go, sessions.go) were written before their tests; tests passed first run, then were mutation-checked (ignoring Last-Event-ID fails TestEvents_ResumeFromLastEventID; disabling the owner check fails TestSessionRoutes_OtherUser404 in 2 s after adding a request timeout) — none.
- **T12:** shutdown cancels request contexts first (BaseContext) so SSE streams close, then Shutdown, then sessions.Close (running rounds end cancelled) — guide asks for terminationGracePeriodSeconds ≥ 40 — none.
- **T13:** dataFromEnv takes the secrets root from its env argument (env.RCS_SECRETS_ROOT ?? "/secrets"), not process.env, so injected envs are self-contained — none.
- **T13:** mountedEnv skips entries starting with ".." (Kubernetes' ..data / ..<timestamp> dirs in Secret volumes) and reads only regular files (following the key symlinks) — added test "skips Kubernetes' hidden ..data entries" — none.
- **T13:** mountedEnv is also exported from @rcs/sdk/data — tests and functions can call it — none.
- **T14:** added internal/cappbackend/backendtest (in-memory capp-backend recording writes) for the builder and runtime tests — none.
- **T14:** registry.Deps gains Credentials and AppAuth (built before the runtime, which needs the registry Secret name and AppEnv) — none.
- **T14:** ports.ErrInvalidApp; the runtime validates (auth disabled, RCS_*/PORT env, nfs unset) before any write; session maps it to 422 INVALID_APP — but it is found after the merge to main and the ImageBuild update, so a refused publish still leaves main merged and a build running — the user fixes rcs-app.yaml and publishes again.
- **T14:** BuildStatus gains Revision and Observed (observedGeneration ≥ generation); PublishStatus stays `building` until the ImageBuild reports this publish's revision as observed, so the previous build's Succeeded is never taken for this one — none.
- **T14:** function secret volumes send only secretName (cfunc: name and mountPath are optional for functions; the SecretVolume struct sends them as "") — if cfunc rejects "" the first publish with functions fails with its message.
- **T14:** trigger names use the trigger's index within the function (http-0, cron-1, …); App.Functions and DeployResult.Functions hold the manifest's short names (the cfunc name is <app>-<fn>) — none.
- **T14:** nfs.capacity defaults to 1Gi (config) — capacity is required by the Capp NFS volume — none.
- **T14:** the prerequisites are checked against the manifest about to be published (draft for publish, main for sync), before the merge; the cfunc pool counts only when it has functions — none.
- **T14:** PublishStatus writes the Store only when the phase or message changes; there is no timeout on `deploying` — a Capp that never becomes Ready stays deploying with its Ready message.
- **T14:** publish/sync/publishes routes were written before their API test; mutation-checked (dropping the publish's app check fails TestPublishRoutes) — none.
- **T15:** the studio image build was NOT run — no Docker daemon in this session; each stage's commands were run outside Docker instead (static CGO_ENABLED=0 build; pack-template --skip-lock in a context-shaped copy), and the guide marks the docker build "not verified here" with a smoke test — a Dockerfile mistake shows up on the first real build.
- **T15:** Capp mode uses timeoutSeconds/routeTimeoutSeconds 600 (Knative's default max-revision-timeout) rather than an hour; the event stream reconnects with Last-Event-ID — none.
- **T15:** chart extras beyond the brief: Recreate strategy, read-only root fs with a /tmp emptyDir, optional Ingress with SSE annotations, optional trustedCA ConfigMap (SSL_CERT_FILE, as capp-backend's chart), probes on /healthz and /readyz — none.
- **T15:** STUDIO_MODEL_API_KEY is an optional secretKeyRef (endpoints without auth), the other three required — none.
- **T15:** build arg PACK_SKIP_LOCK=1 maps to pack-template --skip-lock; GO_IMAGE/NODE_IMAGE/RUNTIME_IMAGE/GOPROXY added for air-gapped builds; guide §3.4 covers Go module mirroring (GOPROXY or vendor) — none.
- **T15:** removed templates/ts-react-hono/.vitest (an output file from a verbose vitest run in this session) and ignored .vitest/ in .gitignore and .dockerignore — none.
- **T15:** verified the chart's rendered studio.yaml (defaults, and the guide's annotated values) by loading it in the real binary: /healthz 200 — none.
- **F:** the edit probe is GET secrets/names as the caller (403 → 403 EDIT_FORBIDDEN), cached 30 s; prerequisites/fix is not gated (it writes only as the user) — every studio feature writes Secrets as the user and k8s view cannot list them; backend-policy viewers that can list secrets would pass (reviewer declined to judge) — cost if wrong: a backend-policy viewer can still create an app repo.
- **F:** ownership is recognised by what studio writes (Capp imageUpdate repository = the app's image, ImageBuild outputImage = the app's image, function source URL = the app's clone URL), since capp-backend's request DTOs carry no labels — cost if wrong: a hand-made Capp that tracks exactly studio's image path for that app would be adopted.
- **F:** a failed build of the same revision is retried by deleting and recreating the ImageBuild (plan 1's API has no rebuild field) — cost if wrong: the ImageBuild's history (last BuildRun) is reset.
- **F:** "superseded" = a newer publish record of the app exists (Store order, rowid tie-break), not derived from the ImageBuild — cost if wrong: none known.
- **F:** a starting session's lease is 15 min (startTTL) instead of a renewal goroutine; the Store refuses non-terminal writes to an ended/failed session instead of per-field targeted updates — cost if wrong: a studio crash mid-start blocks the app for up to 15 min.
- **F:** the reviewer's disagreement with ruling 69 is accepted — shutdown closes event streams only (RegisterOnShutdown) and lets other requests finish — TestEvents_CloseStreamsEndsStream RED→GREEN — cost if wrong: a long request can hold the shutdown to its 30 s limit.
- **F:** newest process wins the store (no readiness wait) because a new Knative revision that waited for the old one to release would never become ready — cost if wrong: up to ~5 s of two processes writing SQLite, safe only with working NFS locks.
- **F:** declined-to-judge items (Gitaly duplicate-tree behaviour, backend-policy viewer reach, GitLab bot as direct Owner, Knative acceptance of the Capp-mode pod spec, cfunc empty secret-volume fields, <app>-<fn> name length limits, docker build, gateway tool-call deltas without index) stand as "to verify on first deployment"; I6's fix removes the duplicate-tree path, I4's probe covers k8s-mode viewers — cost if wrong: a backend-policy viewer could create an app repo; a long <app>-<fn> name fails at publish with cfunc's own error.
