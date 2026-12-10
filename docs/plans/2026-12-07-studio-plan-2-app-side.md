# Studio Plan 2 — App Side (`@rcs/sdk`, template, workspace image) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **Progress tracking:** tick each step's checkbox as it completes, and keep the **Status** line below current. That line is where to pick back up if a session stops.

**Status:** ✅ **Plan 2 complete (2026-12-08).** Tasks 1–11 done; final review done; fix pass F1–F4, F6–F8 done, each test-first (root `npm test`: sdk 83, workspace 29, template 11; typecheck clean). The workspace image was rebuilt and checked in a container: 3 concurrent tree uploads and 2 overlapping restarts all returned 204 and left one dev process group with one Vite, and the preview served the app and `/api/me`. **Next: plan 3 (`docs/plans/2026-12-08-studio-plan-3-core.md`), written and awaiting the user's review.** Its inputs: the rulings and deferred minors below, R5 (the session design → plan 4), and the extension points in `docs/deployment.md`.

**Goal:** Build everything that runs *inside* a generated app or its preview:
- the `@rcs/sdk` package (manifest, data, auth, functions);
- the `ts-react-hono` app template;
- the preview workspace image, with its workspace agent.

**Architecture:** One npm-workspaces monorepo in `github.com/dana-team/studio` (local `/home/dvir/projects/capp/studio`), with these parts:
- `schema/rcs-app.schema.json`: the single source of truth for `rcs-app.yaml`. The SDK validates against it here; studio's Go core (plan 3) uses the same file.
- `sdk/`: data access behind a `DataProvider` interface:
  - `sqlite` uses Node's built-in `node:sqlite`, so there are no native modules to mirror;
  - `http` lets functions reach the main Capp's internal data endpoint.

  Auth verifies studio-issued tokens.
- `templates/ts-react-hono/`: the fixed skeleton the model edits.
- `workspace/`: a small Node agent plus a Dockerfile. It receives the app's file tree from studio, runs allow-listed commands, streams logs, and is a cookie-guarded reverse proxy to the dev server.

**Tech Stack:** Node 24, TypeScript 7, npm workspaces, vitest 5, hono 4, @hono/node-server 2, jose 6, ajv 8, yaml 2, esbuild 0.28, tar 8, React 19, Vite 8, tsx, concurrently, http-proxy-3.

**Spec:** `docs/specs/2026-12-07-rcs-studio-design.md` in this repo (sections D4–D8, D11). Plan 1 is `docs/plans/2026-12-07-studio-plan-1-capp-backend.md`.

## Global Constraints

- Code lives in `/home/dvir/projects/capp/studio`. Commits go **directly to `main`** in this repo (user-authorised). Never commit to `main` in any other repo.
- Node `>=24`. No native addons anywhere: SQLite is `node:sqlite` (`DatabaseSync`). Everything must install from an npm mirror alone.
- ESM only (`"type": "module"`), TypeScript `strict: true`.
- Every package's tests run with `npm test -w <package>`. The repo root's `npm test` runs all of them.
- **Environment contract.** Studio (plan 3) sets these on the main Capp, functions and workspace. The SDK reads only these:

| Variable | Used by | Meaning |
|---|---|---|
| `RCS_APP_ID` | all | app id = `<cluster>/<namespace>/<app>` |
| `RCS_MANIFEST_PATH` | main Capp, workspace | path to `rcs-app.yaml` (default `./rcs-app.yaml`) |
| `RCS_DATA_PROVIDER` | all | `sqlite` or `http` |
| `RCS_DATA_SQLITE_PATH` | sqlite | database file (on NFS in prod, a temp file in preview) |
| `RCS_DATA_URL` | http | base URL of the main Capp's internal data endpoint (`…/_rcs/data`) |
| `RCS_DATA_TOKEN` | main Capp + functions | shared secret for the internal data endpoint |
| `RCS_AUTH_MODE` | main Capp | `broker` (prod) or `preview` |
| `RCS_AUTH_ISSUER`, `RCS_AUTH_JWKS_URL`, `RCS_AUTH_LOGIN_URL` | broker | studio issuer, its JWKS URL, its `/app-login` URL |
| `RCS_PREVIEW_USER`, `RCS_PREVIEW_GROUPS` | preview | injected identity (groups comma-separated) |
| `WORKSPACE_TOKEN` | workspace agent | bearer token studio uses for `/_ws/*` |

- **Fixed paths:**
  - internal data endpoint `/_rcs/data`;
  - auth callback `/_rcs/auth/callback`;
  - preview login `/_rcs/preview-login`;
  - workspace API `/_ws/*`;
  - preview function routes `/_fn/<function><path>`;
  - preview cron trigger `POST /_rcs/cron/<function>`.
- **Functions** are bundled by esbuild into `functions/<name>/dist/index.js` (CJS, single file, at most 256 KiB, the cfunc literal limit). The bundle is committed. Plan 3 deploys `functions/<name>/dist` as one-file code, so Fission never builds TypeScript.
- **Cookies:** `rcs_session` (app login) and `rcs_preview` (preview access) are both `HttpOnly`, `SameSite=Lax`, and `Secure` unless `NODE_ENV=development`.

## Review Focus

1. **Path traversal in the workspace file API and tree upload** (`../`, absolute paths, symlinks in a tarball) must be refused with 400. Nothing may be written outside the project dir. Tested in Task 8.
2. **The internal data endpoint called without, or with a wrong, `RCS_DATA_TOKEN`** must get 401. It is the only thing between any pod in the cluster and the app's data. Tested in Task 4.
3. **An expired, wrong-audience or wrong-issuer app token** must lead to a login redirect, never to access. Tested in Task 5.
4. **`list({ where })` on a field name holding SQL or JSON-path characters** must not inject. Field names are checked against the entity schema before use. Tested in Task 3.
5. **Two processes migrating the same SQLite file at once** (rollout overlap, spec D8) must both start, with the tables created once. Tested in Task 3.

---

### Task 1: Repository scaffold ✅

