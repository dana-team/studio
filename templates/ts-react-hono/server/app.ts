import { currentUser, rcsAuth } from "@dana-team/sdk/auth";
import { data, dataEndpoint, DataValidationError } from "@dana-team/sdk/data";
import { Hono, type Context } from "hono";
import type { Note } from "../shared/entities";

async function body<T>(c: Context): Promise<T> {
  try {
    return (await c.req.json()) as T;
  } catch {
    throw new DataValidationError(["body: expected JSON"]);
  }
}

/** The app's HTTP API. main.ts serves it in production, dev.ts in the preview. */
export function createApp(): Hono {
  const app = new Hono();
  app.onError((err, c) => {
    if (err instanceof DataValidationError) return c.json({ error: err.message, issues: err.issues }, 400);
    console.error(err);
    return c.json({ error: "internal error" }, 500);
  });

  app.use("*", rcsAuth());
  // Functions reach the app's data through this endpoint. Keep it.
  app.route("/_rcs/data", dataEndpoint(data.provider, process.env.RCS_DATA_TOKEN ?? ""));
  // The signed-in user. Keep it: the studio preview relies on it.
  app.get("/api/me", (c) => c.json(currentUser(c)));

  const notes = data.entity<Note>("Note");
  app.get("/api/notes", async (c) => c.json(await notes.list({ orderBy: { field: "createdAt", dir: "desc" } })));
  app.post("/api/notes", async (c) => c.json(await notes.create(await body<Note>(c)), 201));
  app.patch("/api/notes/:id", async (c) => {
    const updated = await notes.update(c.req.param("id"), await body<Partial<Note>>(c));
    return updated ? c.json(updated) : c.json({ error: "not found" }, 404);
  });
  app.delete("/api/notes/:id", async (c) =>
    (await notes.delete(c.req.param("id"))) ? c.body(null, 204) : c.json({ error: "not found" }, 404),
  );

  return app;
}
