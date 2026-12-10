# Studio Plan 4 — Web UI, App Login Broker and Background Jobs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **Progress tracking:** tick each step's checkbox as it completes, and keep the **Status** line below current. That line is where to pick back up if a session stops.

**Status:** Approved 2026-12-10; executing inline (native), one final review at the end. ✅ **Plan 4 complete (2026-12-10).** Tasks 1–11 done, plus two user additions: the chart deploys studio only as a Capp, and `web/mock-server/` (an in-memory mock backend for UI work). Final whole-branch review done (no Critical; 4 Important + 2 re-graded minors fixed in one pass, commit `29f23ea`). Rulings, fixes and deferred minors are recorded at the end of this file. **After the plan (2026-12-10):** studio's UI moved into capp-frontend as the console's Studio section; this repository's `web/` was removed (deployment guide §8.11). Ledger: `.superpowers/sdd/2026-12-10-studio-plan-4-ui-broker-jobs/progress.md` (git-ignored).

**Goal:** Make studio usable end to end from a browser: a web UI over plan 3's API (log in, pick a namespace, create an app, edit it by chat beside a live preview, publish), the login broker that lets users into published apps, and the background jobs that clean up, sync access and track publishes with no user present.

**Architecture:**
- **One image, one origin.** The studio binary also serves the built web UI (`web/dist`) with an SPA fallback, so the UI, the API, the login broker page (`/app-login`) and the JWKS share `publicURL`. There is no CORS and no second Deployment.
- **The UI holds the user's capp-backend token,** as capp-frontend does. It logs in through two thin studio proxies of capp-backend's own login (`/api/v1/auth/mode`, `/api/v1/auth/login`) and sends the token as a Bearer on every call (spec D2).
- **Login broker (spec D11)** is the `broker` AppAuthProvider, extended with an optional `ports.LoginBroker` (sign, JWKS). The `/app-login` page posts the signed token to the app's callback **in a form POST, never in a URL**, bound to a `state` the app set in a cookie. This resolves plan 2's ruling R5: the session lasts a working day (`sessionTTL` 12h) and login CSRF is blocked.
- **Background jobs (spec D14)** are one cfunc/Fission function with three cron triggers in studio's namespace. It calls studio's internal job endpoint with a shared token, and studio runs the job with **its own service credential**, used by nothing else.

**Tech Stack:** Go (as plan 3; no new Go modules: JWTs are signed with `crypto/ed25519`). Web: React 19, Vite 8, TypeScript 7, `react-router-dom` 7, `@tanstack/react-query` 5, Tailwind CSS 4 (`@tailwindcss/vite`), Vitest 5 with `@testing-library/react` and `happy-dom`. These versions match the template and capp-frontend, so the mirror already holds most of them. SDK: `jose` (already a dependency).

**Spec:** `docs/specs/2026-12-07-rcs-studio-design.md` (D1 `web/`; D2; D6 access control; D7 UI; D10 periodic AccessSync; D11; D12; D14). Plan 2 (`…-plan-2-app-side.md`) holds R5 and the SDK's auth contract. Plan 3 (`…-plan-3-core.md`) holds the API this UI drives, and its "Implementation record" lists the rulings this plan builds on.

## Global Constraints

- Code lives in `/home/dvir/projects/capp/studio`. Commits go **directly to `main`** in this repo (user-authorised). Never commit to `main` in any other repo.
- **Update `docs/deployment.md` in the same commit as each component a task adds** (user requirement).
- Go: `make test-go vet fmt-check` (never `go test ./...`). npm: root `npm test` and `npm run typecheck` (the new `web` workspace is part of both). Chart: `scripts/check-helm.sh`. All pass at the end of every task.
- No cgo; no new Go module dependencies.
- Web dependencies are limited to the Tech Stack list. Every npm package must come from the mirror (guide §3.2 regenerates the list from the lockfile).
- **Secrets come from environment variables only:**
  - `STUDIO_APP_AUTH_KEY`: PEM, PKCS#8 Ed25519 private key; the broker's signing key.
  - `STUDIO_JOBS_TOKEN`: the shared secret of the job endpoint.
  - `STUDIO_SERVICE_TOKEN`: the jobs' capp-backend token; or `jobs.serviceUser` + `STUDIO_SERVICE_PASSWORD` for an LDAP service user.
  - Rules: no secret in logs, events, URLs or responses, apart from the one login token the broker returns to the logged-in user. **The broker token never travels in a URL.**
- **The jobs' service credential is used only by the job runner** (`internal/jobs`), never by an interactive route (spec D2, D14).
- `@rcs/sdk` becomes **0.3.0**; the studio image is built with `SDK_VERSION=0.3.0`.
- Fixed names added in studio's namespace: Fission Environment, Package and Function `studio-jobs`; TimeTriggers `studio-jobs-<job>`; ServiceAccount `studio-jobs`; ConfigMap `studio-jobs`; Secret `studio-jobs-token`.

## Review Focus

1. **The broker token never leaks and cannot be replayed into another browser or app.**
   - It is never in a URL, a log line or the browser history.
   - A callback with a missing or different `state` is refused.
   - A token minted for app A is refused by app B (audience).
   - Tested in Tasks 2 and 3.
2. **A user who may not use an app never gets a token.** When `rcs-app.yaml` lists users or groups, the lists decide; otherwise the user needs read access to the app's namespace, checked as them against capp-backend. Tested in Task 2.
3. **An expired studio token mid-session sends the user to log in and back, and never loops.** This covers every call: a 401 on a plain call, on the event stream or on the heartbeat. Tested in Task 4.
4. **A dropped event stream loses and duplicates nothing.** It resumes from the last `id`; keepalive comments are ignored; `file.streaming` deltas are reassembled per path; a reload rebuilds the same view from replay. Tested in Tasks 4 and 6.
5. **The jobs touch only what they must.**
   - Cleanup ends only sessions whose lease is free and whose last heartbeat is older than `jobs.idleTimeout`.
   - The job endpoint refuses a missing or wrong token in constant time.
   - The service credential reaches no `/api/v1` route.
   - Tested in Task 8.

---

### Task 1: Login proxy and serving the web UI ✅

**Files:**
- Create: `internal/api/login.go`, `internal/api/web.go`, `internal/api/login_test.go`, `internal/api/web_test.go`
- Modify: `internal/cappbackend/client.go` (+ test), `internal/config/config.go` (`Web.Dir`), `cmd/studio/main.go`, `config/studio.example.yaml`, `docs/deployment.md` (§8.11 new)

**Interfaces:**
- Produces: `(*cappbackend.Client).AuthMode(ctx) (string, error)` → `GET /api/v1/auth/mode`; `(*cappbackend.Client).PasswordLogin(ctx, username, password string) (TokenPair, error)` → `POST /api/v1/auth/login`, `type TokenPair struct{ AccessToken string; ExpiresAt time.Time }` (JSON `accessToken`, `expiresAt`).
- Produces: `api.RegisterLogin(srv *Server)` — `GET /api/v1/auth/mode` → `{"mode": …}`; `POST /api/v1/auth/login` `{username, password}` → `{"accessToken", "expiresAt"}`. Both **outside** the identity middleware. Body limit 4 KiB; `Cache-Control: no-store`; capp-backend's error status and code pass through (401 `UNAUTHORIZED`, 503).
- Produces: `api.RegisterWeb(srv *Server, dir string)`, config `web.dir` (default `/opt/studio/web`; empty or missing directory: not served, logged once).

