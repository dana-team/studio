# Mock backend

A stateful, in-memory stand-in for studio's API, so work on the web UI needs no
studio server, capp-backend, GitLab, cluster or model. It is a development tool
only: it is not built into the studio image, and it does no real security.

```bash
npm run dev:mock -w web   # Vite on :5173 answers /api itself from the mock
npm run mock -w web       # the mock alone on :8080, for `npm run dev -w web`
```

`dev:mock` runs the mock inside Vite (a dev-server middleware): one process.
`mock` is a plain `node:http` server on `MOCK_PORT`, where `npm run dev`
already proxies `/api` (set `STUDIO_URL` to proxy elsewhere).

| Variable | Default | Meaning |
|---|---|---|
| `MOCK_PORT` | `8080` | `npm run mock` only |
| `MOCK_AUTH_MODE` | `openshift` | capp-backend's auth mode; `openshift` and `ldap` show the password form |
| `MOCK_AGENT_DELAY_MS` | `120` | delay between the fake agent's steps |

## What it holds

- **Users:** any username with any password, except the password `wrong`.
  `alice` is in group `team-a`, `bob` in `team-a` and `team-b`; anyone else has
  no groups (and is refused by the app-login broker). The token `dev-token`
  (user `dev`) never expires: paste it in "Use a token".
- **Cluster** `cluster-a`, **namespaces** `team-a` and `team-b` (editable) and
  `shared` (read-only: changes answer `EDIT_FORBIDDEN`).
- **Prerequisites:** `team-b` has a missing, fixable one until "Fix" is
  pressed; until then publishing there answers `PREREQUISITES_MISSING`.
- **Apps** `team-a/tickets` (with one live publish) and `team-a/billing`, which
  `bob` is editing: opening it as anyone else answers `LOCKED`.
- **The agent:** each message runs a scripted round over the event stream:
  text, tool calls, one streamed file, checks, then `round.committed`. A message
  containing "fail" fails its `test` check (`round.failed`, `checks_failed`).
  Cancel and `Last-Event-ID` replay work as in studio.
- **Publishes** go building → deploying → live, 8 s per phase.
- **Preview and app login:** the preview pane and the app-login form point at
  placeholder pages under `/__mock/`.

State is lost on restart.

## Layout

| File | What |
|---|---|
| `backend.ts` | the capp-backend-shaped part: auth mode, login, `me`, clusters, namespaces |
| `studio.ts` | studio's own API: apps, prerequisites, sessions and events, publishes, app login |
| `http.ts` | routing and JSON helpers |
| `handler.ts` | joins them into one request handler (used by Vite and by `index.ts`) |
| `index.ts` | the standalone server |

`backend.ts` holds nothing of studio's: capp-frontend needs the same answers,
so it is meant to move into a shared mock (its own repository, or
capp-backend's) and be imported from there. The test is
`web/test/mock-server.test.ts`.
