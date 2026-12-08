import { serveStatic } from "@hono/node-server/serve-static";
import type { Hono } from "hono";
import { createApp } from "./app";

/** The API plus the built web app, as the production image serves them. */
export function createProductionApp(webRoot = "./dist/web"): Hono {
  const app = createApp();
  app.all("/api/*", (c) => c.json({ error: "not found" }, 404));
  // Functions run on RCS functions, at their own URL; /_fn exists only in the preview.
  app.all("/_fn/*", (c) => c.json({ error: "not found: functions are not served by the app in production" }, 404));
  app.use("/*", serveStatic({ root: webRoot }));
  app.get("*", serveStatic({ root: webRoot, path: "index.html" }));
  return app;
}