- [ ] **Step 1: Write the failing tests**
  - `TestLoginProxy_PasswordLogin`: alice/pw → 200 `accessToken` and `expiresAt`, no `refreshToken`, `Cache-Control: no-store`. Wrong password → 401 `UNAUTHORIZED`. A 5 KiB body → 413.
  - `TestLoginProxy_NeverLogsPassword`: capture the slog output of a failed login and assert it does not contain the password.
  - `TestLoginProxy_Mode`: answers `{"mode":"openshift"}` with no token.
  - `TestWeb_AssetsAndFallback` (temp dir holding `index.html` and `assets/a.js`):
    - `GET /assets/a.js` → 200 with `Cache-Control: public, max-age=31536000, immutable`.
    - `GET /apps/x` → `index.html` with `Cache-Control: no-cache` and `Content-Security-Policy: frame-ancestors 'none'`.
    - `GET /api/v1/nope` → JSON 404, not the index.
    - `GET /.well-known/x` → 404.
    - `GET /%2e%2e/etc/passwd` → the index or 404, never a file outside `dir`.
    - `POST /apps` → 404.
- [ ] **Step 2: Run them:** `go test ./internal/api/ -run 'LoginProxy|Web_'`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement** the client methods, the routes and `RegisterWeb`, which serves through `http.FS(os.DirFS(dir))` from `Engine.NoRoute`. Wire them in `main.go`.
- [ ] **Step 4: Guide §8.11 "Web UI and login"**: the `web.dir` key; the login is capp-backend's (password in openshift and ldap modes, or a pasted token such as `oc whoami -t`); passthrough mode is unsupported (whoami gives 501).
- [ ] **Step 5: Verify:** `make test-go vet fmt-check`. Expected: PASS.
- [ ] **Step 6: Commit:** `feat(api): login proxy and web UI serving`

### Task 2: The login broker (Go) ✅

**Files:**
- Modify: `internal/adapters/appauth/broker/broker.go`, `internal/ports/deploy.go`, `internal/session/service.go` (`AppAccess`), `cmd/studio/main.go`, `docs/deployment.md` (§7 credential row, §8.9 broker paragraph, new §8.12)
- Create: `internal/adapters/appauth/broker/jwt.go`, `internal/adapters/appauth/broker/broker_test.go`, `internal/api/applogin.go`, `internal/api/applogin_test.go`, `sdk/test/fixtures/broker.json` (generated)

**Interfaces:**
- Produces in `ports`:
  ```go
  // LoginBroker is an AppAuthProvider that logs users in to apps itself (spec D11).
  type LoginBroker interface {
      JWKS() []byte // {"keys":[{kty:"OKP",crv:"Ed25519",x,kid,alg:"EdDSA",use:"sig"}]}
      Issue(user Caller, appID, nonce string, now time.Time) (token string, expires time.Time, err error)
  }
  ```
- **Broker options:** `sessionTTL` (default `12h`, max `24h`). The key comes from `STUDIO_APP_AUTH_KEY` (read through `config.Env`). A missing or non-Ed25519 key makes the factory fail.
- **Key id:** `kid` = the first 16 characters of base64url(sha256(public key)).
- **JWT header:** `{"alg":"EdDSA","typ":"JWT","kid":…}`.
- **JWT claims:** `iss` = publicURL, `aud` = appID, `sub` = username, `groups`, `nonce`, `iat`, `exp` = iat + sessionTTL, and `jti` (16 random bytes, hex).
- Produces in `session`: `(*Service).AppAccess(ctx, appID string) (ports.App, manifest.Auth, error)`. It returns the app from the Store and `spec.auth` from **main's** `rcs-app.yaml`, and answers 404 for an unknown app.
- Produces `api.RegisterAppLogin(srv *Server, svc *session.Service, b ports.LoginBroker)`:
  - `GET /.well-known/jwks.json`: public, `Cache-Control: public, max-age=300`.
  - `POST /api/v1/app-login` `{app, state, return}`, behind identity:
    - **App id:** must look like `<cluster>/<namespace>/<app>`.
    - **`state`:** 22–128 characters of `[A-Za-z0-9_-]`, else 400 `INVALID_STATE`.
    - **`return`:** at most 2 KiB; passed through, because the SDK sanitises it.
    - **Who may log in:** when `allowedUsers` or `allowedGroups` is set, they decide. Otherwise the caller must pass `checkNamespace` for the app's namespace. A refusal is 403 `NOT_ALLOWED`.
    - **200 body:** `{"action":"https://<appHost>/_rcs/auth/callback","fields":{"token":…,"state":…,"return":…}}`, with `Cache-Control: no-store`.
    - **Audit log:** `app login` with app and user, never the token.
- `main.go` registers these routes only when the built AppAuthProvider implements `ports.LoginBroker`.

- [ ] **Step 1: Write the failing tests**
  - `TestIssue_VerifiesAgainstJWKS`: the signature verifies with the public key from `JWKS()`. Claims: `aud` = `c1/ns1/shop`, `sub` = `alice`, `groups` = `["team-a"]`, `nonce`, and `exp-iat` = 43200. The token contains no `.` other than the two separators.
  - `TestNew_KeyRequiredAndEd25519`: a missing key fails; an RSA PEM fails.
  - `TestAppLogin_NamespaceMembersByDefault`: alice can read ns1, so 200 with the action URL `https://shop-ns1.apps.example.com/_rcs/auth/callback`. Bob, whose namespace access is revoked, gets 403 `NOT_ALLOWED`.
  - `TestAppLogin_ListsDecide`: main's manifest says `allowedUsers: [bob]`. Alice, a namespace reader, gets 403; bob, with no namespace access, gets 200.
  - `TestAppLogin_BadInput`: an unknown app is 404; a short state is 400 `INVALID_STATE`; no token is 401.
  - `TestJWKS_Public`: 200 with no token, and one key whose `kid` equals the token's.
  - `TestSDKFixture`: issues a token with a fixed key and `now` = 2026-01-01, `sessionTTL` = 100 years, and nonce `n0nce-for-the-sdk-fixture-0001`. With `-update` it writes `sdk/test/fixtures/broker.json` `{jwks, token, issuer, appId, nonce}`. Without the flag it checks that the committed fixture still verifies.
- [ ] **Step 2: Run them:** `go test ./internal/adapters/appauth/... ./internal/api/ -run 'Issue|New_Key|AppLogin|JWKS|SDKFixture'`. Expected: FAIL.
- [ ] **Step 3: Implement.** In `jwt.go`, `sign(header, claims any, key ed25519.PrivateKey) (string, error)` uses base64url without padding. Then the broker, `AppAccess` and the routes. Generate the fixture with `go test ./internal/adapters/appauth/broker -run TestSDKFixture -update`.
- [ ] **Step 4: Guide updates:**
  - §7: the signing key row (how to make one: `openssl genpkey -algorithm ed25519`; rotation logs every app user out once).
  - §8.12 "App login broker": the flow, who is allowed, `sessionTTL`, and the env var.
  - §8.9: drop "plan 4".
- [ ] **Step 5: Verify:** `make test-go vet fmt-check`. Expected: PASS.
- [ ] **Step 6: Commit:** `feat(broker): login broker for generated apps (JWKS, app-login)`

### Task 3: SDK 0.3.0: form-POST callback with state (R5); the template reloads on 401 ✅

