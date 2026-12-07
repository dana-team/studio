import { Hono } from "hono";
import { describe, expect, it, vi } from "vitest";
import { mountPreviewFunctions } from "../src/dev.js";
import { defineFunction, type FnRequest } from "../src/functions.js";
import { parseManifest } from "../src/manifest.js";

function fissionContext(req: Partial<{ method: string; path: string; query: Record<string, unknown>; headers: Record<string, unknown>; body: unknown }>) {
  return { request: { method: "GET", path: "/", query: {}, headers: {}, body: undefined, ...req }, response: {} };
}

describe("defineFunction", () => {
  it("adapts a Fission context and JSON-encodes object bodies", async () => {
    const fn = defineFunction(async (req) => ({ status: 201, body: { echo: req.body, q: req.query["a"], trigger: req.trigger } }));
    const res = await fn(fissionContext({ method: "POST", path: "/run", query: { a: "1" }, body: { x: 1 } }));
    expect(res.status).toBe(201);
    expect(res.headers["content-type"]).toBe("application/json");
    expect(JSON.parse(res.body as string)).toEqual({ echo: { x: 1 }, q: "1", trigger: "http" });
  });

  it("marks a cron invocation through X-Fission-Timer-Name", async () => {
    const seen: FnRequest[] = [];
    const fn = defineFunction(async (req) => void seen.push(req));
    const res = await fn(fissionContext({ headers: { "x-fission-timer-name": "daily-report-cron" } }));
    expect(seen[0]?.trigger).toBe("cron");
    expect(res.status).toBe(204);
  });

  it("passes string bodies through and defaults the status to 200", async () => {
    const fn = defineFunction(async () => ({ body: "hello", headers: { "content-type": "text/plain" } }));
    expect(await fn(fissionContext({}))).toEqual({ status: 200, headers: { "content-type": "text/plain" }, body: "hello" });
  });

  it("answers 500 without the error text when the handler throws", async () => {
    const fn = defineFunction(async () => {
      throw new Error("db password is hunter2");
    });
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    const res = await fn(fissionContext({}));
    spy.mockRestore();
    expect(res.status).toBe(500);
    expect(String(res.body)).not.toContain("hunter2");
  });
});

describe("mountPreviewFunctions", () => {
  const manifest = parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: tickets }
spec:
  template: { name: ts-react-hono, version: "1" }
  functions:
    - name: report
      triggers:
        - { type: http, method: POST, path: /run }
        - { type: cron, schedule: "0 8 * * *" }
`);
  const handler = defineFunction(async (req) => ({ body: { path: req.path, trigger: req.trigger, body: req.body } }));

  function preview() {
    const app = new Hono();
    mountPreviewFunctions(app, manifest, async () => handler);
    return app;
  }

  it("routes /_fn/<name><path> by method", async () => {
    const res = await preview().request("/_fn/report/run", { method: "POST", body: JSON.stringify({ a: 1 }), headers: { "content-type": "application/json" } });
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ path: "/run", trigger: "http", body: { a: 1 } });
    expect((await preview().request("/_fn/report/run", { method: "GET" })).status).toBe(404);
  });

  it("invokes POST /_rcs/cron/<name> as a cron trigger", async () => {
    const res = await preview().request("/_rcs/cron/report", { method: "POST" });
    expect(res.status).toBe(200);
    expect(await res.json()).toMatchObject({ trigger: "cron" });
    expect((await preview().request("/_rcs/cron/missing", { method: "POST" })).status).toBe(404);
  });
});
