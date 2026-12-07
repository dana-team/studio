// Production entry point: the API plus the built web app, on PORT (default 8080).
import { serve } from "@hono/node-server";
import { serveStatic } from "@hono/node-server/serve-static";
import { createApp } from "./app";

const app = createApp();
app.all("/api/*", (c) => c.json({ error: "not found" }, 404));
app.use("/*", serveStatic({ root: "./dist/web" }));
app.get("*", serveStatic({ path: "./dist/web/index.html" }));

const port = Number(process.env.PORT ?? 8080);
serve({ fetch: app.fetch, port }, () => console.log(`listening on :${port}`));