**Files:**
- Modify: `sdk/src/auth.ts`, `sdk/package.json` (`0.3.0`), `sdk/test/auth.test.ts`, `templates/ts-react-hono/web/src/` (its fetch helper; create `web/src/api.ts` if `App.tsx` calls `fetch` directly), `templates/ts-react-hono/test/` (+ test), `templates/ts-react-hono/AGENTS.md` (use `api()` for every `/api` call), `Dockerfile` and guide (`SDK_VERSION=0.3.0`), `docs/deployment.md` §8.1
- Test: `sdk/test/auth.test.ts`, `sdk/test/broker-fixture.test.ts`

**Interfaces:**
- **State cookie:** `rcs_login_state` = 32 random bytes, base64url. It is `HttpOnly; Secure; SameSite=None; Path=/_rcs/auth/callback; Max-Age=600`; in development it is `SameSite=Lax` and not `Secure`.
- **Redirect to login:** `${RCS_AUTH_LOGIN_URL}?app=<id>&return=<path>&state=<state>`.
- **Callback:** `POST /_rcs/auth/callback`, `application/x-www-form-urlencoded` fields `token`, `state`, `return`.
  - It requires: the cookie present, the cookie equal to the form's `state` (constant-time), and the token's `nonce` claim equal to that state.
  - On success it sets `rcs_session` (`HttpOnly; Secure; SameSite=Lax; Path=/; Max-Age = exp − now`), clears the state cookie, and redirects 303 to `safeReturn(return)`.
  - `GET` answers 405.
- **Template:** `api(path: string, init?: RequestInit): Promise<Response>`. On a 401 it reloads the page once. A `sessionStorage` key `rcs.reloadedAt` blocks a second reload within 10 s, so it never loops.

- [x] **Step 1: Write the failing tests** (Vitest)
  - `redirects to login with a state and sets the state cookie`
  - `accepts a POSTed token whose nonce matches the state cookie`
  - `refuses a callback without the state cookie / with another state / with a token for another nonce` (three cases, each 401)
  - `refuses GET on the callback` (405)
  - `keeps the session until the token expires` (`Max-Age`)
  - `refuses a token for another app`
  - `verifies a token issued by studio's broker`: reads `test/fixtures/broker.json`, uses `createLocalJWKSet`, and expects `currentUser` to be `alice`.
  - Template: `reloads once on 401 and not again within 10 s`.
- [x] **Step 2: Run them:** `npm test -w sdk && npm test -w templates/ts-react-hono`. Expected: FAIL.
- [x] **Step 3: Implement** in `auth.ts` and the template helper. Bump to `0.3.0`.
- [x] **Step 4: Guide updates:** §8.1 (the callback is a POST; the two cookies); §4.1 and §4.4 (`SDK_VERSION=0.3.0`); plan 2's R5 marked resolved in this plan's record.
- [x] **Step 5: Verify:** `npm test && npm run typecheck`. Expected: PASS.
- [x] **Step 6: Commit:** `feat(sdk): app login callback by form POST with state; 0.3.0`

### Task 4: Web UI foundation: workspace, API client, event stream, login pages ✅

**Files:**
- Create:
  - `web/package.json` (`@rcs/studio-web`, private; scripts `dev`, `build`, `test`, `typecheck`), `web/index.html`, `web/vite.config.ts` (dev proxy `/api`, `/.well-known` → `http://localhost:8080`), `web/tsconfig.json`, `web/src/main.tsx`, `web/src/App.tsx` (routes), `web/src/index.css` (Tailwind)
  - `web/src/api/auth.ts`, `web/src/api/client.ts`, `web/src/api/events.ts`
  - `web/src/pages/LoginPage.tsx`, `web/src/pages/AppLoginPage.tsx`
  - Tests: `web/test/client.test.ts`, `web/test/events.test.ts`, `web/test/AppLoginPage.test.tsx`, `web/test/LoginPage.test.tsx`
- Modify: root `package.json` (`workspaces` + `"web"`), `.gitignore` (`web/dist`)

**Interfaces:**
- **Token store** (`auth.ts`):
  - `getToken(): string | null` returns null when expired;
  - `setToken(token: string, expiresAt: string): void`;
  - `clearToken(): void`;
  - storage: `localStorage` key `studio.auth` = `{token, expiresAt}`. A pasted token, which has no known expiry, gets 8 hours.
- **API client** (`client.ts`):
  - `class ApiError extends Error { status: number; code: string; details: Record<string, unknown> }`;
  - `api<T>(path: string, init?: RequestInit & { json?: unknown }): Promise<T>` sends `Authorization: Bearer`;
  - on a 401 it clears the token and navigates to `/login?next=<current path+query>`, once;
  - a 204 resolves `undefined`.
- **Event stream** (`events.ts`):
  - `parseSSE(buffer: string): { events: SSEEvent[]; rest: string }`, with `type SSEEvent = { id?: string; event: string; data: string }`; comments (lines starting `:`) are ignored;
  - `openEvents(sessionId: string, h: { after?: number; onEvent(e: StudioEvent): void; onStatus?(s: "open" | "reconnecting" | "ended"): void }): () => void` uses `fetch` and a `ReadableStream` reader (EventSource cannot send the header);
  - it resumes with `Last-Event-ID` from the last persisted `seq` and reconnects with backoff (1 s doubling, max 15 s);
  - on a 401 it goes to login; on a 403 or 404 it stops (`ended`).
  - `type StudioEvent = { seq: number; type: string; at: string; data: any }` (transient events have `seq` 0).
- **Pages:**
  - `LoginPage`: mode from `/api/v1/auth/mode`; a username/password form plus "use a token"; afterwards it goes to `next` (same-origin paths only).
  - `AppLoginPage` (`/app-login?app&return&state`): without a token, it goes to login and back. With one it calls `POST /api/v1/app-login`, builds a hidden `<form method="POST" action={action}>` with the three fields and submits it. On a 403 it shows "You are not allowed to use this app".

- [x] **Step 1: Write the failing tests**
  - `client`: `sends the bearer token`; `401 clears the token and redirects to login with next`; `error bodies become ApiError with code and details`.
  - `events`:
    - `parses id, event and data across chunk boundaries`;
    - `ignores keepalive comments`;
    - `reconnects with Last-Event-ID of the last persisted event` (fake fetch: the first stream ends after seq 3, so the second request carries `Last-Event-ID: 3`, and no event is delivered twice);
    - `stops on 404`.
  - `AppLoginPage`: `posts a form with token, state and return to the action`; `no token goes to login and back`; `403 shows not allowed`.
  - `LoginPage`: `logs in and returns to next`; `refuses an absolute next`.
- [x] **Step 2: Run them:** `npm install && npm test -w web`. Expected: FAIL.
- [x] **Step 3: Implement** the foundation and the two pages.
- [x] **Step 4: Verify:** `npm test && npm run typecheck && npm run build -w web`. Expected: PASS, and `web/dist/index.html` exists.
- [x] **Step 5: Commit:** `feat(web): UI foundation, API client, event stream, login pages`

### Task 5: Web UI: namespaces, apps, prerequisites, publishing ✅

**Files:**
- Create: `web/src/pages/HomePage.tsx` (route `/`, `/c/:cluster/ns/:namespace`), `web/src/pages/AppPage.tsx` (`/c/:cluster/ns/:namespace/apps/:app`), `web/src/components/{NewAppDialog,PrereqBanner,PublishList}.tsx`, `web/src/hooks/usePublishes.ts`, tests `web/test/{HomePage,AppPage,usePublishes}.test.tsx`