**Files:**
- Create: `package.json` (private root, `workspaces: ["sdk", "workspace", "templates/*"]`, `engines.node >=24`, scripts `test`/`lint`/`typecheck` that run across workspaces), `tsconfig.base.json` (strict, `module`/`moduleResolution` `NodeNext`, target `ES2023`), `.gitignore` (`node_modules`, `dist` except `templates/*/functions/*/dist`, `.superpowers/`), `.npmrc` (`engine-strict=true`), `README.md` (what the repo is; layout; how to run tests; pointer to `docs/`).
- Already present: `docs/specs/…`, `docs/plans/…`.

- [x] **Step 1:** Create the files above, then run `npm install`.
- [x] **Step 2:** Verify. Run `npm test --workspaces --if-present`. Expected: exit 0, with no workspaces having tests yet.
- [x] **Step 3:** Commit to `main`: `chore: scaffold studio monorepo with spec and plans`. Push with `git push -u origin main`, which is the repo's first push.

---

### Task 2: `rcs-app.yaml` schema and manifest loader ✅

**Files:**
- Create: `schema/rcs-app.schema.json` (JSON Schema 2020-12)
- Create: `sdk/package.json` (`name: "@rcs/sdk"`, `version: "0.1.0"`, exports `"."`, `"./manifest"`, `"./data"`, `"./auth"`, `"./functions"`, `"./dev"`), `sdk/tsconfig.json`, `sdk/src/manifest.ts`. The schema is copied into `sdk/schema/` by a `prebuild`/`pretest` script, so the published package carries it.
- Test: `sdk/test/manifest.test.ts`

