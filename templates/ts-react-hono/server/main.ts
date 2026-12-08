// Production entry point: the API plus the built web app, on PORT (default 8080).
import { serve } from "@hono/node-server";
import { createProductionApp } from "./production";

const app = createProductionApp();
const port = Number(process.env.PORT ?? 8080);
serve({ fetch: app.fetch, port }, () => console.log(`listening on :${port}`));
