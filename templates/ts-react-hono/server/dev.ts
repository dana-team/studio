// Development and preview entry point: the API and the app's functions on
// 127.0.0.1:3001, behind Vite (npm run dev). Defaults let it run with no setup.
import { randomUUID } from "node:crypto";
import { mkdirSync } from "node:fs";
import { serve } from "@hono/node-server";
import { mountPreviewFunctions } from "@dana-team/sdk/dev";
import { loadManifest } from "@dana-team/sdk/manifest";
import { createApp } from "./app";

process.env.RCS_AUTH_MODE ??= "preview";
process.env.RCS_DATA_PROVIDER ??= "sqlite";
if (!process.env.RCS_DATA_SQLITE_PATH) {
  mkdirSync(".data", { recursive: true });
  process.env.RCS_DATA_SQLITE_PATH = ".data/app.db";
}
process.env.RCS_DATA_TOKEN ??= randomUUID();

const app = createApp();
mountPreviewFunctions(app, loadManifest(), async (name) => (await import(`../functions/${name}/index.ts`)).default);

serve({ fetch: app.fetch, hostname: "127.0.0.1", port: 3001 }, () => console.log("api on 127.0.0.1:3001"));