**Interfaces:**
- **Plan 3 routes it consumes:**
  - `GET /api/v1/clusters`; `GET …/namespaces`; `GET|POST …/apps`; `GET …/apps/:app`;
  - `GET|POST …/prerequisites[/fix]`;
  - `POST …/apps/:app/{publish,sync,sessions}`; `GET …/apps/:app/publishes[/:id]`.
- `usePublishes(cluster, ns, app)` lists the publishes and polls each `building` or `deploying` one every 5 s. Polling stops at `live`, `failed` or `superseded`.
- **"Open editor"** starts or rejoins the session and navigates to `/sessions/:id`. A `409 LOCKED` shows "<owner> is editing until <time>".
- **Error codes** each get a plain message: `EDIT_FORBIDDEN`, `NAME_TAKEN`, `INVALID_NAME`, `PREREQUISITES_MISSING`, `MAIN_CONFLICT`, `UNRESOLVED_CONFLICTS`, `INVALID_APP`.

- [x] **Step 1: Write the failing tests**
  - `HomePage`: `choosing a namespace lists its apps`; `creating an app shows its warnings`; `EDIT_FORBIDDEN on create explains the user can only read`.
  - `PrereqBanner`: `missing items offer Fix and refresh after it`.
  - `usePublishes` (fake timers): `polls until live and then stops`; `superseded stops polling`.
  - `AppPage`: `LOCKED shows the owner`; `publish error codes become messages`.
- [x] **Step 2: Run them:** `npm test -w web`. Expected: FAIL.
- [x] **Step 3: Implement.**
- [x] **Step 4: Verify:** `npm test && npm run typecheck`. Expected: PASS.
- [x] **Step 5: Commit:** `feat(web): namespaces, apps, prerequisites and publishing`

### Task 6: Web UI: the editor (chat, files, live preview) ✅

**Files:**
- Create: `web/src/pages/SessionPage.tsx` (`/sessions/:id`), `web/src/session/reducer.ts`, `web/src/session/reasons.ts`, `web/src/hooks/{useHeartbeat,useSessionEvents}.ts`, `web/src/components/{ChatPane,FilesPane,PreviewPane}.tsx`, tests `web/test/{reducer,SessionPage,useHeartbeat}.test.ts(x)`

**Interfaces:**
- `type SessionView = { rounds: RoundView[]; files: Record<string, { streaming?: string; written: boolean }>; selected?: string; checks: Record<string, "running" | "passed" | "failed">; ended?: string; logs: string[] }`.
- **`sessionReducer(view: SessionView, e: StudioEvent): SessionView`** is a pure function:
  - **Events it handles:** `session.started`, `session.conflict`, `round.started`, `tool.call`, `tool.error`, `file.streaming`, `file.written`, `check.started`, `check.finished`, `round.committed`, `round.failed`, `round.cancelled`, `workspace.restored`, `session.ended` and `preview.log`.
  - `file.streaming` appends `data.delta` to that path's content.
  - `preview.log` keeps the last 500 lines.
  - Unknown types are ignored.
- `reasons.ts` maps every plan 3 reason code (`step_limit`, `checks_failed`, `model_error`, `auth_expired`, `draft_moved`, `workspace_error`, `cancelled`, `interrupted`, `internal_error`) to a sentence and what to do next.
- **`useHeartbeat(id)`** posts every 30 s. A `409 LOCKED` makes the page read-only, with "<owner> took this app over".
- **Panes** (spec D7):
  - Chat: the request box is disabled while a round runs, and there is a Cancel button.
  - Files: a tree of `GET …/files`, refreshed on `file.written`; the viewer shows streaming content while it arrives, then `GET …/files/*path`.
  - Live app: an iframe from `POST …/preview-link`, with a "new link" button.
- Header: Publish (as in Task 5), End session (`DELETE`), and a link to the GitLab project.

- [x] **Step 1: Write the failing tests**
  - `reducer`:
    - `streams a file from deltas and marks it written`;
    - `a replay after reload rebuilds the same view` (applying the event list twice from empty gives equal views);
    - `round.failed shows the reason text`;
    - `unknown events change nothing`.
  - `useHeartbeat`: `LOCKED makes the session read-only`.
  - `SessionPage`: `sending disables the box until the round ends`; `the preview iframe uses the link`.
- [x] **Step 2: Run them:** `npm test -w web`. Expected: FAIL.
- [x] **Step 3: Implement.**
- [x] **Step 4: Verify:** `npm test && npm run typecheck && npm run build -w web`. Expected: PASS.
- [x] **Step 5: Commit:** `feat(web): editor with chat, files and live preview`

### Task 7: The studio image carries the UI ✅

**Files:**
- Modify: `Dockerfile` (new `web` stage), `.dockerignore`, `docs/deployment.md` (§4.4, §8.10, §9 step 6)

**Interfaces:**
- New stage `FROM ${NODE_IMAGE} AS web`:
  - copy `package.json`, `package-lock.json`, `web/`, `sdk/package.json` and `templates/ts-react-hono/package.json`, so npm sees the workspaces;
  - run `npm ci --workspace web --include-workspace-root=false --ignore-scripts` against `NPM_REGISTRY`, then `npm run build -w web`;
  - the runtime stage copies `web/dist` to `/opt/studio/web`.

- [x] **Step 1: Build the stage's commands outside Docker in a clean copy** (as plan 3 Task 15). Run the binary with `web.dir` pointing at `web/dist`. Expected: `GET /` returns the index, and `/assets/*` files are served.
- [x] **Step 2: Build the image if a Docker daemon is available** (`docker build --build-arg SDK_VERSION=0.3.0 …`) and run the §4.4 smoke test, which now also checks `GET /`. If no daemon is available, ledger that the image build was not run.
- [x] **Step 3: Guide updates:** §4.4 (stages, smoke test) and §9 (the UI replaces the curl procedure as step 1; keep the curl version as the reference).
- [x] **Step 4: Verify:** all four suites. Expected: PASS.
- [x] **Step 5: Commit:** `feat(deploy): studio image serves the web UI`

### Task 8: Background jobs in studio (service credential, three jobs, job endpoint) ✅

**Files:**
- Create: `internal/jobs/credential.go`, `internal/jobs/jobs.go`, `internal/jobs/jobs_test.go`, `internal/api/jobs.go`, `internal/api/jobs_test.go`
- Modify:
  - `internal/ports/store.go` and `internal/adapters/store/sqlite/sqlite.go` (+ tests): `StaleSessions`, `AllApps`, `UnfinishedPublishes`;
  - `internal/session/service.go`: `ExpireSession`;
  - `internal/config/config.go` (`Jobs`), `cmd/studio/main.go`, `config/studio.example.yaml`, `docs/deployment.md` (§8.13 new; §8.6 and §8.8 abandoned-workspace text).

**Interfaces:**
- **Config:** `jobs: { idleTimeout: 15m, serviceUser: "" }`. The job endpoint exists only when `STUDIO_JOBS_TOKEN` is set. The credential is `STUDIO_SERVICE_TOKEN`, or else `serviceUser` + `STUDIO_SERVICE_PASSWORD`; if neither is set and the token is, startup fails.
- **Store:**
  - `StaleSessions(ctx, lastSeenBefore time.Time) ([]ports.Session, error)`: status `starting` or `active`;
  - `AllApps(ctx) ([]ports.App, error)`;
  - `UnfinishedPublishes(ctx) ([]ports.Publish, error)`: phase `building` or `deploying`.
