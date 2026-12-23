// Lets a signed-in Studio user open the live preview: Studio asks the agent
// for a one-time link, the browser trades it for an rcs_preview cookie, and
// the agent then proxies that browser to the dev server, HMR websockets
// included. The preview URL alone grants nothing.
import { randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import type { Duplex } from "node:stream";
import { createProxyServer } from "http-proxy-3";

export interface PreviewOptions {
  /** The dev server. Default http://127.0.0.1:5173 (Vite). */
  upstream?: string;
  /** Clock override, for tests. */
  now?: () => number;
  /**
   * Cookie flags for HTTPS: SameSite=None; Secure; Partitioned, so the cookie
   * also works when Studio shows the preview in an iframe from another site.
   * When false (plain HTTP), SameSite=Lax. Default true.
   */
  secureCookie?: boolean;
}

export const PREVIEW_COOKIE = "rcs_preview";
export const LOGIN_PATH = "/_rcs/preview-login";
const CODE_TTL_MS = 60_000;
const SESSION_TTL_S = 12 * 3600;

const NOT_SIGNED_IN = `<!doctype html><html><head><meta charset="utf-8"><title>Preview</title></head>
<body style="font-family:system-ui,sans-serif;margin:48px"><h1>Open this preview from Studio</h1>
<p>This preview is private. Open it from the app's page in RCS Studio.</p></body></html>`;

// Studio opens the preview as soon as the workspace has the app's files, often
// before the dev server listens. Studio cannot see into the iframe, which is on
// another site, so the page itself tries again until the app answers.
const STARTING = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="1"><title>Preview</title></head>
<body style="font-family:system-ui,sans-serif;margin:48px"><p>The preview is starting…</p></body></html>`;

function cookieValue(req: IncomingMessage, name: string): string | undefined {
  for (const part of (req.headers.cookie ?? "").split(";")) {
    const [k, ...v] = part.trim().split("=");
    if (k === name) return v.join("=");
  }
  return undefined;
}

export class Preview {
  private readonly codes = new Map<string, number>();
  private readonly sessions = new Map<string, number>();
  private readonly proxy;
  private readonly now: () => number;
  private readonly secure: boolean;

  constructor(opts: PreviewOptions = {}) {
    this.now = opts.now ?? Date.now;
    this.secure = opts.secureCookie ?? true;
    this.proxy = createProxyServer({ target: opts.upstream ?? "http://127.0.0.1:5173", ws: true, xfwd: true });
    this.proxy.on("error", (_err, req, target) => {
      if (target && "writeHead" in target) {
        const res = target as ServerResponse;
        if (res.headersSent) {
          res.end();
          return;
        }
        const page = req.method === "GET" && (req.headers.accept ?? "").includes("text/html");
        res.writeHead(502, { "content-type": page ? "text/html; charset=utf-8" : "text/plain", "cache-control": "no-store" });
        res.end(page ? STARTING : "The preview is starting. Reload in a moment.");
      } else {
        (target as Duplex | undefined)?.destroy();
      }
    });
  }

  private prune(): void {
    const now = this.now();
    for (const [k, exp] of this.codes) if (exp <= now) this.codes.delete(k);
    for (const [k, exp] of this.sessions) if (exp <= now) this.sessions.delete(k);
  }

  /** A single-use login path, valid for 60 s. */
  createLink(): { path: string } {
    this.prune();
    const code = randomBytes(24).toString("base64url");
    this.codes.set(code, this.now() + CODE_TTL_MS);
    return { path: `${LOGIN_PATH}?code=${code}` };
  }

  /** GET /_rcs/preview-login?code=: trades a valid code for a session cookie. */
  login(req: IncomingMessage, res: ServerResponse): void {
    const code = new URL(req.url ?? "/", "http://preview").searchParams.get("code") ?? "";
    const expires = this.codes.get(code);
    this.codes.delete(code);
    if (expires === undefined || expires <= this.now()) {
      res.writeHead(403, { "content-type": "text/html; charset=utf-8" }).end(NOT_SIGNED_IN);
      return;
    }
    this.prune();
    const session = randomBytes(24).toString("base64url");
    this.sessions.set(session, this.now() + SESSION_TTL_S * 1000);
    const flags = this.secure ? "SameSite=None; Secure; Partitioned" : "SameSite=Lax";
    res.writeHead(302, {
      location: "/",
      "set-cookie": `${PREVIEW_COOKIE}=${session}; HttpOnly; Path=/; Max-Age=${SESSION_TTL_S}; ${flags}`,
    });
    res.end();
  }

  private signedIn(req: IncomingMessage): boolean {
    const value = cookieValue(req, PREVIEW_COOKIE);
    const expires = value === undefined ? undefined : this.sessions.get(value);
    return expires !== undefined && expires > this.now();
  }

  /** Proxies a signed-in browser's request to the dev server; 401 otherwise. */
  web(req: IncomingMessage, res: ServerResponse): void {
    if (!this.signedIn(req)) {
      res.writeHead(401, { "content-type": "text/html; charset=utf-8" }).end(NOT_SIGNED_IN);
      return;
    }
    this.proxy.web(req, res);
  }

  /** Proxies a signed-in browser's WebSocket upgrade (Vite HMR); 401 otherwise. */
  upgrade(req: IncomingMessage, socket: Duplex, head: Buffer): void {
    if (!this.signedIn(req)) {
      socket.end("HTTP/1.1 401 Unauthorized\r\nConnection: close\r\nContent-Length: 0\r\n\r\n");
      return;
    }
    this.proxy.ws(req, socket, head);
  }

  close(): void {
    this.proxy.close();
  }
}
