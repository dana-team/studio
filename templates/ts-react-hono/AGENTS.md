# Rules for changing this app

These rules apply to anyone changing this code, human or model. Studio's
coding agent follows them strictly.

1. Work inside this skeleton: `server/`, `web/`, `shared/`, `functions/`,
   `rcs-app.yaml`, `test/`. Do not change `scripts/`, `Dockerfile`,
   `tsconfig.json`, `web/vite.config.ts` or the server entry points
   (`server/main.ts`, `server/production.ts`, `server/dev.ts`).
2. All data access goes through `@dana-team/sdk/data` (`data.entity<T>("Name")`).
   Do not open files or databases directly, and do not keep data in memory
   between requests.
3. Declare every entity in `rcs-app.yaml` (PascalCase name, camelCase fields,
   types `string | number | boolean | datetime | json`) and mirror it as an
   interface in `shared/entities.ts`. Never name a field `id`, `createdAt` or
   `updatedAt`.
4. Background and scheduled work is a function: declare it under
   `spec.functions` in `rcs-app.yaml` with `http` or `cron` triggers, write
   `functions/<name>/index.ts` as `export default defineFunction(async (req) => ...)`
   from `@dana-team/sdk/functions`, and run `npm run build` so its bundle is committed.
   A function bundle must stay under 256 KiB.
   - **HTTP functions are public webhooks, not part of the app's API.** In
     production they run on RCS functions at their own URL, with no app login
     and no `/api/me` user. The app itself has no `/_fn/*` routes: they exist
     only in the preview. The web app must never call `/_fn/*`. Put anything
     the UI needs under `/api/*` in `server/app.ts`, and keep functions for
     work triggered from outside (webhooks) or on a schedule (cron).
   - `req.trigger === "cron"` comes from a request header. It is not proof
     that the scheduler called the function, so don't rely on it for
     security decisions.
5. Keep `GET /api/me`, the `rcsAuth()` middleware and the `/_rcs/data` mount
   in `server/app.ts`. Never remove or weaken authentication.
6. API routes live under `/api/`. The web app calls them with relative URLs,
   always through `api()` from `web/src/api.ts` (never `fetch` directly): it
   sends the user back through login when the session expires. Keep that file
   as it is.
7. No new dependencies beyond this list:
   - runtime: `@dana-team/sdk`, `hono`, `@hono/node-server`, `react`, `react-dom`;
   - development: `vite`, `@vitejs/plugin-react`, `esbuild`, `tsx`,
     `concurrently`, `typescript`, `vitest`, `@types/node`, `@types/react`,
     `@types/react-dom`.
8. The app runs where there is no internet access. Never load scripts,
   styles, fonts or images from another site (no CDN, no web fonts): put
   assets under `web/` and use system fonts. Never call a service outside
   the cluster, from the server or the browser.
9. Before finishing: `npm run typecheck`, `npm test` and `npm run build` pass.