- **Service credential:** `jobs.Credential` interface `{ Caller(ctx) (ports.Caller, error) }`.
  - `StaticToken(token, backend)` resolves the identity once through whoami.
  - `PasswordLogin(user, password, backend)` logs in through `PasswordLogin` and logs in again 1 minute before `expiresAt`.
- **Session:** `(*Service).ExpireSession(ctx, svc ports.Caller, s ports.Session, now time.Time) (bool, error)`.
  - It does nothing while the session's lease is unexpired.
  - Otherwise it stops the session's round, deletes the workspace with `Preview.Destroy` as `svc`, marks the session ended, releases the lock, and emits `session.ended {reason: "expired"}`.
- **Runner:** `jobs.Runner{Sessions, Store, Access ports.AccessSync, Credential, IdleTimeout, Now}` with `Run(ctx, name string) (Report, error)`, where `Report{Job string; Done, Skipped, Failed int; Errors []string}`. The jobs:
  - `workspace-cleanup`: `ExpireSession` for each of `StaleSessions(now − idleTimeout)`;
  - `access-sync`: `Access.Sync(svc, app.Ref())` per app;
  - `publish-tracking`: `PublishStatus(svc, appID, id)` per unfinished publish.
- **API:** `POST /internal/jobs/:name`, outside `/api/v1`.
  - Answers: 401 without `Authorization: Bearer <STUDIO_JOBS_TOKEN>` (compared with `subtle.ConstantTimeCompare`); 404 for an unknown job; 409 while the same job runs; 200 with the `Report`.
  - Each run is capped at 4 minutes.

- [x] **Step 1: Write the failing tests**
  - `TestWorkspaceCleanup_ExpiresOnlyStale`: three sessions.
    - Last heartbeat 20 min ago, lease expired: destroyed as the service caller, then `ended`, `session.ended` reason `expired`, lock free.
    - Last heartbeat 20 min ago, lease held by a newer heartbeat: untouched.
    - Fresh: untouched.
  - `TestAccessSync_EveryAppAsService`: each app is synced with the service caller, never a user's.
  - `TestPublishTracking_AdvancesUnfinished`.
  - `TestPasswordLogin_RelogsBeforeExpiry`.
  - `TestJobsEndpoint`:
    - no token → 401; wrong token → 401; unknown job → 404;
    - a concurrent run → 409; success → 200 with the report;
    - the route is absent when `STUDIO_JOBS_TOKEN` is empty;
    - `GET /api/v1/me` with the jobs token → 401 (the token is not a capp-backend token).
  - Store: `TestStaleSessionsAndUnfinished`.
- [x] **Step 2: Run them:** `go test ./internal/jobs/ ./internal/api/ ./internal/adapters/store/... -run 'Cleanup|AccessSync_Every|PublishTracking|PasswordLogin_Relogs|JobsEndpoint|StaleSessions'`. Expected: FAIL.
- [x] **Step 3: Implement** and wire in `main.go`.
- [x] **Step 4: Guide §8.13 "Background jobs"** covers:
  - the jobs and what each does;
  - the service credential: a ServiceAccount token in openshift mode, or an LDAP service user and password;
  - the RBAC it needs:
    - Kubernetes authorization mode: get, list and delete on Capps; delete on Secrets; get on ImageBuilds; get on namespaces and RoleBindings;
    - backend-policy mode: a policy subject with only those verbs;
  - that the interactive API never uses it.

  Also fix §8.6 and §8.8: abandoned workspaces are now deleted after `idleTimeout`.
- [x] **Step 5: Verify:** `make test-go vet fmt-check`. Expected: PASS.
- [x] **Step 6: Commit:** `feat(jobs): workspace cleanup, access sync and publish tracking with studio's service credential`

### Task 9: The jobs as a cron cfunc function (chart) ✅

**Files:**
- Create: `deploy/helm/studio/files/jobs.js`, `deploy/helm/studio/files/jobs.test.mjs` (run with `node --test`), `deploy/helm/studio/templates/jobs.yaml`, `deploy/helm/studio/templates/jobs-rbac.yaml`
- Modify: `deploy/helm/studio/values.yaml`, `deploy/helm/studio/templates/_helpers.tpl` (env `STUDIO_JOBS_TOKEN` and `STUDIO_SERVICE_TOKEN` from Secrets when `jobs.enabled`), `scripts/check-helm.sh` (render with `jobs.enabled=true`; run the node test), `docs/deployment.md` (§8.13, §2 Fission row, §10)

**Interfaces:**
- **`jobs.js`** is a Fission Node v2 handler, `module.exports = async function (context)`. It uses no packages (Node ≥ 20 `fetch`).
  - The job name is `context.request.headers["x-fission-timer-name"]` with the `studio-jobs-` prefix removed.
  - The URL comes from `/configs/<ns>/studio-jobs/url` and the token from `/secrets/<ns>/studio-jobs-token/STUDIO_JOBS_TOKEN`; it finds both with a glob over `/configs/*` and `/secrets/*`. A root override is allowed for tests.
  - It POSTs to `<url>/internal/jobs/<name>` and returns `{status, body}` with the response's status.
- **`values.yaml`:**
  ```yaml
  jobs:
    enabled: false
    existingSecret: studio-jobs-token   # key STUDIO_JOBS_TOKEN; studio and the function both read it
    fission: { image: "", poolSize: 1 }  # a Fission v2 Node (>= 20) environment image, mirrored
    schedules: { workspaceCleanup: "*/5 * * * *", accessSync: "17 * * * *", publishTracking: "*/2 * * * *" }
    serviceAccount: { create: true, name: studio-jobs }
    rbac: { create: true }
  config:
    jobs: { idleTimeout: 15m }
  ```
- **`jobs.yaml`** (when `jobs.enabled`):
  - ConfigMap `studio-jobs` (`url: http://<fullname>.<ns>.svc`);
  - `fission.io/v1` Environment `studio-jobs` (version 3, `poolsize`, the image);
  - Package `studio-jobs` (`deployment.type: literal`, `literal: {{ .Files.Get "files/jobs.js" | b64enc }}`);
  - Function `studio-jobs` (environment and package refs, `secrets: [studio-jobs-token]`, `configmaps: [studio-jobs]`, `InvokeStrategy` poolmgr);
  - three TimeTriggers `studio-jobs-<job>` (`cron`, `functionref`);
  - and **no HTTPTrigger**, so the function is not reachable from outside.
