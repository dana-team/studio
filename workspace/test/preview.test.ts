import { createHash } from "node:crypto";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, request, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createAgent } from "../src/api.js";

const TOKEN = "ws-token";
const auth = { authorization: `Bearer ${TOKEN}` };

let projectDir: string;
let upstream: Server;
let agent: ReturnType<typeof createAgent>;
let base: string;
let port: number;
let clock: number;

// Stands in for Vite: echoes the request and completes WebSocket handshakes.
function startUpstream(): Promise<number> {
  upstream = createServer((req, res) => {
    res.writeHead(200, { "content-type": "text/plain" }).end(`upstream ${req.method} ${req.url}`);
  });
  upstream.on("upgrade", (req, socket) => {
    const accept = createHash("sha1").update(`${req.headers["sec-websocket-key"]}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`).digest("base64");
    socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${accept}\r\n\r\n`);
    socket.end();
  });
  return new Promise((r) => upstream.listen(0, "127.0.0.1", () => r((upstream.address() as AddressInfo).port)));
}

beforeEach(async () => {
  clock = 1_000_000;
  projectDir = mkdtempSync(join(tmpdir(), "rcs-preview-"));
  const upstreamPort = await startUpstream();
  agent = createAgent({
    projectDir,
    token: TOKEN,
    commands: {},
    devCommand: [process.execPath, "-e", "setInterval(() => {}, 1000)"],
    preview: { upstream: `http://127.0.0.1:${upstreamPort}`, now: () => clock, secureCookie: false },
  });
  await new Promise<void>((r) => agent.server.listen(0, "127.0.0.1", r));
  port = (agent.server.address() as AddressInfo).port;
  base = `http://127.0.0.1:${port}`;
});

afterEach(async () => {
  await agent.close();
  await new Promise((r) => upstream.close(r));
  rmSync(projectDir, { recursive: true, force: true });
});

async function link(): Promise<string> {
  const res = await fetch(`${base}/_ws/preview-link`, { method: "POST", headers: auth });
  expect(res.status).toBe(200);
  const { path } = (await res.json()) as { path: string };
  expect(path).toMatch(/^\/_rcs\/preview-login\?code=[\w-]{20,}$/);
  return path;
}

async function login(path: string): Promise<Response> {
  return fetch(`${base}${path}`, { redirect: "manual" });
}

async function sessionCookie(): Promise<string> {
  const res = await login(await link());
  expect(res.status).toBe(302);
  return (res.headers.get("set-cookie") ?? "").split(";")[0]!;
}

function upgrade(headers: Record<string, string>): Promise<number> {
  return new Promise((resolve, reject) => {
    const req = request({
      host: "127.0.0.1",
      port,
      path: "/@vite/hmr",
      headers: { connection: "Upgrade", upgrade: "websocket", "sec-websocket-version": "13", "sec-websocket-key": "dGhlIHNhbXBsZSBub25jZQ==", ...headers },
    });
    req.on("upgrade", (res, socket) => {
      socket.destroy();
      resolve(res.statusCode ?? 0);
    });
    req.on("response", (res) => {
      res.resume();
      resolve(res.statusCode ?? 0);
    });
    req.on("error", reject);
    req.end();
  });
}

describe("preview", () => {
  it("link → login sets cookie → proxied GET reaches upstream", async () => {
    const res = await login(await link());
    expect(res.status).toBe(302);
    expect(res.headers.get("location")).toBe("/");
    const setCookie = res.headers.get("set-cookie") ?? "";
    expect(setCookie).toMatch(/^rcs_preview=[\w-]+;/);
    expect(setCookie).toMatch(/HttpOnly/i);
    expect(setCookie).toMatch(/Max-Age=43200/);
    const proxied = await fetch(`${base}/src/App.tsx?v=1`, { headers: { cookie: setCookie.split(";")[0]! } });
    expect(proxied.status).toBe(200);
    expect(await proxied.text()).toBe("upstream GET /src/App.tsx?v=1");
  });

  it("code is single-use", async () => {
    const path = await link();
    expect((await login(path)).status).toBe(302);
    expect((await login(path)).status).toBe(403);
  });

  it("expired code → 403", async () => {
    const path = await link();
    clock += 61_000;
    expect((await login(path)).status).toBe(403);
  });

  it("unknown code → 403", async () => {
    expect((await login("/_rcs/preview-login?code=guessed")).status).toBe(403);
  });

  it("session expires after 12 hours", async () => {
    const cookie = await sessionCookie();
    clock += 12 * 3600_000 + 1;
    expect((await fetch(`${base}/`, { headers: { cookie } })).status).toBe(401);
  });

  it("no cookie → 401 with a page pointing to Studio", async () => {
    const res = await fetch(`${base}/`);
    expect(res.status).toBe(401);
    expect(res.headers.get("content-type")).toMatch(/text\/html/);
    expect(await res.text()).toContain("Open this preview from Studio");
    expect((await fetch(`${base}/`, { headers: { cookie: "rcs_preview=forged" } })).status).toBe(401);
  });

  it("preview-link needs the workspace token", async () => {
    expect((await fetch(`${base}/_ws/preview-link`, { method: "POST" })).status).toBe(401);
  });

  it("never proxies /_ws, even with a session", async () => {
    const cookie = await sessionCookie();
    const res = await fetch(`${base}/_ws/files`, { headers: { cookie } });
    expect(res.status).toBe(401);
  });

  it("websocket upgrade proxied with cookie, refused without", async () => {
    const cookie = await sessionCookie();
    expect(await upgrade({ cookie })).toBe(101);
    expect(await upgrade({})).toBe(401);
    expect(await upgrade({ cookie: "rcs_preview=forged" })).toBe(401);
  });

  it("dev server not listening yet → a page that reloads itself, never cached", async () => {
    const cookie = await sessionCookie();
    await new Promise((r) => upstream.close(r));
    const page = await fetch(`${base}/`, { headers: { cookie, accept: "text/html,application/xhtml+xml,*/*;q=0.8" } });
    expect(page.status).toBe(502);
    expect(page.headers.get("content-type")).toMatch(/text\/html/);
    expect(page.headers.get("cache-control")).toBe("no-store");
    expect(await page.text()).toMatch(/<meta http-equiv="refresh" content="1">/);
    // A script or an API call gets plain text, not a page.
    const script = await fetch(`${base}/src/main.tsx`, { headers: { cookie, accept: "*/*" } });
    expect(script.status).toBe(502);
    expect(script.headers.get("content-type")).toMatch(/text\/plain/);
  });
});
