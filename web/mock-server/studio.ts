// Studio's own API, mocked in memory: apps, prerequisites, editing sessions
// with their event stream and a fake coding agent, publishes, and the login
// broker's /api/v1/app-login. Shapes follow internal/api.
import { randomBytes } from "node:crypto";
import type { ServerResponse } from "node:http";
import type { App, Publish, Session } from "../src/api/types.ts";
import { CLUSTER, namespace } from "./backend.ts";
import { fail, route, send, str, type Ctx, type Route, type User } from "./http.ts";

export interface StudioOptions {
  now: () => number;
  /** Delay between the fake agent's steps (ms). */
  agentDelayMs: number;
  keepaliveMs: number;
}

interface Event {
  seq: number;
  type: string;
  at: string;
  data: unknown;
}

interface MockSession extends Session {
  files: Map<string, string>;
  events: Event[];
  seq: number;
  listeners: Set<(e: Event) => void>;
  round: number;
  running?: { cancel(): void };
}

interface MockPublish extends Publish {
  /** "sync" publishes go faster; failed ones stop at building. */
  startedMs: number;
}

const NAME = /^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$/;
const STATE = /^[A-Za-z0-9_-]{43}$/;
const LOCK_TTL_MS = 2 * 60 * 1000;
const BUILD_MS = 8_000;
const DEPLOY_MS = 8_000;

const id = (n = 8) => randomBytes(n).toString("hex");

function skeleton(name: string): Map<string, string> {
  const title = name.charAt(0).toUpperCase() + name.slice(1);
  return new Map([
    [
      "rcs-app.yaml",
      `apiVersion: studio.rcs.dana.io/v1alpha1\nkind: App\nmetadata:\n  name: ${name}\nspec:\n  template: { name: ts-react-hono, version: "1" }\n  auth: { enabled: true }\n  entities:\n    - name: Note\n      fields:\n        title: { type: string, required: true }\n        done: { type: boolean }\n`,
    ],
    ["package.json", `{\n  "name": "${name}",\n  "private": true,\n  "type": "module"\n}\n`],
    ["server/app.ts", `import { Hono } from "hono";\nimport { rcsAuth, currentUser } from "@rcs/sdk/auth";\n\nexport function createApp() {\n  const app = new Hono();\n  app.use("*", rcsAuth());\n  app.get("/api/me", (c) => c.json(currentUser(c)));\n  return app;\n}\n`],
    ["shared/entities.ts", `export interface Note {\n  title: string;\n  done?: boolean;\n}\n`],
    ["web/src/App.tsx", `export function App() {\n  return <h1>${title}</h1>;\n}\n`],
  ]);
}

export class Studio {
  private readonly apps = new Map<string, App & { files: Map<string, string> }>();
  private readonly sessions = new Map<string, MockSession>();
  private readonly locks = new Map<string, { sessionId: string; owner: string; expires: number }>();
  private readonly publishes = new Map<string, MockPublish>();
  /** Namespaces with a missing, fixable prerequisite. */
  private readonly unready = new Set(["team-b"]);
  private readonly timers = new Set<ReturnType<typeof setTimeout>>();
  private readonly o: StudioOptions;

  constructor(o: StudioOptions) {
    this.o = o;
    this.seed();
  }

  close(): void {
    for (const t of this.timers) clearTimeout(t);
    this.timers.clear();
  }

  private iso(): string {
    return new Date(this.o.now()).toISOString();
  }

  private seed(): void {
    const t = Date.parse("2026-12-01T09:00:00Z");
    for (const [name, by] of [
      ["tickets", "alice"],
      ["billing", "bob"],
    ] as const) {
      this.addApp("team-a", name, by, new Date(t).toISOString());
    }
    const live: MockPublish = {
      id: "pub-seed",
      appId: `${CLUSTER}/team-a/tickets`,
      kind: "publish",
      commitSha: "4f1c2e9a7b3d",
      phase: "live",
      message: "live",
      startedBy: "alice",
      startedAt: new Date(t + 3_600_000).toISOString(),
      updatedAt: new Date(t + 3_700_000).toISOString(),
      startedMs: t,
    };
    this.publishes.set(live.id, live);
    // bob is editing billing: opening it answers 409 LOCKED.
    const bobs = this.newSession(this.apps.get(`${CLUSTER}/team-a/billing`)!, "bob");
    this.locks.set(bobs.appId, { sessionId: bobs.id, owner: "bob", expires: Number.MAX_SAFE_INTEGER });
  }