- **`jobs-rbac.yaml`:** ServiceAccount `studio-jobs`; a `kubernetes.io/service-account-token` Secret `studio-jobs-sa-token` (studio's `STUDIO_SERVICE_TOKEN`); ClusterRole `studio-jobs` with the §8.13 verbs; a ClusterRoleBinding.

- [x] **Step 1: Write the failing tests**
  - `jobs.test.mjs`:
    - `posts the timer's job with the mounted token` (temp dirs for the mounts, plus a local HTTP server);
    - `an unknown timer name is a 400 without a call`;
    - `a missing token file is a 500 without a call`.
  - `check-helm.sh` with `jobs.enabled=true`: it renders the Environment, Package, Function, three TimeTriggers, no HTTPTrigger, the RBAC objects, and studio's two env vars.
- [x] **Step 2: Run them:** `node --test deploy/helm/studio/files/ && scripts/check-helm.sh`. Expected: FAIL.
- [x] **Step 3: Implement.**
- [x] **Step 4: Guide updates:**
  - §8.13 install: label studio's namespace `fission.io/enabled=true` under Fission's dynamic tenancy; create `studio-jobs-token`; set `jobs.fission.image`.
  - §2: Fission is needed for jobs too.
  - §10 rows: a job answers 401; jobs never run (no namespace label).
  - All marked **to verify on first deployment**.
- [x] **Step 5: Verify:** all four suites. Expected: PASS.
- [x] **Step 6: Commit:** `feat(deploy): background jobs as a cron cfunc function`

### Task 10: A takeover gives the preview the new owner's identity ✅

**Files:**
- Modify: `workspace/src/` (agent route `GET /_ws/info` → `{previewUser, previewGroups}`) + workspace test, `internal/adapters/preview/workspacecapp/provider.go` (+ agent client `Info`) + test, `docs/deployment.md` (§4.2 table, §8.6)

**Interfaces:**
- `GET /_ws/info` (Bearer `WORKSPACE_TOKEN`) → `{"previewUser": …, "previewGroups": […]}`, read from its env.
- `Provider.Ensure`:
  - when the Capp exists and its `RCS_PREVIEW_USER` env differs from `spec.Owner.Username`, it updates the Capp with the new identity;
  - `waitReady` then also waits until `/_ws/info` reports the new user (the old revision keeps answering until Knative switches);
  - the timeout error says "the workspace did not restart for <user>".

- [x] **Step 1: Write the failing tests**
  - workspace: `GET /_ws/info reports the preview identity` (and 401 without the token).
  - provider: `TestEnsure_NewOwnerUpdatesIdentityAndWaits`: the fake backend's Capp has alice's env and bob ensures it; expect a PUT whose env holds bob, and `waitReady` polls `/_ws/info` until it says bob.
- [x] **Step 2: Run them:** `npm test -w workspace && go test ./internal/adapters/preview/...`. Expected: FAIL.
- [x] **Step 3: Implement.**
- [x] **Step 4: Verify:** all four suites. Expected: PASS.
- [x] **Step 5: Commit:** `fix(preview): a taken-over workspace runs as its new owner`

### Task 11: Plan 3's deferred minors ✅

**Files:**
- Modify: `internal/agent/agent.go`, `internal/agent/tools.go`, `internal/adapters/model/openai/openai.go`, `internal/adapters/git/gitlab/repo.go`, `internal/config/config.go`, `internal/api/sessions.go`, `internal/api/apps.go`, `docs/deployment.md` (§8.6), and their tests.

Each line below is one test written first, then the fix:
- [x] `TestReadGenerated_RefusesUncleanListedPaths`: `functions/../dist/index.js` from the workspace list is ignored.
- [x] `TestStream_LengthFinishTellsTheModel`: `finish_reason: "length"` gives the model "your reply was cut at maxTokens; write smaller files", not a JSON error.
- [x] `TestRound_WallClockLimit`: `agent.maxRoundDuration` (default 20m) ends the round `step_limit`.
- [x] `TestStreaming_RefusedPathNotStreamed`: no `file.streaming` events for a path `Writable` refuses.
- [x] `TestCommit_UnchangedTreeIsNoCommit`: an overlay equal to the base gives no new commit, and the round ends committed with an empty sha.
- [x] `TestLoad_UnknownKeyRefused`: an unknown key in the YAML config fails startup and names the key.
- [x] `TestMessages_BodyLimit`: a 2 MiB POST to `/messages` or `/apps` answers 413 before being read whole.
- [x] `TestEndedSession_ReleasesResources`: ending a session (and `ExpireSession`) stops its log goroutine and drops its cached tree.
- [x] Commit: `fix: plan 3 deferred minors`

---

## Rulings made while planning

- **One image serves the UI** (Task 1, 7). This needs one origin: no CORS, and `/app-login` and the JWKS live under `publicURL` as plan 3's broker env already says. *Cost if wrong:* a team that wants the UI on a CDN adds a second origin and CORS later.
- **R5 is resolved by form POST plus a state cookie, with the broker token as the app session** (12h), not an SDK-minted session. *Done in Task 3 (SDK 0.3.0).* This needs no new per-app secret and keeps the runtime Secret unchanged. *Cost if wrong:* access removed from a user lasts until their token expires (at most `sessionTTL`), and rotating the signing key logs every app user out.
- **The `/app-login` access rule:** `rcs-app.yaml`'s lists decide when present (they may widen beyond the namespace, as D11 allows); otherwise namespace read access, checked as the user. *Cost if wrong:* an app with lists admits a listed user who has lost namespace access.
- **Jobs run in studio and are triggered by one Fission function** (Task 8, 9). The work needs studio's Store, so the function is only a scheduler that carries a shared token, and studio uses the service credential (D14). *Cost if wrong:* a cluster without Fission has no background jobs; a CronJob running `curl` is a drop-in alternative (documented).
- **The chart writes Fission objects directly** for the jobs function (Environment, Package, Function, TimeTriggers), because cfunc functions load code from a GitLab repository and studio's namespace has none. *Cost if wrong:* the objects bypass capp-backend's cfunc checks; their fields are verified on first deployment.
- **The takeover fix keeps the workspace** and updates its identity (Task 10) instead of deleting and recreating it, because a deleted Capp blocks a create of the same name until it is gone. *Cost if wrong:* the new owner sees the old preview data in `.data/` (throwaway preview data).
- **Plan 3's deferred minors are a task here** (Task 11) rather than left open, because Task 8's cleanup job and the UI rely on two of them (ended sessions release resources; body limits).


---

## Execution record

### Rulings made during execution

Each is a decision taken without asking, with what it costs if wrong. Prefixes name the task or the final review.

- Task 1: added TestWeb_MissingDirNotServed and a 404 for missing /assets/ files (beyond the brief) — a missing hashed asset must not get index.html (the browser would run HTML as JS) — cost if wrong: none
- Task 2: the chart requires STUDIO_APP_AUTH_KEY (added to existingSecret's keys and check-helm) — the default appAuth driver is broker, which now refuses to start without it — cost if wrong: an install with another appAuth driver must still provide the key.
- Task 2: broker.New(publicURL, key, ttl) + ParseKey + sessionTTL (plan named only the factory) — testable without env — cost if wrong: none.
- Task 2: app id with an unknown cluster answers 404 NOT_FOUND; a malformed id 400 INVALID_REQUEST — plan named only the unknown-app 404 — cost if wrong: none.
- Task 3: session cookie Max-Age capped at 400 days (brief: exp − now) — Hono throws past 400 days and the Go fixture's token expires in 2125, so the callback answered 500 — cost if wrong: none (browsers cap at 400 days anyway).
- Task 3: the callback also refuses a token without a nonce and a form without state (401), and a malformed form 400; non-POST methods all get 405 with Allow: POST — the brief named GET only — cost if wrong: none.
- Task 3: App.tsx keeps a typed json<T>() wrapper over the new api() (Response-returning per the interface); AGENTS.md rule 6 says call /api only through api() and keep web/src/api.ts — cost if wrong: none.
- Task 3: root package-lock.json workspace version bumped 0.1.0→0.3.0 (was already stale) — cost if wrong: none.
- Task 4: .gitignore unchanged — the existing `dist/` rule already ignores web/dist — cost if wrong: none.
- Task 4: added src/api/nav.ts (assign/here) so tests replace full-page navigation; auth.ts holds safeNext/loginPath/sendToLogin (one redirect per page load; reset by setToken) — cost if wrong: none.
- Task 4: client.ts also exports request() (no token, no 401 redirect) for the login calls, so a wrong password shows an error instead of redirecting — cost if wrong: none.
- Task 4: LoginPage shows the password form only in capp-backend modes openshift and ldap (guide §8.11), token-only otherwise; a pasted token is checked with GET /api/v1/me before it is stored — cost if wrong: a mode with password login but another name shows only the token form.
- Task 4: the event stream's 403/404 end it; other non-2xx and drops reconnect; the backoff resets to 1 s after a successful open — cost if wrong: a server that ends streams at once is retried every second.
- Task 4: guide §3.2 count (155→211) and §4.1 test counts updated in this commit (global constraint: guide in the same commit) — cost if wrong: none.
- Task 5: added src/api/types.ts, src/lib/messages.ts (explain(): one plain message per error code, LOCKED and ROUND_RUNNING too) and components/Shell.tsx (header with user and log out) beyond the brief's file list — shared by Tasks 5–6 — cost if wrong: none.
- Task 5: AppPage also offers "Sync from main" (POST …/sync), and App.tsx wraps the namespace/app routes in RequireLogin — the brief lists sync among the consumed routes — cost if wrong: none.
- Task 5: the PrereqBanner test lives in HomePage.test.tsx (the brief lists it under HomePage's tests, no file of its own) — cost if wrong: none.
- Task 6: the reducer also handles model.text (transient; streams the model's words into the running round) — the brief's list omits it but plan 3 emits it and spec D7 shows every model token — cost if wrong: none (a replay rebuilds everything else; the streamed text is not replayed).
- Task 6: plan 3 reports a cancel as round.failed with reason "cancelled"; the reducer shows that as status cancelled (round.cancelled is handled too) — cost if wrong: none.
- Task 6: SessionView gains conflicts (session.conflict files) and seq (last persisted seq applied; a persisted event at or below it is ignored, so a reconnect or a StrictMode double-open never duplicates rounds) — cost if wrong: none.
- Task 6: checks reset at each round.started (the panel shows the current round's checks); the viewer follows the file most recently started streaming; session.ended marks a still-running round interrupted; workspace.restored adds a "[studio]" line to the logs — cost if wrong: none.
- Task 6: client.ts refactored around one send(); apiText() added for GET …/files/*path (octet-stream) — cost if wrong: none.
- Task 6: the heartbeat also posts once at mount (then every 30 s) so a reload keeps the lease; it stops after LOCKED or session end — cost if wrong: none.
- Task 6: added SessionPage test "a taken-over session is read-only" (session.ended taken_over) and useHeartbeat test "posts every 30 s" beyond the brief — cost if wrong: none.
- Task 7: user asked to serve the UI with Caddy like capp-frontend, then (after the trade-off: Caddy would need a second image/component and a reverse proxy for /api and /.well-known to keep one origin) chose to keep the Go binary serving it — cost if wrong: none.
- Task 7: .dockerignore also excludes /studio (a 46 MB locally built binary at the repo root that was entering the build context) — cost if wrong: none.
- Task 7: §4.4 smoke test now sets STUDIO_APP_AUTH_KEY (Task 2 made it required; the old smoke test would not start) and checks GET / — cost if wrong: none.
- Task 7: the chart's Capp mode refuses a config.publicURL other than https://<capp.hostname> (the Capp route is studio's only address; apps are sent to publicURL/app-login) — check-helm RED→GREEN — cost if wrong: a deployment fronting the Capp with another hostname must change the guard.
- After Task 7: Task 9's jobs ConfigMap url http://<fullname>.<ns>.svc stays as planned — Knative creates a cluster-local Service named after the Capp's ksvc and accepts <name>.<ns>.svc as a host — cost if wrong: jobs get 404 from the cluster-local gateway; to verify on first deployment.
- Task 8: ExpireSession takes the app's lease under its own holder (studio-expire-<id>) before deleting anything; a stale session whose app another session now holds is ended WITHOUT deleting the workspace (one workspace per app: it is the new session's) — added TestWorkspaceCleanup_SessionThatLostItsAppKeepsTheWorkspace — cost if wrong: none.
- Task 8: a workspace Destroy failure leaves the session as it is (reported Failed) so the next run retries — cost if wrong: none.
- Task 8: StaleSessions filters LastSeen in Go, not SQL — RFC3339Nano text with trimmed fractions does not sort as time (".5Z" < "Z"); tested — cost if wrong: none.
- Task 8: jobs.idleTimeout must be >= 2m (the lease) — config validation — cost if wrong: none.
- Task 8: "409 while the same job runs" lives in the API (per-name flag, code JOB_RUNNING); the run uses context.WithoutCancel + 4 min cap so a scheduler that gives up does not cut a run short; Run's credential error → 500 JOB_FAILED — cost if wrong: none.
- Task 8: portstest fakes record callers (Preview.DestroyedBy, AccessSync.Callers) for the "as service, never a user" tests; added jobs tests for FromEnv, StaticToken once, wrong password, unknown job, credential failure, access-sync failure counted — cost if wrong: none.
- Task 8: guide §7 gains rows for the jobs token and the service credential; config/studio.example.yaml gains jobs; chart values for jobs come with Task 9 — cost if wrong: none.
- Added task (mock backend): dev:mock runs the mock as a Vite dev-server middleware (one process, no new dependency such as concurrently); npm run mock is the standalone node:http server on :8080 that the existing Vite proxy already targets — cost if wrong: none.
- Added task (mock backend): the mock is TypeScript run by Node 24's native type stripping (tsconfig gains allowImportingTsExtensions and includes mock-server/) instead of capp-frontend's plain JS — the UI's types (App, Session, Publish) are shared and typechecked — cost if wrong: a Node < 22.18 can't run npm run mock; engines already say >=24.
- Added task (mock backend): capp-backend-shaped routes (auth mode/login, me, clusters, namespaces) sit in mock-server/backend.ts with no studio concepts, for the future shared mock; studio.ts imports only CLUSTER and namespace() from it — cost if wrong: none.
- Added task (mock backend): preview and app-login callbacks point at placeholder pages under /__mock/ (no workspace or app exists) — cost if wrong: none.
- Task 9: `node --test deploy/helm/studio/files/` cannot work on Node 24 (a directory argument is run as a file); check-helm runs `node --test files/jobs.test.mjs` — cost if wrong: none.
- Task 9: files/package.json {"type":"commonjs"} so the local test loads jobs.js as Fission's Node env does (the repo root is "type":"module"); .helmignore keeps it and the test out of the chart package — cost if wrong: none.
- Task 9: jobs.js accepts only the three known job names after the studio-jobs- prefix (400 otherwise, so a stray timer name can't build a path); a fetch error answers 502; the token never appears in the answer or logs (tested) — cost if wrong: none.
- Task 9: added jobs.url (empty = http://<fullname>.<ns>.svc) because the Knative cluster-local address is to verify on first deployment — cost if wrong: one unused value.
- Task 9: ClusterRole/Binding are named studio-jobs-<namespace> (not studio-jobs) so two releases in different namespaces don't collide; rolebindings get+list; ImageBuild group build.dana.io (guide §5.3) — cost if wrong: RBAC names differ from the brief.
- Task 9: STUDIO_SERVICE_TOKEN always reads Secret studio-jobs-sa-token key token; with serviceAccount.create false the operator creates it (documented, incl. the LDAP-only capp-backend path via config.jobs.serviceUser) — cost if wrong: none.
- Task 9: jobs.enabled without jobs.fission.image fails the render (required), tested in check-helm; Function functionTimeout 300 > studio's 4-min run cap; TimeTrigger method POST — Fission object shapes are to verify on first deployment — cost if wrong: Fission rejects a field and the install needs a template fix.
- Task 10: the agent takes its identity from AgentOptions.identity, defaulting to RCS_PREVIEW_USER/RCS_PREVIEW_GROUPS from its env (the test injects it) — cost if wrong: none.
- Task 10: the update PUTs the full cappRequest (capp-backend's PUT replaces the spec), so a takeover also moves the workspace to the configured image and size; documented in §8.6 — cost if wrong: a takeover restarts on a newer image, which is the intent anyway.
- Task 10: /_ws/info is polled only after an update; an unchanged workspace still probes /_ws/files, so workspaces on older images keep working until taken over. Guide says to roll out the workspace image first — cost if wrong: a takeover of an old-image workspace times out until it is deleted.
- Task 10: TestEnsure_ReusesExisting's fixture gained alice's RCS_PREVIEW_USER (a real workspace Capp always has it; without it the Capp would now count as another owner's) and asserts no PUT; added TestEnsure_NewOwnerTimesOutWithReason — cost if wrong: none.
- Task 10: the readiness timeout reason now keeps its lead ("no answer from <url>" / "the workspace did not restart for <user>") and appends the Ready condition message instead of replacing it — cost if wrong: a longer message.
- Task 11: TestEndedSession_ReleasesResources passed before any Task 11 change — Task 8's ExpireSession already calls stopSession (EndSession always did); kept as a regression test (portstest Agent gained LogStreams). A round that commits after its session ended can still re-cache the tree (cacheTree has no ended check) — left as is — cost if wrong: one tree held until process restart per such race.
- Task 11: TestRound_UnchangedTreeCommitsNothing first passed vacuously (the agent skips identical writes, so the overlay stayed empty); rewritten to change a file and change it back in one round, then RED→GREEN. Git.Commit (port doc, gitlab, portstest) returns base without committing when the tree is unchanged; the session clears the overlay and reports sha "" — cost if wrong: none.
- Task 11: a truncated reply (finish_reason "length") is a ports.Message.Truncated flag; the agent runs none of its tool calls, answers each with the maxTokens text, and rewrites their arguments to "{}" in history so the endpoint accepts the conversation again; each cut call counts as a step — cost if wrong: none.
- Task 11: the wall-clock limit wraps Run in context.WithTimeout and maps any error after the deadline (parent not cancelled) to ErrStepLimit, so the session's existing reason mapping gives step_limit; config agent.maxRoundDuration default 20m — cost if wrong: none.
- Task 11: unknown keys refused with yaml.v3 KnownFields on the Config struct only; adapter options (yaml.Node) stay the adapters' to check (their n.Decode is not strict) — test also loads config/studio.example.yaml — cost if wrong: a typo inside options is still silently ignored.
- Task 11: body limits via one api.bindJSON helper (http.MaxBytesReader + json.Decoder): /messages 512 KiB (64 KiB of text, JSON escapes), /apps 8 KiB; 413 TOO_LARGE — cost if wrong: none.
- Task 11: the planning ruling said the CronJob alternative was documented; it wasn't — §8.13 now describes it and says honestly that the chart can't yet render the env/RBAC without the Fission objects — cost if wrong: a cluster without Fission needs a chart change for jobs.
- Final: M8 corrects the Task 8 ruling — on a Destroy failure ExpireSession leaves the session's record active (retried next run) but has already stopped its round, logs and cached tree — acceptable for an abandoned session — cost if wrong: a returning user's editor shows no preview log until reload.
- Final: whether capp-backend's openshift mode accepts a raw ServiceAccount token for whoami — not traced; guide marks §8.13 to verify on first deployment — cost if wrong: jobs fail with JOB_FAILED until the credential is changed (§10 row exists).
- Final: Fission fields (X-Fission-Timer-Name, TimeTrigger method, Package buildstatus) and the Knative cluster-local URL — to verify on first deployment; jobs.url overrides the URL — cost if wrong: a template fix at install.
- Final: an app author can list any user in allowedUsers and learn their username/groups when they open the app — follows from spec D11 ("lists decide"), a product decision — cost if wrong: a privacy review may ask to limit lists to namespace members.
- Final: /internal/jobs/* is reachable on the public Capp route, protected by the 256-bit token — stands, now stated in §8.13 — cost if wrong: a leaked token lets anyone trigger the (idempotent) jobs.
- Final: Publish stays enabled in a read-only (taken-over) editor — same as the app page, plan-3 design — cost if wrong: a viewer publishes the new owner's draft.
- Final: the editor does not show the stream's reconnecting state, and the heartbeat keeps posting after 403/404 — UX polish; the reconnecting state goes into the UI redesign the user asked for — cost if wrong: a few wasted requests.
- Final: Fission object names are fixed, so two releases in one namespace collide — the plan fixes these names; one studio per namespace — cost if wrong: a second release in the same namespace needs renaming.

### Final review fixes

- I1 every app login fetched the whole repo under the 4 git slots — TestAppAccess_CachesRulesPerApp RED→GREEN (AppAccess caches manifest.Auth per app for appAccessTTL=1m; TestAppAccess_ReadsMainsAuth now advances past the TTL), suite 4/4
- I2 the LDAP service-user path for the jobs did not exist in the chart — check-helm (STUDIO_SERVICE_PASSWORD from existingSecret with config.jobs.serviceUser, no STUDIO_SERVICE_TOKEN, no ServiceAccount, ClusterRole bound to the User) RED→GREEN; guide drops passthrough, suite 4/4
- I3 a custom jobs.existingSecret broke every job — jobs.test.mjs "a Secret with another name works" RED→GREEN (the function finds the Secret by its key STUDIO_JOBS_TOKEN), suite 4/4
- I4 the UI never showed where the published app lives — TestAppRoutes appUrl, AppPage "links the published app once a publish is live"/"no app link before…", mock appUrl RED→GREEN; SessionPage link test written after the code, verified to fail with the link disabled; the editor now refreshes publishes after Publish, suite 4/4
- M2 (re-graded Important: an outage told users they were not allowed) — TestAppLogin_BackendErrorIsNotNotAllowed RED→GREEN (403 NOT_ALLOWED only for capp-backend 403/404), suite 4/4
- M6 (re-graded Important: the guide understated a cluster-wide credential) — doc-only, no test: §8.13 states the ClusterRoleBinding lets the credential delete any Capp/Secret cluster-wide and how to narrow it

### Deferred minors

- M1 a file.streaming entry without file.written (cut reply, tool.error) stays listed as a live file until reload; clear unwritten entries at round end/start
- M3 a stale/overwritten rcs_login_state (two app tabs while logged out, >10 min on the login page) ends on a raw JSON 401 page; redirect to return once with a loop guard
- M4 the SDK swallows token-verification errors (a JWKS fetch failure looks like "invalid login token"); console.warn the error class
- M5 the jobs-token compare leaks the token's length (ConstantTimeCompare returns early on length); compare SHA-256 digests
- M7 a user returning while cleanup holds the lock sees "studio is editing"/taken_over; recognise the studio-expire- holder
- M9 a publish whose ImageBuild was deleted never reaches failed (publish-tracking errors every 2 min); access-sync fails hourly for deleted namespaces; mark NotFound publishes failed
