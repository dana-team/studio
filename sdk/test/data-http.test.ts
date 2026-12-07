import { mkdtempSync, rmSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { serve, type ServerType } from "@hono/node-server";
import { Hono } from "hono";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createData, DataValidationError, dataEndpoint, dataFromEnv, HttpProvider, SqliteProvider } from "../src/data/index.js";
import { parseManifest } from "../src/manifest.js";

const manifest = parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: tickets }
spec:
  template: { name: ts-react-hono, version: "1" }
  entities:
    - name: Ticket
      fields:
        title: { type: string, required: true }
        priority: { type: number }
`);

const TOKEN = "s3cret-token";
let dir: string;
let backing: SqliteProvider;
let server: ServerType;
let baseUrl: string;

beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), "rcs-http-"));
  backing = new SqliteProvider(join(dir, "app.db"), manifest);
  const app = new Hono();
  app.route("/_rcs/data", dataEndpoint(backing, TOKEN));
  await new Promise<void>((resolve) => {
    server = serve({ fetch: app.fetch, port: 0 }, () => resolve());
  });
  baseUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/_rcs/data`;
});

afterEach(async () => {
  await new Promise((r) => server.close(r));
  await backing.close();
  rmSync(dir, { recursive: true, force: true });
});

describe("HttpProvider ↔ dataEndpoint ↔ SqliteProvider", () => {
  it("passes the CRUD scenario", async () => {
    const tickets = createData(new HttpProvider(baseUrl, TOKEN), manifest).entity<{ title: string; priority?: number }>("Ticket");
    const created = await tickets.create({ title: "a", priority: 2 });
    await tickets.create({ title: "b", priority: 1 });
    expect(await tickets.get(created.id)).toEqual(created);
    expect(await tickets.get("missing")).toBeNull();
    expect((await tickets.list({ orderBy: { field: "priority" } })).map((t) => t.title)).toEqual(["b", "a"]);
    expect(await tickets.update(created.id, { priority: 5 })).toMatchObject({ priority: 5, title: "a" });
    expect(await tickets.update("missing", { priority: 5 })).toBeNull();
    expect(await tickets.delete(created.id)).toBe(true);
    expect(await tickets.delete(created.id)).toBe(false);
  });

  it("rejects a missing or wrong token with 401", async () => {
    const missing = await fetch(`${baseUrl}/Ticket/_list`, { method: "POST", body: "{}" });
    expect(missing.status).toBe(401);
    const wrong = await fetch(`${baseUrl}/Ticket/_list`, { method: "POST", body: "{}", headers: { authorization: "Bearer nope" } });
    expect(wrong.status).toBe(401);
    const otherLength = await fetch(`${baseUrl}/Ticket/_list`, { method: "POST", body: "{}", headers: { authorization: `Bearer ${TOKEN}x` } });
    expect(otherLength.status).toBe(401);
  });

  it("maps DataValidationError to 400 with issues, and the client rethrows it", async () => {
    const res = await fetch(`${baseUrl}/Ticket`, {
      method: "POST",
      body: JSON.stringify({ priority: "high" }),
      headers: { authorization: `Bearer ${TOKEN}`, "content-type": "application/json" },
    });
    expect(res.status).toBe(400);
    const body = (await res.json()) as { issues: string[] };
    expect(body.issues.length).toBeGreaterThan(0);
    await expect(new HttpProvider(baseUrl, TOKEN).create("Ticket", { priority: "high" })).rejects.toBeInstanceOf(DataValidationError);
  });

  it("answers 400 for an unknown entity", async () => {
    await expect(new HttpProvider(baseUrl, TOKEN).list("Nope")).rejects.toBeInstanceOf(DataValidationError);
  });
});

describe("dataFromEnv", () => {
  it("throws naming RCS_DATA_URL when the http provider has no URL", () => {
    expect(() => dataFromEnv(manifest, { RCS_DATA_PROVIDER: "http", RCS_DATA_TOKEN: "t" })).toThrow(/RCS_DATA_URL/);
  });

  it("throws naming RCS_DATA_PROVIDER for an unknown provider", () => {
    expect(() => dataFromEnv(manifest, { RCS_DATA_PROVIDER: "mongo" })).toThrow(/RCS_DATA_PROVIDER/);
  });

  it("builds a sqlite-backed data from RCS_DATA_SQLITE_PATH", async () => {
    const data = dataFromEnv(manifest, { RCS_DATA_PROVIDER: "sqlite", RCS_DATA_SQLITE_PATH: join(dir, "env.db") });
    const created = await data.entity<{ title: string }>("Ticket").create({ title: "x" });
    expect(created.title).toBe("x");
    await data.provider.close();
  });
});