  private addApp(ns: string, name: string, by: string, at: string) {
    const app = {
      id: `${CLUSTER}/${ns}/${name}`,
      cluster: CLUSTER,
      namespace: ns,
      name,
      cloneUrl: `https://gitlab.mock/rcs-apps/${CLUSTER}/${ns}/${name}.git`,
      webUrl: `https://gitlab.mock/rcs-apps/${CLUSTER}/${ns}/${name}`,
      template: "ts-react-hono",
      templateVersion: "1",
      createdBy: by,
      createdAt: at,
      functions: [],
      appUrl: `https://${name}-${ns}.apps.mock`,
      files: skeleton(name),
    };
    this.apps.set(app.id, app);
    return app;
  }

  private newSession(app: App & { files: Map<string, string> }, owner: string): MockSession {
    const s: MockSession = {
      id: `sess-${id()}`,
      appId: app.id,
      owner,
      status: "active",
      workspaceUrl: "",
      draftHead: id(20),
      createdAt: this.iso(),
      lastSeen: this.iso(),
      files: new Map(app.files),
      events: [],
      seq: 0,
      listeners: new Set(),
      round: 0,
    };
    this.sessions.set(s.id, s);
    this.emit(s, "session.started", { appId: app.id, draftHead: s.draftHead });
    return s;
  }

  // ── events ──

  private emit(s: MockSession, type: string, data: unknown, persist = true): void {
    const e: Event = { seq: persist ? ++s.seq : 0, type, at: this.iso(), data };
    if (persist) s.events.push(e);
    for (const l of s.listeners) l(e);
  }

  private stream(ctx: Ctx, s: MockSession): void {
    const after = Math.max(Number(ctx.req.headers["last-event-id"] ?? 0) || 0, Number(ctx.query.get("after") ?? 0) || 0);
    const res = ctx.res;
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", "x-accel-buffering": "no" });
    const write = (e: Event) => res.write(`${e.seq > 0 ? `id: ${e.seq}\n` : ""}event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`);
    for (const e of s.events) if (e.seq > after) write(e);
    s.listeners.add(write);
    const keepalive = setInterval(() => res.write(": keepalive\n\n"), this.o.keepaliveMs);
    ctx.req.on("close", () => {
      clearInterval(keepalive);
      s.listeners.delete(write);
    });
  }

  // ── the fake agent ──

  private later(ms: number, f: () => void): void {
    const t = setTimeout(() => {
      this.timers.delete(t);
      f();
    }, ms);
    this.timers.add(t);
  }

  /** Runs steps one after another, agentDelayMs apart; cancel stops the rest. */
  private run(s: MockSession, steps: (() => void)[], onCancel: () => void): void {
    let cancelled = false;
    s.running = {
      cancel: () => {
        cancelled = true;
        s.running = undefined;
        onCancel();
      },
    };
    const next = (i: number) => {
      if (cancelled || i >= steps.length) return;
      steps[i]!();
      this.later(this.o.agentDelayMs, () => next(i + 1));
    };
    this.later(this.o.agentDelayMs, () => next(0));
  }