**Schema (exact):**
- `apiVersion: "studio.rcs.dana.io/v1alpha1"`, `kind: "App"`, `metadata.name` (DNS-1123 label, at most 40 characters).
- `spec.template { name: string, version: string }`.
- `spec.service { port: integer 1–65535 (default 8080), size?: string, env?: [{ name, value }] }`.
- `spec.functions?: [{ name (DNS label), triggers: [ { type: "http", method: GET|POST|PUT|PATCH|DELETE, path: string starting "/" } | { type: "cron", schedule: string } ] (1–10) }]`.
- `spec.entities?: [{ name: PascalCase /^[A-Z][A-Za-z0-9]{0,62}$/, fields: { <camelCase /^[a-z][A-Za-z0-9]{0,62}$/>: { type: string|number|boolean|datetime|json, required?: boolean, enum?: string[] } } }]`.
- `spec.auth { enabled: boolean (default true), allowedUsers?: string[], allowedGroups?: string[] }`.
- `additionalProperties: false` at every level.
- Entity names unique, function names unique, field names unique (enforced in code: JSON Schema can't express it).

**Interfaces:**
- Produces (`@rcs/sdk/manifest`):
  - `type Manifest`, with nested types `EntitySpec`, `FieldSpec`, `FunctionSpec`, `Trigger`;
  - `function parseManifest(yamlText: string): Manifest`, which throws `ManifestError` (with a `.issues: string[]`) on any violation and applies the defaults;
  - `function loadManifest(path?: string): Manifest`: reads `path ?? process.env.RCS_MANIFEST_PATH ?? "./rcs-app.yaml"`.

- [x] **Step 1: Write the failing tests:**
  - `parses a full valid manifest` checks that defaults are applied: `service.port` 8080, `auth.enabled` true.
  - `rejects unknown field at every level`: top level, `spec`, entity, field.
  - `rejects duplicate entity / function / field names`.
  - `rejects bad names`: entity `ticket`, field `Title`, field `a.b`, function `My_Fn`.
  - `rejects wrong apiVersion`.
  - `cron trigger requires schedule; http trigger requires method and path`.
- [x] **Step 2:** Run `npm test -w sdk`. Expected: FAIL (module missing).
- [x] **Step 3:** Implement the schema, `parseManifest` (yaml + ajv 2020 with `useDefaults`) and `loadManifest`.
- [x] **Step 4:** Run `npm test -w sdk`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(sdk): rcs-app.yaml schema and manifest loader`.

---

### Task 3: Data API and SQLite provider ✅

**Files:**
- Create: `sdk/src/data/types.ts`, `sdk/src/data/sqlite.ts`, `sdk/src/data/entity.ts`, `sdk/src/data/index.ts`
- Test: `sdk/test/data-sqlite.test.ts`

**Interfaces:**
- Produces (`@rcs/sdk/data`):
  - `type Stored<T> = T & { id: string; createdAt: string; updatedAt: string }`.
  - `type ListOptions<T> = { where?: Partial<T>; orderBy?: { field: keyof T | "createdAt" | "updatedAt"; dir?: "asc" | "desc" }; limit?: number; offset?: number }`. `limit` defaults to 100 and is capped at 1000. `where` is equality only.
  - `interface DataProvider` with:
    - `create(entity: string, value: object): Promise<Stored<object>>`;
    - `get(entity, id): Promise<Stored<object> | null>`;
    - `list(entity, opts): Promise<Stored<object>[]>`;
    - `update(entity, id, patch: object): Promise<Stored<object> | null>`;
    - `delete(entity, id): Promise<boolean>`;
    - `close(): Promise<void>`.
  - `class SqliteProvider implements DataProvider`, constructed as `new SqliteProvider(path: string, manifest: Manifest)`. It migrates in the constructor.
  - `class Entity<T>`, with the same five methods typed by `T`. It validates values against the entity's field specs before calling the provider: unknown field, wrong type, missing required field, or a value outside `enum` all throw `DataValidationError` (`.issues`). `update` validates the patch only for type and enum.
  - `function createData(provider: DataProvider, manifest: Manifest): { entity<T>(name: string): Entity<T> }`. An unknown entity name throws.

**Storage (exact):**
- One table per entity, named `e_<entity name>`, with columns `id TEXT PRIMARY KEY` (`crypto.randomUUID()`), `data TEXT NOT NULL` (JSON), `created_at TEXT`, `updated_at TEXT` (ISO-8601).
- `where` and `orderBy` use `json_extract(data, '$.<field>')`. The field is interpolated **only after** checking it against the entity's declared field names (or `createdAt`/`updatedAt`, which map to columns). Values are always bound parameters.
- Migration: `PRAGMA journal_mode=DELETE` (WAL is unsafe on NFS), `PRAGMA busy_timeout=10000`, then `BEGIN IMMEDIATE`, then `CREATE TABLE IF NOT EXISTS` for every entity, then `COMMIT`. Removing an entity drops nothing.

- [x] **Step 1: Write the failing tests** against a temp file:
  - `create then get round-trips, with id/createdAt/updatedAt`.
  - `list filters by where, orders, limits` (limit 2000 is capped to 1000).
  - `update merges patch and bumps updatedAt; returns null for missing id`.
  - `delete returns true then false`.
  - `validation`: unknown field, wrong type (`number` given `"x"`), missing required field, value outside enum, `datetime` not ISO all throw `DataValidationError`.
  - `where on undeclared field "x') OR 1=1 --" throws DataValidationError` (Review Focus 4).
  - `concurrent migration` (Review Focus 5): two `SqliteProvider`s on the same file created back to back from two `worker_threads` both succeed. `sqlite_master` holds each table once.
- [x] **Step 2:** Run `npm test -w sdk`. Expected: FAIL.
- [x] **Step 3:** Implement as specified.
- [x] **Step 4:** Run `npm test -w sdk`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(sdk): entity data API with node:sqlite provider`.

---

### Task 4: Internal data endpoint, HTTP provider, `data` from env ✅

**Files:**
- Create: `sdk/src/data/http.ts`, `sdk/src/data/endpoint.ts`, `sdk/src/data/env.ts`
- Test: `sdk/test/data-http.test.ts`

**Interfaces:**
- Produces:
  - `class HttpProvider implements DataProvider`, constructed as `new HttpProvider(baseUrl: string, token: string)`. It calls the endpoint with `Authorization: Bearer <token>`.
  - `function dataEndpoint(provider: DataProvider, token: string): Hono`. Mount it at `/_rcs/data`. Routes:

| Method and path | Answer |
|---|---|
| `POST /:entity` | 201 + record |
| `GET /:entity/:id` | 200, or 404 |
| `POST /:entity/_list` | body `ListOptions` → 200 `{ items }` |
| `PATCH /:entity/:id` | 200, or 404 |
| `DELETE /:entity/:id` | 204, or 404 |

    `DataValidationError` → 400 `{ error, issues }`. A token that is missing or wrong → 401, compared with `crypto.timingSafeEqual`.
  - `function dataFromEnv(manifest?: Manifest): ReturnType<typeof createData>`: `RCS_DATA_PROVIDER=sqlite` builds a `SqliteProvider(RCS_DATA_SQLITE_PATH)`, and `http` builds an `HttpProvider(RCS_DATA_URL, RCS_DATA_TOKEN)`. Any other value, or a missing required variable, throws with the variable's name. Validation runs on both sides, client and server.
  - `export const data` from `@rcs/sdk/data`: a lazy singleton built by `dataFromEnv()` on first use.

- [x] **Step 1: Write the failing tests** using `@hono/node-server` on port 0:
  - `HttpProvider ↔ dataEndpoint ↔ SqliteProvider` passes the same CRUD scenario as Task 3 through `createData`.
  - `endpoint rejects missing token and wrong token with 401` (Review Focus 2).
  - `endpoint maps DataValidationError to 400 with issues`.
  - `dataFromEnv throws naming RCS_DATA_URL when http and unset`.
- [x] **Step 2:** Run `npm test -w sdk`. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run `npm test -w sdk`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(sdk): internal data endpoint and http provider`.

---

### Task 5: Auth middleware ✅

**Files:**
- Create: `sdk/src/auth.ts`
- Test: `sdk/test/auth.test.ts`

**Interfaces:**
- Produces (`@rcs/sdk/auth`):
  - `type User = { username: string; groups: string[] }`.
  - `function rcsAuth(opts?: { manifest?: Manifest; env?: NodeJS.ProcessEnv }): MiddlewareHandler`, a Hono middleware.
  - `function currentUser(c: Context): User`. It throws if the middleware did not run.
- **Behavior:**
  - `auth.enabled: false` → the middleware passes with no user.
  - `RCS_AUTH_MODE=preview` → it injects `{ username: RCS_PREVIEW_USER, groups: RCS_PREVIEW_GROUPS?.split(",") ?? [] }`.
  - `RCS_AUTH_MODE=broker`:
    - `GET /_rcs/auth/callback?token=…&return=…` verifies the token. If valid, it sets the `rcs_session` cookie (Max-Age = token `exp` − now) and answers 302 to `return`, which must be a same-origin relative path, otherwise `/`. If invalid, it answers 401.
    - Every other request reads `rcs_session` and verifies it with `jose.jwtVerify`: the JWKS comes from `createRemoteJWKSet(RCS_AUTH_JWKS_URL)`, `issuer: RCS_AUTH_ISSUER`, `audience: RCS_APP_ID`, `algorithms: ["EdDSA"]`. The claims are `sub` = username and `groups: string[]`.
    - The user is then checked against `auth.allowedUsers`/`allowedGroups`. When both are empty, everyone the broker admits passes (the broker already enforced namespace membership). A user who is not allowed gets 403.
    - A missing or invalid cookie → for `GET` with `Accept` containing `text/html`, 302 to `${RCS_AUTH_LOGIN_URL}?app=${encodeURIComponent(RCS_APP_ID)}&return=${encodeURIComponent(path+query)}`. Otherwise 401 JSON.
  - `/_rcs/data/*` is never covered by this middleware. It has its own token (Task 4).

- [x] **Step 1: Write the failing tests.** Generate an Ed25519 key with `jose.generateKeyPair("EdDSA")`, and inject a local JWKS through an `opts` test hook named `jwks`, so no network is used.
  - `valid cookie → handler sees currentUser`.
  - `expired / wrong aud / wrong iss / wrong alg (HS256) → redirect for html, 401 for json` (Review Focus 3).
  - `callback sets cookie and redirects to relative return; absolute return "https://evil" redirects to "/"`.
  - `allowedGroups enforced → 403`.
  - `preview mode injects RCS_PREVIEW_USER`.
  - `auth.enabled false passes without user`.
- [x] **Step 2:** Run `npm test -w sdk`. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run `npm test -w sdk`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(sdk): broker and preview auth middleware`.

---

### Task 6: Functions contract and preview shim ✅

**Files:**
- Create: `sdk/src/functions.ts`, `sdk/src/dev.ts`
- Test: `sdk/test/functions.test.ts`

**Interfaces:**
- Produces (`@rcs/sdk/functions`):
  - `type FnRequest = { method: string; path: string; query: Record<string,string>; headers: Record<string,string>; body: unknown; trigger: "http" | "cron" }`.
  - `type FnResponse = { status?: number; headers?: Record<string,string>; body?: unknown }`.
  - `function defineFunction(handler: (req: FnRequest) => Promise<FnResponse | void>)`. It returns a Fission-compatible handler, `async (context) => ({ status, headers, body })`, adapted from `context.request` (Express-like: `method`, `path`, `query`, `headers`, `body`), and also exposes `.handler` for the shim. A cron invocation is detected by the header `X-Fission-Timer-Name` → `trigger: "cron"`. A non-string `body` is JSON-encoded, with `content-type: application/json`.
- Produces (`@rcs/sdk/dev`):
  - `function mountPreviewFunctions(app: Hono, manifest: Manifest, load: (name: string) => Promise<{ handler: Function }>)`.
  - For each http trigger it registers `<method> /_fn/<name><path>`.
  - For each function it registers `POST /_rcs/cron/<name>`, which calls the handler with `trigger: "cron"`.
  - `load` is injected, so the template passes a dynamic `import()` of `functions/<name>/index.ts` and tests pass stubs.

- [x] **Step 1: Write the failing tests:**
  - `defineFunction adapts a Fission context and JSON-encodes object bodies`.
  - `defineFunction marks cron via X-Fission-Timer-Name`.
  - `mountPreviewFunctions routes /_fn/<name><path> by method and 404s other methods`.
  - `POST /_rcs/cron/<name> invokes with trigger cron`.
- [x] **Step 2:** Run `npm test -w sdk`. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run `npm test -w sdk`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(sdk): function contract and preview function shim`.

---

### Task 7: Template `ts-react-hono` ✅

**Files** (under `templates/ts-react-hono/`):
- `package.json`: `name` = `@rcs-template/ts-react-hono`, private, `"@rcs/sdk": "*"`. Plan 3's `Template` adapter rewrites `*` to the published version when it creates a repo. Scripts:
  - `dev` = concurrently of `vite` (port 5173, proxying `/api`, `/_fn`, `/_rcs` to 3001) and `tsx watch server/dev.ts` (port 3001);
  - `build` = `vite build` + `esbuild server/main.ts --bundle --platform=node --format=esm --outfile=dist/server.js` + `node scripts/build-functions.mjs`;
  - `typecheck` = `tsc --noEmit -p .`;
  - `test` = `vitest run`;
  - `start` = `node dist/server.js`.
- `rcs-app.yaml`: `metadata.name: app`, template `{ name: ts-react-hono, version: "1" }`, one example entity `Note { title: string required, done: boolean }`, no functions, `auth.enabled: true`.
- `server/app.ts`: `export function createApp(): Hono`. It applies `rcsAuth()`, mounts `/_rcs/data` (`dataEndpoint` with the provider from env and `RCS_DATA_TOKEN`), registers the example `/api/notes` CRUD through `data.entity<Note>("Note")`, and serves `GET /api/me`. That route is the only one the model is told never to remove.
- `server/main.ts`: serves `dist/web` statically plus `createApp()` on `PORT ?? 8080`.
- `server/dev.ts`: `createApp()` plus `mountPreviewFunctions(...)` on 3001.
- `web/`: `index.html`, `src/main.tsx`, `src/App.tsx` (lists, creates and toggles notes; shows the current user), `vite.config.ts`.
- `shared/entities.ts`: `export interface Note { title: string; done?: boolean }`.
- `functions/.gitkeep`, and `scripts/build-functions.mjs`, which bundles each manifest function `functions/<name>/index.ts` to `functions/<name>/dist/index.js` (esbuild, cjs, node24, `minify`) and fails if a bundle is larger than 262144 bytes.
- `Dockerfile`:
  - `ARG BASE_IMAGE=node:24-alpine`, `ARG NPM_REGISTRY`;
  - a build stage running `npm ci --registry=$NPM_REGISTRY` (falling back to the default when unset) and `npm run build`;
  - a runtime stage with `dist/` + production `node_modules`, `USER node`, `EXPOSE 8080`, `CMD ["node","dist/server.js"]`.
- `README.md`: for engineers taking over the code. It covers the layout, `rcs-app.yaml`, the "run `npm run build` before pushing function changes" rule, and the env contract.
- `AGENTS.md`: the rules the model follows. It is plan 3's system-prompt seed:
  - edit only inside this skeleton;
  - all data access goes through `@rcs/sdk/data`;
  - every entity is declared in `rcs-app.yaml`;
  - functions use `defineFunction`;
  - keep `/api/me`;
  - no new dependencies outside the approved list in this file.
- Test: `templates/ts-react-hono/test/app.test.ts`

- [x] **Step 1: Write the failing test** `app.test.ts`, with `RCS_DATA_PROVIDER=sqlite` (temp file) and `RCS_AUTH_MODE=preview`:
  - `GET /api/me` returns the preview user;
  - `POST /api/notes` then `GET /api/notes` round-trips;
  - `POST /api/notes {}` (missing title) → 400.
- [x] **Step 2:** Run `npm test -w templates/ts-react-hono`. Expected: FAIL.
- [x] **Step 3:** Implement the template files listed above.
- [x] **Step 4:** Run `npm test -w templates/ts-react-hono && npm run typecheck -w templates/ts-react-hono && npm run build -w templates/ts-react-hono`. Expected: all pass; `dist/server.js` and `dist/web/index.html` exist.
- [x] **Step 5:** Commit: `feat(template): ts-react-hono app skeleton`.

---

### Task 8: Workspace agent API ✅

**Files:**
- Create: `workspace/package.json`, `workspace/tsconfig.json`, `workspace/src/files.ts`, `workspace/src/exec.ts`, `workspace/src/logs.ts`, `workspace/src/api.ts`, `workspace/src/main.ts`
- Test: `workspace/test/api.test.ts`

**Interfaces:**
- Produces: `function createAgent(opts: { projectDir: string; token: string; commands: Record<string, string[]>; devCommand: string[] }): { server: http.Server; dev: DevProcess }`.
- **API** (all routes need `Authorization: Bearer <WORKSPACE_TOKEN>`, compared timing-safe, else 401):

| Method and path | Behavior |
|---|---|
| `PUT /_ws/tree` | body is a `tar.gz` of the full app tree. Replaces `projectDir` contents except `node_modules`. Every entry must be a regular file or directory whose resolved path is inside `projectDir`; a symlink, hardlink, absolute path or `..` → 400 and nothing is written (validate the whole archive before extracting). Then the dev process restarts. → 204. |
| `GET /_ws/files` | → `{ files: string[] }`, relative POSIX paths, excluding `node_modules`, `.git`, `dist` (but including `functions/*/dist`) |
| `GET /_ws/files/<path>` | → raw content, or 404 |
| `PUT /_ws/files/<path>` | raw body → 204; parent dirs are created |
| `DELETE /_ws/files/<path>` | → 204, or 404 |
| `POST /_ws/exec` | `{ command: string }`. `command` must be a key of `opts.commands`, else 400. Runs it in `projectDir` with a 300 s timeout → `{ exitCode, output }`, where `output` is the last 64 KiB of combined stdout/stderr. |
| `GET /_ws/logs` | SSE; replays the last 500 dev-process lines, then streams new ones |
| `POST /_ws/restart` | restarts the dev process → 204 |

  Every `<path>` gets the same containment check as the tarball.
- **Default `commands`** (in `main.ts`): `typecheck`, `test`, `build` and `install` map to `npm run typecheck`, `npm test`, `npm run build` and `npm install --prefer-offline`. The default `devCommand` is `npm run dev`.
- Use the `tar` npm package for extraction. Its `filter`/`onentry` hooks do the pre-scan.

- [x] **Step 1: Write the failing tests** against a temp `projectDir`, with `devCommand` = a tiny node script that prints a line every 50 ms:
  - `401 without token`.
  - `tree upload replaces files, keeps node_modules, restarts dev`.
  - `tree upload with ../evil, /abs, or a symlink entry → 400 and projectDir unchanged` (Review Focus 1).
  - `file PUT/GET/DELETE round-trip; PUT ../x → 400`.
  - `exec unknown command → 400; exec "typecheck" with a stub command returns exitCode and output`.
  - `logs SSE replays recent lines`.
- [x] **Step 2:** Run `npm test -w workspace`. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run `npm test -w workspace`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(workspace): agent API for tree, files, exec and logs`.

---

### Task 9: Workspace preview login and proxy ✅

**Files:**
- Create: `workspace/src/preview.ts`; modify `workspace/src/api.ts`
- Test: `workspace/test/preview.test.ts`

**Interfaces:**
- Produces:
  - `POST /_ws/preview-link` (bearer) → `{ path: "/_rcs/preview-login?code=<code>" }`. The code is random, single-use and expires after 60 s.
  - `GET /_rcs/preview-login?code=` → if valid, sets an `rcs_preview` cookie (random session value held in memory, Max-Age 12 h) and answers 302 to `/`. Otherwise 403.
  - Every other non-`/_ws` request, including WebSocket upgrades: with a valid `rcs_preview` cookie it is proxied to `http://127.0.0.1:5173` (http-proxy-3, `ws: true`). Without one → 401 with a short HTML page saying "Open this preview from Studio".
  - `/_ws/*` is never proxied.

- [x] **Step 1: Write the failing tests** with a stub upstream on a random port, passed in as an option for tests:
  - `link → login sets cookie → proxied GET reaches upstream`.
  - `code is single-use`.
  - `expired code (clock injected) → 403`.
  - `no cookie → 401`.
  - `websocket upgrade proxied with cookie, refused without`.
- [x] **Step 2:** Run `npm test -w workspace`. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** Run `npm test -w workspace`. Expected: PASS.
- [x] **Step 5:** Commit: `feat(workspace): cookie-guarded preview proxy`.

---

### Task 10: Workspace image ✅

**Files:**
- Create: `workspace/Dockerfile`, `workspace/entrypoint.sh`, `.dockerignore`

The image is built from the repo root:
- `ARG BASE_IMAGE=node:24-alpine` and `ARG NPM_REGISTRY`;
- it copies `sdk/` and `templates/ts-react-hono/` and runs `npm ci` + `npm run build -w sdk`, which pre-installs the template's dependencies into `/opt/template/node_modules`;
- it builds the agent into `/opt/agent`.

`entrypoint.sh` links `/workspace/app/node_modules` → `/opt/template/node_modules` if it is absent, then execs `node /opt/agent/dist/main.js`. The agent listens on `PORT ?? 8080` with `projectDir=/workspace/app`, and runs as `USER node`.

- [x] **Step 1:** Write the Dockerfile and entrypoint.
- [x] **Step 2:** Verify:
  1. Run `docker build -f workspace/Dockerfile -t studio-workspace:dev .`. Expected: the build succeeds.
  2. Run `docker run --rm -d -p 18080:8080 -e WORKSPACE_TOKEN=t --name ws studio-workspace:dev`, then `tar czf - -C templates/ts-react-hono --exclude node_modules . | curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'Authorization: Bearer t' --data-binary @- localhost:18080/_ws/tree`. Expected: `204`.
  3. Run `curl -s -H 'Authorization: Bearer t' localhost:18080/_ws/files`. Expected: the list includes `rcs-app.yaml`.
  4. Run `docker rm -f ws`.

  If Docker is unavailable, record that in the Status line and leave Step 2 unticked.
- [x] **Step 3:** Commit: `feat(workspace): preview workspace image`.

---

### Task 11: Deployment guide (initial) ✅

User requirement (2026-12-07): an in-depth deployment guide covering every dependency and configuration needed to deploy studio. Plans 3 and 4 **must extend** this guide in the same commit as each component they add; their Global Constraints repeat this rule.

**Files:** create `docs/deployment.md`; link it from `README.md`.

**Contents (the sections are fixed; each is complete for what exists after plan 2, and the parts plans 3 and 4 own are marked "added by plan 3/4"):**
1. **Overview:** components and where each runs (studio API and UI, workspace pods, generated apps, functions, background functions), with an architecture diagram.
2. **Platform prerequisites, with tested versions:**
   - Kubernetes/OpenShift;
   - container-app-operator with Capp `imageUpdate` (commit `fc644c3` or later);
   - capp-backend with `whoami` (`be7396c` or later) and `resources.imagebuilds` (pending another team member);
   - Knative Serving;
   - Fission + capp-backend `resources.cfunc` and `cfunc.functions`;
   - image-builder-operator with Shipwright, Tekton and cert-manager, and an `ImageBuildPolicy`;
   - an NFS server and export;
   - GitLab;
   - a container registry;
   - an npm mirror;
   - an OpenAI-compatible model endpoint.
3. **Air-gap mirroring checklist.** What must be in the mirrors, and how to produce the lists:
   - base images (`node:24-alpine`, the Fission Node env and builder, the Shipwright buildah strategy images);
   - the workspace image;
   - the npm packages: `@rcs/sdk`, the full lockfile closure of the template, `npm ls --all --json` of `templates/ts-react-hono`.
4. **Building and publishing artifacts:**
   - `npm publish` of `@rcs/sdk` to the internal registry, with the version-matching rule for the template;
   - `docker build` and push of the workspace image, with the `BASE_IMAGE` and `NPM_REGISTRY` build args.
5. **Cluster configuration, with example YAML for each:**
   - CappConfig `imageUpdate.pollInterval: 1m`;
   - capp-backend values (`resources.cfunc` with a Node flavor using the mirrored images, `cfunc.functions.git.baseURL` = the GitLab instance, `resources.imagebuilds.enabled`, the auth mode);
   - ImageBuildPolicy using buildah only;
   - NFS export layout `<export>/<cluster>/<namespace>/<app>` and its permissions.
6. **Per-namespace prerequisites** (spec D10) and what studio creates on first use.
7. **Credentials and the shared-credential risk (spec D10):** the registry robot, the GitLab token and its scopes (create groups and projects, manage members, push), the model API key. The risk is stated plainly, with the override path through `CredentialProvider`.
8. **Studio service configuration:** added by plan 3. **Login broker keys and JWKS:** added by plan 4. **Background functions:** added by plan 4.
9. **Verification:** smoke tests after install (workspace image tree upload, `@rcs/sdk` install from the mirror, a template `npm ci` against the mirror). Plans 3 and 4 add end-to-end checks.
10. **Troubleshooting:** a symptom → cause table, including imageUpdate `NoMatchingTag`/`RegistryUnauthorized`, ImageBuild `MissingPolicy`, the cfunc 256 KiB limit, and SQLite `database is locked`.

- [x] **Step 1:** Write `docs/deployment.md` with the sections above, and link it from `README.md`.
- [x] **Step 2:** Verify that every command in it which runs without a cluster (npm, docker) was actually run here, and that each one is marked as verified or not verified.
- [x] **Step 3:** Commit: `docs: deployment guide (initial)`.

---

## Rulings made during implementation

- **Task 3:** an entity field may not be named `id`, `createdAt` or `updatedAt`, because every stored record carries those. `parseManifest` rejects them (test: `rejects the reserved field name`). *Cost if wrong:* none; it only refuses manifests that would break.
- **Task 3:** the `SqliteProvider` validates values and queries itself, not only through `Entity`, because the internal data endpoint (Task 4) passes untrusted input straight to the provider. *Cost if wrong:* validation runs twice on the main Capp's own calls (cheap).
- **Task 3:** `where` takes only string, number, boolean or null values. Booleans are bound as 1/0, because `json_extract` returns JSON booleans as integers and `node:sqlite` won't bind JS booleans. *Cost if wrong:* no filtering on `json` fields.
- **Task 3:** each write is its own transaction with a rollback journal, about 5 ms on local disk. The 1005-insert test has a 60 s timeout. *Cost if wrong:* bulk writes are slow on NFS. A batch API can be added later.
- **Task 4:** `dataFromEnv(manifest?, env?)` takes an optional `env` (default `process.env`), so tests don't change global state. `providerFromEnv` is exported too. *Cost if wrong:* none (additive).
- **Task 4:** `dataEndpoint` throws at startup when the token is empty, so a main Capp without `RCS_DATA_TOKEN` fails loudly instead of serving data to anyone. *Cost if wrong:* an app without functions still needs the token set. Plan 3 always sets it.
- **Task 5:** the login token arrives in the callback URL's query string (`?token=`). Plan 4's broker must issue short-lived tokens, because a URL can end up in proxy logs. A form POST callback would avoid that; revisit in plan 4. *Cost if wrong:* a leaked URL grants a session until the token expires.
- **Task 5:** `rcsAuth` throws at startup for an unknown `RCS_AUTH_MODE` or missing broker settings, instead of serving unauthenticated. `RCS_PREVIEW_USER` defaults to `preview` when unset. *Cost if wrong:* none.
- **Task 6:** `defineFunction` returns the Fission handler with the plain handler attached as `.handler`; the preview shim calls `.handler`, so both paths share `invoke()`. A handler that returns nothing answers 204. A throw answers 500 with a generic body, and the error is logged, never sent. *Cost if wrong:* none.
- **Task 7 (prep):** functions have no `rcs-app.yaml` at runtime. `loadManifest()` with no path now reads `RCS_MANIFEST_JSON` first; `build-functions.mjs` bakes it in through esbuild `define`. The schema is a JSON import copied to `sdk/src/` by `copy-schema`, no longer loaded with `createRequire(import.meta.url)`, which breaks in CJS bundles. The SDK no longer ships a `schema/` folder; plan 3's Go core reads `schema/` at the repo root. *Cost if wrong:* none known.
- **Task 7:** function bundles are about 8 KB. `dataFromEnv` reads the inlined `RCS_MANIFEST_JSON` with `JSON.parse` through an esbuild-foldable ternary, so ajv and yaml (229 KB) stay out of function bundles. Pinned by the template test `keeps a function that uses data small` (< 64 KiB). A function that imports `@rcs/sdk/manifest` itself still pulls them in (about 245 KB, under the limit).
- **Task 7:** `build-functions.mjs` exports `buildFunctions(root)` (testable) and writes `functions/<name>/dist/package.json` `{"type":"commonjs"}`, because the template is `"type": "module"`. Only `index.js` is deployed. A footer sets `module.exports = module.exports.default` so Fission calls the default export directly. *Cost if wrong:* if cfunc's Node env expects a named entrypoint, plan 3 sets it to the default.
- **Task 7:** the server bundle is built with `--packages=external`, and the runtime image keeps production `node_modules`. `server/dev.ts` defaults `RCS_AUTH_MODE=preview`, SQLite at `.data/app.db` and a random `RCS_DATA_TOKEN`, so `npm run dev` works with no setup. `main.ts` answers JSON 404 for unknown `/api/*` and falls back to `index.html` for other paths.
- **Task 7:** the template has its own self-contained `tsconfig.json` (Bundler resolution) and no lockfile in the monorepo. **Plan 3's Template adapter must** rewrite `"@rcs/sdk": "*"` to the published version and generate `package-lock.json` against the npm mirror before the first commit, because the Dockerfile runs `npm ci`. *Cost if wrong:* the image build fails on its first run.
- **Task 7:** esbuild's postinstall is blocked by npm's `allowScripts`. It still works, because the postinstall only optimizes the binary path. Note this in the deployment guide (Task 11).
- **Root scripts:** `npm test` and `npm run typecheck` run `build:sdk` first, because the template resolves `@rcs/sdk` from `sdk/dist`.
- **Task 8:** `createAgent` also returns `close()`, which stops the dev process and the server (tests need it; additive). It is built on plain `node:http`, not Hono, because Task 9 proxies raw requests and WebSocket upgrades on the same server.
- **Task 8:** a tree upload extracts into a staging directory inside `projectDir` and swaps in only after extraction succeeds, so a failed upload changes nothing. Entries under `node_modules/` are ignored; an empty archive is refused (400). Body limits: tree 100 MiB, file 10 MiB, exec JSON 64 KiB (413 above them).
- **Task 8:** `resolveInside` also refuses paths whose nearest existing ancestor resolves, through a symlink (e.g. in `node_modules`), outside `projectDir`. Test: `refuses a file path that leaves the project through an existing symlink`, checked to fail with the check removed.
- **Task 8:** the dev process and exec commands run in their own process group, so stop, restart and timeout kill the whole tree that `npm run dev` starts. The dev process is not restarted automatically when it crashes: the exit appears in the logs and studio calls `/_ws/restart`. *Cost if wrong:* a crashed preview stays down until the next restart or upload.
- **Task 9:** the `rcs_preview` cookie is `SameSite=None; Secure; Partitioned` by default, so it works when Studio shows the preview in an iframe, even if Studio and the workspace are on different sites. `PREVIEW_COOKIE_SECURE=false` switches it to `SameSite=Lax` for plain-HTTP setups. *Cost if wrong:* SameSite=None lets other sites send requests carrying the cookie to the preview. That reaches only the throwaway preview app and its throwaway data.
- **Task 9:** codes and sessions live in memory, so a restarted workspace pod needs a new link from Studio. Expired codes and sessions are pruned on each link and login. A failed upstream (Vite still starting) answers 502 with "The preview is starting". Upgrades on `/_ws` are destroyed, never proxied. `createAgent` also returns `preview` (additive).
- **Task 10:** the workspace image runs `npm ci` against the monorepo lockfile, then copies that `node_modules` to `/opt/template/node_modules`, with the workspace links replaced by the built SDK. This keeps lockfile pinning and avoids a second registry resolution. `/opt/template` is owned by `node`, because Vite writes its cache there through the app's `node_modules` symlink. The agent resolves `tar` and `http-proxy-3` through `/opt/agent/node_modules → /opt/template/node_modules`. Image size: 410 MB.
- **Task 10 (bug found by the container check):** `tar -C dir .` archives start with a `./` entry for the root itself, and the agent refused it (400). It is now skipped as a directory entry. Test: `accepts the ./-prefixed archives that tar -C dir . writes` (RED, then GREEN).
- **Task 10 verification (2026-12-08, Docker 29.9.3):**
  - `docker build` succeeded.
  - Tree upload returned 204, and `/_ws/files` lists the template.
  - A real preview session through the proxy served the Vite HTML (React refresh), `/src/main.tsx`, the prebundled deps and `/api/me`.
  - The SSE logs showed both dev processes.
  - `exec` of `typecheck`, `test` (7/7) and `build` all exited 0 inside the container.
- **Template Dockerfile verified (2026-12-08):** in a temporary copy, with `@rcs/sdk` set to a packed tarball and a generated `package-lock.json`, the template image built (265 MB), runs as `node`, and serves `/api/me`, `POST /api/notes` and the SPA. The only change in the copy was adding the tarball to the dependency layer's `COPY`. In real repos `@rcs/sdk` comes from the registry, which confirms the plan-3 rule above (pin the version and generate the lockfile).
- **Task 11:** every config key, condition reason and version in `docs/deployment.md` was checked against the source:
  - capp-backend `helm/capp-backend/values.yaml`;
  - container-app-operator `cappconfig_types.go`, `capp_types.go` and `cappmeta.go` (CappConfig `capp-config` in `container-app-operator-system`);
  - image-builder-operator's README and `conditions.go`;
  - the cfunc size error in `convert.go`.

  Commands are marked verified or not verified. The npm mirror list comes from the lockfile (155 packages), not from `npm ls`: the lockfile carries every platform's native binaries, which a mirror needs.
- **Task 11 (finding for the final review):** function bundles load `node:sqlite` when the module loads, because `providerFromEnv` imports `SqliteProvider` statically. The cfunc Node flavor therefore needs Node ≥ 22.13. The guide states this. Making the import lazy would remove the requirement. *Cost if wrong:* functions fail to start on an older Fission Node image.

---

## Final review (2026-12-08)

A fresh reviewer agent reviewed `d053c20..25badbd` against the plan, the spec and the Review Focus. Verdict: **with fixes**. Nothing Critical. Root `npm test` and `npm run typecheck` were green. Probe scripts: `/tmp/claude-1000/s/657907615849/scratchpad/review/`.

### Fix pass (Important, re-graded by effect)

- [x] **F1. Open redirect in the auth callback** (`sdk/src/auth.ts` `safeReturn`): `return=/%09/evil.example` survives as `/\t/evil.example`, which browsers read as `//evil.example`. `%0A` makes the callback answer 500. *Fixed:* control characters are refused, and the value must keep a fixed origin when parsed as a URL. Test: `redirects an off-site return %j to /` (8 cases, 5 RED → GREEN).
- [x] **F2. Concurrent tree uploads empty the project** (`workspace/src/files.ts` swap loop deletes the other upload's staging directory and files). Fix: serialize agent mutations (tree, restart, file writes), and have the swap skip every `.rcs-staging-*`. *Fixed:* tree uploads, restarts and file writes run one at a time (`serial()` in `api.ts`), and the swap skips every staging directory. Test: `concurrent tree uploads leave exactly one complete tree` (RED → GREEN).
- [x] **F3. Overlapping restarts orphan dev servers** (`workspace/src/logs.ts`: `stop()` clears `child` before the exit, so a second restart starts a process that is never tracked). Also: after the leader exits, SIGKILL the group to sweep stragglers. *Fixed:* `DevProcess` queues restart and stop, stays stopped after `stop()`, and SIGKILLs the group after the leader exits. Tests: `overlapping restarts leave exactly one live dev process`, `restart also kills group members that ignore SIGTERM`, `does not start again after stop, even with a restart queued` (all RED → GREEN; stable over 3 runs).
- [x] **F4. File writes through a dangling symlink leave the project** (`resolveInside` follows links with `existsSync`). Fix: refuse any symlink component of the path (`lstat` walk). *Fixed:* `resolveInside` walks the path with `lstat` and refuses any symlink component. Test: `refuses a write through a dangling symlink that points outside the project` (RED → GREEN).
- [x] **F6. `Object.prototype` names bypass the unknown-field check** (`validate.ts` `spec.fields[field]`, `sqlite.ts` `COLUMNS[field]`): `toString`, `hasOwnProperty` and `__proto__` are accepted and stored, and a field named `constructor` breaks queries. Fix: `Object.hasOwn`, and reserve prototype names in `parseManifest`. *Fixed.* Tests: `rejects the Object.prototype name %s as an unknown field…` (5) and `rejects the Object.prototype field name %s` (5), 10 RED → GREEN.
- [x] **F7. Function bundles load `node:sqlite` eagerly**, which forces Node ≥ 22.13 Fission images. Fix: load it in `SqliteProvider`'s constructor through `process.getBuiltinModule`; relax the requirement in the deployment guide. *Fixed.* Test: `does not load node:sqlite when a data function starts` (RED → GREEN). Bundles now target `node20`, and the guide requires Node ≥ 20 for the cfunc flavor.
- [x] **F8. Functions behave differently in preview and production:** `/_fn/*` exists only in preview, and production falls through to the SPA with 200. AGENTS.md says nothing about it, and `trigger` can be faked by a request header. Fix: production answers 404 for `/_fn/*`; AGENTS.md says HTTP functions are public webhooks and the UI calls only `/api/*`; the `FnRequest.trigger` docs say it is not an authenticity check. *Fixed:* `server/production.ts` (`createProductionApp`, tested) answers JSON 404 for `/_fn/*` and `/api/*` and falls back to `index.html` for client routes. AGENTS.md and README say HTTP functions are public webhooks, the UI calls only `/api/*`, and `trigger` is no proof; the server entry points are off-limits to the model; the `FnRequest.trigger` docs carry the warning. Test: `answers 404 for /_fn routes` (RED → GREEN), and the production server was smoke-tested on a real build.

### Rulings on the review

- **R5 (Important, not fixed here → plan 4; resolved by plan 4 Task 3, SDK 0.3.0):** the app session lifetime equals the login token's lifetime, because the `rcs_session` cookie *is* the broker token. Plan 4's broker must therefore either deliver the token by form POST, not URL, with a working-day lifetime (the SDK callback then accepts POST), or have the SDK mint its own longer session after verifying the token. In both cases it must add a `state` cookie against login CSRF, and the template must treat a 401 as "reload, which goes to login". The SDK change waits for that design. *Cost if wrong:* users are logged out of generated apps whenever the token expires, until plan 4 lands.
- **Declined-to-judge rulings:**
  - **Fission `request.path` and `X-Fission-Timer-Name`:** plan 3 must check both on a real Fission (is the route prefix stripped? is the header stripped from HTTP calls?). F8 documents that `trigger` is not an authenticity check.
  - **Vite HMR WebSocket through the proxy:** the unit test covers proxying the upgrade; plan 3's end-to-end check covers real HMR.
  - **Spec D4 `service.path` / function source path:** the POC uses fixed paths (`/` and `functions/<name>`). Adding optional `path` fields later is additive.
  - **`/_rcs/data` is reachable through the app's public hostname:** the token is the only guard, so plan 3 must generate at least 32 random bytes per app and never reuse a token.
  - **No body limit on the app's own routes:** app-level, logged-in users only. Accepted.
  - **Workspace rebuild from git plus the Store:** plan 3.
- **Review comments on my rulings:**
  - **Task 9:** partitioned cookies mean "open the preview in a new tab" needs a new link, and browsers without partitioned-cookie support break the iframe preview. Plan 3/4 UI must request a fresh link for a new tab.
  - **Task 8:** the reviewer is right that "a failed upload changes nothing" held only before the swap; F2 fixes it.

### Deferred minors

- A tree upload with `node_modules/` entries is refused in the image, because the pre-scan checks paths before the kept-path filter and `node_modules` is a symlink there.
- `POST /:entity/_list` with body `null`, or `offset: 1e300`, answers 500 instead of 400.
- Lost update in `SqliteProvider.update`: the read and the write are not one transaction, which matters only when two writers overlap during a rollout.
- `/api/me` answers 500 when `auth.enabled: false`.
- `WORKSPACE_TOKEN` is inherited by the dev server and by exec children.
- An exec can hang past its timeout if a `setsid` grandchild holds the pipe (it resolves only on `close`).
- Zombie reaping: the agent is PID 1 (consider `tini`).
- Gzip bomb: the 100 MiB limit is on the compressed body (token holder only).
- A file PUT onto a directory, or under a file, answers 500 instead of 400/409.
- The agent's dependencies share `/opt/template/node_modules` with the app's `npm install`, which may prune them. Not reproduced: `install` cannot run in the monorepo template because `@rcs/sdk: "*"` is not on the registry.
- `enum` on a non-string field type is accepted, but no value can then pass validation.
