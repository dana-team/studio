import { timingSafeEqual } from "node:crypto";
import { Hono, type Context } from "hono";
import { DataValidationError, type DataProvider, type ListOptions } from "./types.js";

function tokenMatches(header: string | undefined, token: string): boolean {
  const given = Buffer.from(header?.startsWith("Bearer ") ? header.slice(7) : "");
  const want = Buffer.from(token);
  return given.length === want.length && timingSafeEqual(given, want);
}

async function jsonBody(c: Context): Promise<unknown> {
  try {
    return await c.req.json();
  } catch {
    throw new DataValidationError(["body: expected JSON"]);
  }
}

/**
 * The main Capp's internal data API, mounted at /_rcs/data. Functions reach
 * the app's data through it (HttpProvider), so SQLite keeps one writer. Every
 * call needs RCS_DATA_TOKEN: nothing else stands between any pod in the
 * cluster and the data.
 */
export function dataEndpoint(provider: DataProvider, token: string): Hono {
  if (!token) throw new Error("dataEndpoint: RCS_DATA_TOKEN must be set");
  const app = new Hono();
  app.use("*", async (c, next) => {
    if (!tokenMatches(c.req.header("authorization"), token)) return c.json({ error: "unauthorized" }, 401);
    await next();
  });
  app.onError((err, c) => {
    if (err instanceof DataValidationError) return c.json({ error: err.message, issues: err.issues }, 400);
    console.error("rcs data endpoint:", err);
    return c.json({ error: "internal error" }, 500);
  });
  app.post("/:entity/_list", async (c) => c.json({ items: await provider.list(c.req.param("entity"), (await jsonBody(c)) as ListOptions) }));
  app.post("/:entity", async (c) => c.json(await provider.create(c.req.param("entity"), (await jsonBody(c)) as object), 201));
  app.get("/:entity/:id", async (c) => {
    const found = await provider.get(c.req.param("entity"), c.req.param("id"));
    return found ? c.json(found) : c.json({ error: "not found" }, 404);
  });
  app.patch("/:entity/:id", async (c) => {
    const updated = await provider.update(c.req.param("entity"), c.req.param("id"), (await jsonBody(c)) as object);
    return updated ? c.json(updated) : c.json({ error: "not found" }, 404);
  });
  app.delete("/:entity/:id", async (c) =>
    (await provider.delete(c.req.param("entity"), c.req.param("id"))) ? c.body(null, 204) : c.json({ error: "not found" }, 404),
  );
  return app;
}