  private round(s: MockSession, request: string): number {
    const n = ++s.round;
    const words = request.toLowerCase().match(/[a-z]+/g) ?? ["page"];
    const noun = words.filter((w) => w.length > 3 && !["please", "add", "make", "with", "that"].includes(w)).at(-1) ?? "page";
    const component = noun.charAt(0).toUpperCase() + noun.slice(1);
    const path = `web/src/${component}.tsx`;
    const content = `import { useEffect, useState } from "react";\n\n// ${request.replace(/\n/g, " ")}\nexport function ${component}() {\n  const [items, setItems] = useState<string[]>([]);\n  useEffect(() => {\n    fetch("/api/${noun}").then((r) => r.json()).then(setItems);\n  }, []);\n  return (\n    <section>\n      <h2>${component}</h2>\n      <ul>{items.map((i) => <li key={i}>{i}</li>)}</ul>\n    </section>\n  );\n}\n`;
    const fails = /\bfail/.test(request.toLowerCase());
    const say = `I'll add a ${component} component and wire it into the app.`;
    const steps: (() => void)[] = [
      () => this.emit(s, "round.started", { round: n, request }),
      ...say.match(/.{1,12}/g)!.map((d) => () => this.emit(s, "model.text", { delta: d }, false)),
      () => this.emit(s, "tool.call", { id: `call-${n}-1`, name: "read_file", path: "rcs-app.yaml" }),
      () => this.emit(s, "tool.call", { id: `call-${n}-2`, name: "write_file", path }),
      ...content.match(/[\s\S]{1,48}/g)!.map((d) => () => this.emit(s, "file.streaming", { path, delta: d }, false)),
      () => {
        s.files.set(path, content);
        this.emit(s, "file.written", { path, bytes: content.length });
      },
      () => this.emit(s, "preview.log", { line: `[vite] hmr update /src/${component}.tsx` }, false),
      () => this.emit(s, "tool.call", { id: `call-${n}-3`, name: "finish", path: "" }),
    ];
    for (const check of ["typecheck", "test", "build"]) {
      const bad = fails && check === "test";
      steps.push(() => this.emit(s, "check.started", { name: check }));
      steps.push(() =>
        this.emit(s, "check.finished", { name: check, exitCode: bad ? 1 : 0, timedOut: false, outputTail: bad ? `FAIL test/${noun}.test.ts\n  expected 2 items, got 0` : "" }),
      );
      if (bad) break;
    }
    steps.push(() => {
      s.running = undefined;
      if (fails) {
        this.emit(s, "round.failed", {
          round: n,
          reason: "checks_failed",
          message: "test kept failing after 3 attempts",
          checks: [{ check: "test", exitCode: 1, timedOut: false, output: `FAIL test/${noun}.test.ts\n  expected 2 items, got 0` }],
        });
      } else {
        s.draftHead = id(20);
        this.emit(s, "round.committed", { round: n, sha: s.draftHead, summary: `Added ${component} (${path}). It lists ${noun} from /api/${noun}.` });
      }
    });
    this.run(s, steps, () => this.emit(s, "round.failed", { round: n, reason: "cancelled", message: "The round was cancelled. Changes made so far are kept." }));
    return n;
  }

  // ── publishes ──

  private advance(p: MockPublish): MockPublish {
    if (p.phase === "live" || p.phase === "failed" || p.phase === "superseded") return p;
    const newest = [...this.publishes.values()].filter((x) => x.appId === p.appId).sort((a, b) => b.startedMs - a.startedMs)[0];
    if (newest && newest.id !== p.id) Object.assign(p, { phase: "superseded", message: "replaced by a later publish", updatedAt: this.iso() });
    else {
      const elapsed = this.o.now() - p.startedMs;
      const phase = elapsed < BUILD_MS ? "building" : elapsed < BUILD_MS + DEPLOY_MS ? "deploying" : "live";
      const message = phase === "building" ? `building ${p.commitSha.slice(0, 7)}` : phase === "deploying" ? "waiting for the app to run the new image" : "live";
      if (phase !== p.phase) Object.assign(p, { phase, message, updatedAt: this.iso() });
    }
    return p;
  }

  private startPublish(ctx: Ctx, kind: "publish" | "sync"): void {
    const app = this.app(ctx);
    if (!app || !this.editable(ctx)) return;
    if (this.unready.has(app.namespace)) {
      return fail(ctx.res, 412, "PREREQUISITES_MISSING", `namespace ${app.namespace} is missing what studio needs to publish; fix the prerequisites first`);
    }
    const p: MockPublish = {
      id: `pub-${id()}`,
      appId: app.id,
      kind,
      commitSha: id(20),
      phase: "building",
      message: "waiting for the build to start",
      startedBy: ctx.user!.username,
      startedAt: this.iso(),
      updatedAt: this.iso(),
      startedMs: this.o.now(),
    };
    this.publishes.set(p.id, p);
    send(ctx.res, 202, strip(p));
  }

