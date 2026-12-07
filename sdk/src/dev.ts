// Preview only: serves an app's functions from its dev server, so the live
// preview can call them without Fission.
import type { Context, Hono } from "hono";
import type { Manifest } from "./manifest.js";
import { invoke, type FnHandler, type FnRequest } from "./functions.js";

export type FunctionLoader = (name: string) => Promise<{ handler: FnHandler }>;

async function bodyOf(c: Context): Promise<unknown> {
  const text = await c.req.text();
  if (text === "") return undefined;
  if ((c.req.header("content-type") ?? "").includes("application/json")) {
    try {
      return JSON.parse(text);
    } catch {
      return text;
    }
  }
  return text;
}

function requestOf(c: Context, path: string, trigger: FnRequest["trigger"], body: unknown): FnRequest {
  const headers: Record<string, string> = {};
  c.req.raw.headers.forEach((v, k) => (headers[k] = v));
  return { method: c.req.method, path, query: c.req.query(), headers, body, trigger };
}

/**
 * Registers each http trigger at <method> /_fn/<name><path> and each function
 * at POST /_rcs/cron/<name>. load returns the function module's default
 * export (a defineFunction result), e.g. through a dynamic import.
 */
export function mountPreviewFunctions(app: Hono, manifest: Manifest, load: FunctionLoader): void {
  for (const fn of manifest.spec.functions ?? []) {
    const run = async (c: Context, path: string, trigger: FnRequest["trigger"]) => {
      const { handler } = await load(fn.name);
      const res = await invoke(handler, requestOf(c, path, trigger, await bodyOf(c)));
      return new Response(res.body ?? null, { status: res.status, headers: res.headers });
    };
    for (const t of fn.triggers) {
      if (t.type === "http") app.on(t.method, `/_fn/${fn.name}${t.path}`, (c) => run(c, t.path, "http"));
    }
    app.post(`/_rcs/cron/${fn.name}`, (c) => run(c, "/", "cron"));
  }
}
