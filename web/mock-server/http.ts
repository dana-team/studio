// Small HTTP helpers shared by the mock's modules (node:http, no framework).
import type { IncomingMessage, ServerResponse } from "node:http";

export interface Ctx {
  req: IncomingMessage;
  res: ServerResponse;
  method: string;
  path: string;
  query: URLSearchParams;
  params: Record<string, string>;
  body: unknown;
  /** The logged-in user, set by the auth check for routes that need one. */
  user?: User;
  origin: string;
}

export interface User {
  username: string;
  groups: string[];
}

export type Handler = (ctx: Ctx) => void | Promise<void>;

export interface Route {
  method: string;
  pattern: RegExp;
  keys: string[];
  auth: boolean;
  handler: Handler;
}

/** route("GET", "/api/v1/apps/:app", h); a trailing "*path" matches the rest. */
export function route(method: string, path: string, handler: Handler, opts: { auth?: boolean } = {}): Route {
  const keys: string[] = [];
  const pattern = path.replace(/[.]/g, "\\.").replace(/\/:(\w+)|\/\*(\w+)/g, (_m, name: string | undefined, rest: string | undefined) => {
    if (rest) {
      keys.push(rest);
      return "/(.+)";
    }
    keys.push(name!);
    return "/([^/]+)";
  });
  return { method, pattern: new RegExp(`^${pattern}$`), keys, auth: opts.auth ?? true, handler };
}

export function send(res: ServerResponse, status: number, body?: unknown, headers: Record<string, string> = {}): void {
  if (body === undefined || status === 204) {
    res.writeHead(status, headers).end();
    return;
  }
  res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store", ...headers }).end(JSON.stringify(body));
}

/** Studio's error body: {"error": {"code", "message", ...details}}. */
export function fail(res: ServerResponse, status: number, code: string, message: string, details: Record<string, unknown> = {}): void {
  send(res, status, { error: { code, message, ...details } });
}

export async function readBody(req: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  for await (const chunk of req) chunks.push(chunk as Buffer);
  const text = Buffer.concat(chunks).toString("utf8");
  if (!text) return {};
  try {
    return JSON.parse(text);
  } catch {
    return Object.fromEntries(new URLSearchParams(text));
  }
}

export function str(body: unknown, key: string): string {
  const v = (body as Record<string, unknown> | null)?.[key];
  return typeof v === "string" ? v : "";
}