  // ── lookups ──

  /** The app named by the route, after the namespace checks; answers 404 itself. */
  private app(ctx: Ctx) {
    if (!this.nsOK(ctx)) return undefined;
    const app = this.apps.get(`${ctx.params.cluster}/${ctx.params.namespace}/${ctx.params.app}`);
    if (!app) fail(ctx.res, 404, "NOT_FOUND", "not found");
    return app;
  }

  private nsOK(ctx: Ctx): boolean {
    if (ctx.params.cluster !== CLUSTER) {
      fail(ctx.res, 404, "NOT_FOUND", `unknown cluster ${ctx.params.cluster}`);
      return false;
    }
    if (!namespace(ctx.params.namespace!)) {
      fail(ctx.res, 403, "FORBIDDEN", `${ctx.user!.username} cannot read namespace ${ctx.params.namespace}`);
      return false;
    }
    return true;
  }

  private editable(ctx: Ctx): boolean {
    if (namespace(ctx.params.namespace!)?.canEdit) return true;
    fail(ctx.res, 403, "EDIT_FORBIDDEN", `you can read namespace ${ctx.params.namespace} but not change it; studio needs edit rights there`);
    return false;
  }

  /** The caller's session; answers 404 itself, as studio does for others' sessions. */
  private session(ctx: Ctx): MockSession | undefined {
    const s = this.sessions.get(ctx.params.id!);
    if (!s || s.owner !== ctx.user!.username) {
      fail(ctx.res, 404, "NOT_FOUND", "not found");
      return undefined;
    }
    return s;
  }

  private active(ctx: Ctx): MockSession | undefined {
    const s = this.session(ctx);
    if (s && s.status !== "active") {
      fail(ctx.res, 410, "SESSION_ENDED", "this session has ended; open the editor again");
      return undefined;
    }
    return s;
  }

