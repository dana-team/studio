# RCS Studio

Open-source, air-gap friendly app generation for the RCS stack. A user describes an app, a coding model writes it, and it runs as Capps and cfunc (Fission) functions.

## Layout

| Path | What |
|---|---|
| `schema/` | `rcs-app.schema.json`, the single source of truth for each app's `rcs-app.yaml` |
| `sdk/` | `@rcs/sdk`: the manifest loader, data API, auth, functions contract and preview helpers used by generated apps |
| `templates/` | App skeletons the model edits (`ts-react-hono`) |
| `workspace/` | The live-preview workspace agent and its image |
| `docs/specs/` | Design spec |
| `docs/plans/` | Implementation plans, with progress |

The studio service itself (Go core and web UI) arrives with plans 3 and 4.

## Development

Requires Node 24 or later.

```bash
npm install
npm test          # all workspaces
npm run typecheck
```
