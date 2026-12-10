// Joins the mock's modules into one request handler.
import type { IncomingMessage, ServerResponse } from "node:http";
import { Backend } from "./backend.ts";
import { fail, readBody, type Ctx, type Route } from "./http.ts";
import { Studio } from "./studio.ts";

export interface MockOptions {
  now?: () => number;
  /** Delay between the fake agent's steps, in ms (default 120). */
  agentDelayMs?: number;
  keepaliveMs?: number;
  /** capp-backend's auth mode (default openshift). */
  mode?: string;
  log?: (line: string) => void;
}

export interface Mock {
  handle(req: IncomingMessage, res: ServerResponse): void;
  /** Stops the fake agent's timers. */
  close(): void;
}

export function createMock(o: MockOptions = {}): Mock {
  const now = o.now ?? Date.now;
  const backend = new Backend({ now, mode: o.mode });
  const studio = new Studio({ now, agentDelayMs: o.agentDelayMs ?? 120, keepaliveMs: o.keepaliveMs ?? 15_000 });
  const routes: Route[] = [...backend.routes(), ...studio.routes()];

  async function dispatch(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const url = new URL(req.url ?? "/", "http://mock");
    const method = req.method ?? "GET";
    let path: string;
    try {
      path = decodeURIComponent(url.pathname);
    } catch {
      return fail(res, 400, "INVALID_REQUEST", "malformed path");
    }
    const matching = routes.filter((r) => r.pattern.test(path));
    const r = matching.find((x) => x.method === method);
    if (!r) {
      if (matching.length) return fail(res, 405, "METHOD_NOT_ALLOWED", `${method} is not allowed here`);
      return fail(res, 404, "NOT_FOUND", "not found");
    }
    const m = r.pattern.exec(path)!;
    const params = Object.fromEntries(r.keys.map((k, i) => [k, m[i + 1]!]));
    const host = req.headers["x-forwarded-host"] ?? req.headers.host ?? "localhost";
    const proto = req.headers["x-forwarded-proto"] ?? "http";
    const ctx: Ctx = { req, res, method, path, query: url.searchParams, params, body: {}, origin: `${proto}://${host}` };
    if (r.auth) {
      const auth = req.headers.authorization;
      ctx.user = backend.whoami(auth?.startsWith("Bearer ") ? auth.slice(7) : undefined);
      if (!ctx.user) return fail(res, 401, "UNAUTHORIZED", "log in first");
    }
    if (method === "POST" || method === "PUT" || method === "PATCH") ctx.body = await readBody(req);
    await r.handler(ctx);
  }

  return {
    handle(req, res) {
      const started = now();
      res.on("finish", () => o.log?.(`${req.method} ${req.url} ${res.statusCode} ${now() - started}ms`));
      dispatch(req, res).catch((err: unknown) => {
        o.log?.(`error: ${String(err)}`);
        if (!res.headersSent) fail(res, 500, "INTERNAL", "the mock failed; see its log");
        else res.end();
      });
    },
    close: () => studio.close(),
  };
}