  routes(): Route[] {
    const NS = "/api/v1/clusters/:cluster/namespaces/:namespace";
    const SES = "/api/v1/sessions/:id";
    return [
      route("GET", `${NS}/prerequisites`, (ctx) => {
        if (!this.nsOK(ctx)) return;
        send(ctx.res, 200, { items: this.prereqs(ctx.params.namespace!) });
      }),
      route("POST", `${NS}/prerequisites/fix`, (ctx) => {
        if (!this.nsOK(ctx) || !this.editable(ctx)) return;
        this.unready.delete(ctx.params.namespace!);
        send(ctx.res, 200, { items: this.prereqs(ctx.params.namespace!) });
      }),
      route("GET", `${NS}/apps`, (ctx) => {
        if (!this.nsOK(ctx)) return;
        const items = [...this.apps.values()].filter((a) => a.namespace === ctx.params.namespace).sort((a, b) => a.name.localeCompare(b.name));
        send(ctx.res, 200, { items: items.map(strip) });
      }),
      route("POST", `${NS}/apps`, (ctx) => {
        if (!this.nsOK(ctx) || !this.editable(ctx)) return;
        const name = str(ctx.body, "name");
        if (!NAME.test(name) || name.startsWith("studio-")) {
          return fail(ctx.res, 400, "INVALID_NAME", "an app name is 1 to 40 lowercase letters, digits and dashes, starting with a letter and not ending with a dash");
        }
        if (this.apps.has(`${CLUSTER}/${ctx.params.namespace}/${name}`)) return fail(ctx.res, 409, "NAME_TAKEN", `an app named ${name} already exists here`);
        const app = this.addApp(ctx.params.namespace!, name, ctx.user!.username, this.iso());
        const warnings = this.unready.has(app.namespace) ? [`repository access for ${app.namespace} could not be synced yet; it is retried by the access-sync job`] : [];
        send(ctx.res, 201, { app: strip(app), warnings });
      }),
      route("GET", `${NS}/apps/:app`, (ctx) => {
        const app = this.app(ctx);
        if (app) send(ctx.res, 200, strip(app));
      }),
      route("POST", `${NS}/apps/:app/sessions`, (ctx) => {
        const app = this.app(ctx);
        if (!app || !this.editable(ctx)) return;
        const me = ctx.user!.username;
        const lock = this.locks.get(app.id);
        if (lock && lock.owner !== me && lock.expires > this.o.now()) {
          return fail(ctx.res, 409, "LOCKED", `${lock.owner} is editing this app`, { owner: lock.owner, expiresAt: new Date(Math.min(lock.expires, this.o.now() + LOCK_TTL_MS)).toISOString() });
        }
        const mine = lock && this.sessions.get(lock.sessionId);
        if (mine && mine.owner === me && mine.status === "active") return send(ctx.res, 200, strip(mine));
        const s = this.newSession(app, me);
        this.locks.set(app.id, { sessionId: s.id, owner: me, expires: this.o.now() + LOCK_TTL_MS });
        send(ctx.res, 201, strip(s));
      }),
      route("POST", `${NS}/apps/:app/publish`, (ctx) => this.startPublish(ctx, "publish")),
      route("POST", `${NS}/apps/:app/sync`, (ctx) => this.startPublish(ctx, "sync")),
      route("GET", `${NS}/apps/:app/publishes`, (ctx) => {
        const app = this.app(ctx);
        if (!app) return;
        const items = [...this.publishes.values()].filter((p) => p.appId === app.id).sort((a, b) => b.startedMs - a.startedMs);
        send(ctx.res, 200, { items: items.map(strip) });
      }),
      route("GET", `${NS}/apps/:app/publishes/:pub`, (ctx) => {
        const app = this.app(ctx);
        if (!app) return;
        const p = this.publishes.get(ctx.params.pub!);
        if (!p || p.appId !== app.id) return fail(ctx.res, 404, "NOT_FOUND", "not found");
        send(ctx.res, 200, strip(this.advance(p)));
      }),

      route("GET", SES, (ctx) => {
        const s = this.session(ctx);
        if (s) send(ctx.res, 200, { session: strip(s), rounds: [] });
      }),
      route("DELETE", SES, (ctx) => {
        const s = this.session(ctx);
        if (!s) return;
        if (s.status === "active") {
          s.running?.cancel();
          s.status = "ended";
          const lock = this.locks.get(s.appId);
          if (lock?.sessionId === s.id) this.locks.delete(s.appId);
          this.emit(s, "session.ended", { reason: "ended" });
        }
        send(ctx.res, 204);
      }),
      route("POST", `${SES}/messages`, (ctx) => {
        const s = this.active(ctx);
        if (!s) return;
        const text = str(ctx.body, "text").trim();
        if (!text) return fail(ctx.res, 400, "INVALID_BODY", 'send {"text": "<your request>"}');
        if (s.running) return fail(ctx.res, 409, "ROUND_RUNNING", "a round is already running in this session; wait for it or cancel it");
        send(ctx.res, 202, { round: this.round(s, text) });
      }),
      route("POST", `${SES}/cancel`, (ctx) => {
        const s = this.session(ctx);
        if (!s) return;
        s.running?.cancel();
        send(ctx.res, 204);
      }),
      route("POST", `${SES}/heartbeat`, (ctx) => {
        const s = this.active(ctx);
        if (!s) return;
        const lock = this.locks.get(s.appId);
        if (lock && lock.sessionId !== s.id) return fail(ctx.res, 409, "LOCKED", `${lock.owner} took this app over`, { owner: lock.owner, expiresAt: new Date(lock.expires).toISOString() });
        const expires = this.o.now() + LOCK_TTL_MS;
        this.locks.set(s.appId, { sessionId: s.id, owner: s.owner, expires });
        s.lastSeen = this.iso();
        send(ctx.res, 200, { expiresAt: new Date(expires).toISOString() });
      }),
      route("GET", `${SES}/files`, (ctx) => {
        const s = this.session(ctx);
        if (s) send(ctx.res, 200, { items: [...s.files.keys()].sort() });
      }),
      route("GET", `${SES}/files/*path`, (ctx) => {
        const s = this.session(ctx);
        if (!s) return;
        const content = s.files.get(ctx.params.path!);
        if (content === undefined) return fail(ctx.res, 404, "NOT_FOUND", "not found");
        ctx.res.writeHead(200, { "content-type": "application/octet-stream", "x-content-type-options": "nosniff" }).end(content);
      }),
      route("POST", `${SES}/preview-link`, (ctx) => {
        const s = this.active(ctx);
        if (s) send(ctx.res, 200, { url: `${ctx.origin}/__mock/preview/${s.id}?t=${id(4)}` });
      }),
      route("GET", `${SES}/events`, (ctx) => {
        const s = this.session(ctx);
        if (s) this.stream(ctx, s);
      }),

      route("POST", "/api/v1/app-login", (ctx) => {
        const app = this.apps.get(str(ctx.body, "app"));
        if (str(ctx.body, "app").split("/").length !== 3) return fail(ctx.res, 400, "INVALID_REQUEST", "app must be <cluster>/<namespace>/<app>");
        if (!STATE.test(str(ctx.body, "state"))) return fail(ctx.res, 400, "INVALID_STATE", "the app's login state is missing or malformed; open the app again");
        if (!app) return fail(ctx.res, 404, "NOT_FOUND", "unknown app");
        // Users outside the app's namespace teams may not use it (try "carol").
        if (!ctx.user!.groups.length) return fail(ctx.res, 403, "NOT_ALLOWED", "you are not allowed to use this app");
        send(ctx.res, 200, {
          action: `${ctx.origin}/__mock/app-callback`,
          fields: { token: `mock-app-token-${id(8)}`, state: str(ctx.body, "state"), return: str(ctx.body, "return") || "/" },
        });
      }),
      route("GET", "/.well-known/jwks.json", ({ res }) => send(res, 200, { keys: [] }), { auth: false }),

      // Pages the mock serves in place of real apps and workspaces.
      route("GET", "/__mock/preview/:id", ({ res, params }) => this.previewPage(res, params.id!), { auth: false }),
      route("POST", "/__mock/app-callback", ({ res, body }) => page(res, "Logged in to the app", `<p>The app's callback got a token for state <code>${esc(str(body, "state"))}</code> and would return you to <code>${esc(str(body, "return"))}</code>.</p>`), { auth: false }),
    ];
  }

