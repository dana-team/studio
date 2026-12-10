// @vitest-environment node
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createMock, type Mock } from "../mock-server/handler.ts";

let server: Server;
let mock: Mock;
let base: string;
let now: number;

beforeEach(async () => {
  now = Date.parse("2026-12-10T12:00:00Z");
  mock = createMock({ now: () => now, agentDelayMs: 0, keepaliveMs: 60_000 });
  server = createServer((req, res) => mock.handle(req, res));
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterEach(async () => {
  mock.close();
  server.closeAllConnections();
  await new Promise((resolve) => server.close(resolve));
});

async function call(method: string, path: string, opts: { token?: string; json?: unknown; headers?: Record<string, string> } = {}) {
  const headers: Record<string, string> = { ...opts.headers };
  if (opts.token) headers.authorization = `Bearer ${opts.token}`;
  if (opts.json !== undefined) headers["content-type"] = "application/json";
  const res = await fetch(base + path, { method, headers, body: opts.json === undefined ? undefined : JSON.stringify(opts.json) });
  const text = await res.text();
  let body: any = text;
  try {
    body = JSON.parse(text);
  } catch {
    // not JSON
  }
  return { status: res.status, body };
}

async function login(username = "alice"): Promise<string> {
  const r = await call("POST", "/api/v1/auth/login", { json: { username, password: "pw" } });
  expect(r.status).toBe(200);
  return r.body.accessToken;
}

const NS = "/api/v1/clusters/cluster-a/namespaces";

/** Reads the session's event stream until stop returns true. */
async function readEvents(token: string, sessionId: string, stop: (types: string[]) => boolean, lastEventId?: number) {
  const headers: Record<string, string> = { authorization: `Bearer ${token}` };
  if (lastEventId !== undefined) headers["last-event-id"] = String(lastEventId);
  const ac = new AbortController();
  const res = await fetch(`${base}/api/v1/sessions/${sessionId}/events`, { headers, signal: ac.signal });
  expect(res.headers.get("content-type")).toMatch(/text\/event-stream/);
  const reader = res.body!.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  const events: { seq: number; type: string; data: any }[] = [];
  while (!stop(events.map((e) => e.type))) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    let i: number;
    while ((i = buffer.indexOf("\n\n")) !== -1) {
      const block = buffer.slice(0, i);
      buffer = buffer.slice(i + 2);
      const data = block.split("\n").find((l) => l.startsWith("data: "));
      if (data) events.push(JSON.parse(data.slice(6)));
    }
  }
  ac.abort();
  return events;
}

describe("mock backend", () => {
  it("logs in like capp-backend", async () => {
    expect((await call("GET", "/api/v1/auth/mode")).body).toEqual({ mode: "openshift" });
    expect((await call("POST", "/api/v1/auth/login", { json: { username: "alice", password: "wrong" } })).status).toBe(401);
    const token = await login();
    expect((await call("GET", "/api/v1/me", { token })).body).toEqual({ username: "alice", groups: ["team-a"] });
    expect((await call("GET", "/api/v1/me")).status).toBe(401);
    expect((await call("GET", "/api/v1/me", { token: "nope" })).status).toBe(401);
  });

  it("lists clusters, namespaces and seeded apps", async () => {
    const token = await login();
    expect((await call("GET", "/api/v1/clusters", { token })).body.items).toEqual(["cluster-a"]);
    const ns = await call("GET", `${NS}`, { token });
    expect(ns.body.items.map((n: { name: string }) => n.name)).toEqual(["team-a", "team-b", "shared"]);
    const apps = await call("GET", `${NS}/team-a/apps`, { token });
    expect(apps.body.items.map((a: { name: string }) => a.name)).toEqual(["billing", "tickets"]);
  });

  it("creates apps with studio's error codes", async () => {
    const token = await login();
    const created = await call("POST", `${NS}/team-a/apps`, { token, json: { name: "todo" } });
    expect(created.status).toBe(201);
    expect(created.body.app).toMatchObject({ id: "cluster-a/team-a/todo", name: "todo", createdBy: "alice", appUrl: "https://todo-team-a.apps.mock" });
    expect((await call("POST", `${NS}/team-a/apps`, { token, json: { name: "todo" } })).body.error.code).toBe("NAME_TAKEN");
    expect((await call("POST", `${NS}/team-a/apps`, { token, json: { name: "Bad_Name" } })).body.error.code).toBe("INVALID_NAME");
    const ro = await call("POST", `${NS}/shared/apps`, { token, json: { name: "x" } });
    expect([ro.status, ro.body.error.code]).toEqual([403, "EDIT_FORBIDDEN"]);
    const warned = await call("POST", `${NS}/team-b/apps`, { token, json: { name: "y" } });
    expect(warned.body.warnings.length).toBe(1);
  });

  it("missing prerequisites are fixed by fix", async () => {
    const token = await login();
    const before = await call("GET", `${NS}/team-b/prerequisites`, { token });
    expect(before.body.items.some((i: { status: string }) => i.status === "missing")).toBe(true);
    await call("POST", `${NS}/team-b/prerequisites/fix`, { token });
    const after = await call("GET", `${NS}/team-b/prerequisites`, { token });
    expect(after.body.items.every((i: { status: string }) => i.status !== "missing")).toBe(true);
  });

  it("runs a round over the event stream, and replays without duplicates", async () => {
    const token = await login();
    const s = await call("POST", `${NS}/team-a/apps/tickets/sessions`, { token });
    expect(s.status).toBe(201);
    const id = s.body.id;
    expect((await call("POST", `${NS}/team-a/apps/tickets/sessions`, { token })).status).toBe(200);

    expect((await call("POST", `/api/v1/sessions/${id}/messages`, { token, json: { text: "add a comments page" } })).body).toEqual({ round: 1 });
    expect((await call("POST", `/api/v1/sessions/${id}/messages`, { token, json: { text: "again" } })).body.error.code).toBe("ROUND_RUNNING");
    const live = await readEvents(token, id, (t) => t.includes("round.committed"));
    const types = live.map((e) => e.type);
    for (const t of ["session.started", "round.started", "tool.call", "file.streaming", "file.written", "check.started", "check.finished", "round.committed"]) {
      expect(types).toContain(t);
    }
    const written = live.find((e) => e.type === "file.written")!.data.path as string;
    const files = await call("GET", `/api/v1/sessions/${id}/files`, { token });
    expect(files.body.items).toContain(written);
    const content = await call("GET", `/api/v1/sessions/${id}/files/${written}`, { token });
    expect(content.status).toBe(200);
    expect(String(content.body)).toContain("export function");

    const persisted = live.filter((e) => e.seq > 0);
    const last = persisted.at(-1)!.seq;
    const mid = persisted[1]!.seq;
    const replay = await readEvents(token, id, (t) => t.includes("round.committed"), mid);
    expect(replay.every((e) => e.seq === 0 || e.seq > mid)).toBe(true);
    expect(replay.filter((e) => e.seq > 0).map((e) => e.seq)).toEqual(persisted.filter((e) => e.seq > mid).map((e) => e.seq));
    expect(replay.at(-1)!.seq).toBe(last);
  });

  it("a request with 'fail' fails its checks", async () => {
    const token = await login();
    const id = (await call("POST", `${NS}/team-a/apps/tickets/sessions`, { token })).body.id;
    await call("POST", `/api/v1/sessions/${id}/messages`, { token, json: { text: "please fail" } });
    const evs = await readEvents(token, id, (t) => t.includes("round.failed"));
    expect(evs.at(-1)!.data).toMatchObject({ reason: "checks_failed" });
  });

  it("an app held by another user is LOCKED", async () => {
    const token = await login();
    const r = await call("POST", `${NS}/team-a/apps/billing/sessions`, { token });
    expect([r.status, r.body.error.code, r.body.error.owner]).toEqual([409, "LOCKED", "bob"]);
  });

  it("other users' sessions are not found", async () => {
    const alice = await login("alice");
    const id = (await call("POST", `${NS}/team-a/apps/tickets/sessions`, { token: alice })).body.id;
    const carol = await login("carol");
    expect((await call("GET", `/api/v1/sessions/${id}`, { token: carol })).status).toBe(404);
  });

  it("publishes advance building → deploying → live with time", async () => {
    const token = await login();
    const p = await call("POST", `${NS}/team-a/apps/tickets/publish`, { token });
    expect([p.status, p.body.phase]).toEqual([202, "building"]);
    const phase = async () => (await call("GET", `${NS}/team-a/apps/tickets/publishes/${p.body.id}`, { token })).body.phase;
    now += 9_000;
    expect(await phase()).toBe("deploying");
    now += 9_000;
    expect(await phase()).toBe("live");
    const list = await call("GET", `${NS}/team-a/apps/tickets/publishes`, { token });
    expect(list.body.items[0].id).toBe(p.body.id);
    const blocked = await call("POST", `${NS}/team-b/apps`, { token, json: { name: "z" } });
    expect(blocked.status).toBe(201);
    expect((await call("POST", `${NS}/team-b/apps/z/publish`, { token })).body.error.code).toBe("PREREQUISITES_MISSING");
  });

  it("hands the app-login page a form to post", async () => {
    const token = await login();
    const state = "s".repeat(43);
    const r = await call("POST", "/api/v1/app-login", { token, json: { app: "cluster-a/team-a/tickets", state, return: "/notes" } });
    expect(r.status).toBe(200);
    expect(r.body.action).toMatch(/\/__mock\/app-callback$/);
    expect(r.body.fields).toMatchObject({ state, return: "/notes" });
    expect((await call("POST", "/api/v1/app-login", { token, json: { app: "cluster-a/team-a/tickets", state: "short", return: "/" } })).body.error.code).toBe(
      "INVALID_STATE",
    );
  });
});