  private prereqs(ns: string) {
    const missing = this.unready.has(ns);
    return [
      { id: "registry-secret", status: missing ? "missing" : "ok", message: missing ? `Secret studio-registry is missing in ${ns}` : "Secret studio-registry is present", fixable: missing },
      { id: "git-secret", status: "ok", message: "Secret studio-git is present", fixable: false },
      { id: "cfunc-pool", status: "ok", message: "cfunc pool studio-node exists", fixable: false },
      { id: "nfs", status: "info", message: "apps keep their data on nfs.mock:/exports/rcs-apps", fixable: false },
    ];
  }

  private previewPage(res: ServerResponse, sessionId: string): void {
    const s = this.sessions.get(sessionId);
    if (!s) return page(res, "Workspace not found", "<p>This preview link belongs to no session.</p>");
    const files = [...s.files.keys()].sort().map((f) => `<li><code>${esc(f)}</code></li>`).join("");
    page(res, `Preview of ${esc(s.appId)}`, `<p>The mock has no real workspace; the app's files are:</p><ul>${files}</ul><p>Rounds so far: ${s.round}.</p>`);
  }
}

function page(res: ServerResponse, title: string, body: string): void {
  res
    .writeHead(200, { "content-type": "text/html; charset=utf-8" })
    .end(`<!doctype html><meta charset="utf-8"><title>${title}</title><body style="font-family:system-ui;margin:2rem"><h1>${title}</h1>${body}</body>`);
}

function esc(s: string): string {
  return s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);
}

/** Drops the mock's own fields from an answer. */
function strip<T extends object>(x: T): Record<string, unknown> {
  const { files: _f, events: _e, seq: _s, listeners: _l, round: _r, running: _ru, startedMs: _m, ...rest } = x as Record<string, unknown>;
  return rest;
}
