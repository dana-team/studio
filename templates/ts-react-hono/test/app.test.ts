import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

const dir = mkdtempSync(join(tmpdir(), "rcs-template-"));
Object.assign(process.env, {
  RCS_MANIFEST_PATH: join(import.meta.dirname, "..", "rcs-app.yaml"),
  RCS_DATA_PROVIDER: "sqlite",
  RCS_DATA_SQLITE_PATH: join(dir, "app.db"),
  RCS_DATA_TOKEN: "test-token",
  RCS_AUTH_MODE: "preview",
  RCS_PREVIEW_USER: "alice",
  RCS_PREVIEW_GROUPS: "team-a",
});

const { createApp } = await import("../server/app.js");
let app: Awaited<ReturnType<typeof createApp>>;

beforeAll(() => {
  app = createApp();
});

afterAll(() => rmSync(dir, { recursive: true, force: true }));

const json = { "content-type": "application/json" };

describe("template app", () => {
  it("GET /api/me returns the preview user", async () => {
    const res = await app.request("/api/me");
    expect(await res.json()).toEqual({ username: "alice", groups: ["team-a"] });
  });

  it("creates, lists and toggles notes", async () => {
    const created = await app.request("/api/notes", { method: "POST", headers: json, body: JSON.stringify({ title: "Buy milk" }) });
    expect(created.status).toBe(201);
    const note = (await created.json()) as { id: string; title: string };
    const list = (await (await app.request("/api/notes")).json()) as { id: string }[];
    expect(list.map((n) => n.id)).toContain(note.id);
    const toggled = await app.request(`/api/notes/${note.id}`, { method: "PATCH", headers: json, body: JSON.stringify({ done: true }) });
    expect(await toggled.json()).toMatchObject({ id: note.id, done: true });
  });

  it("answers 400 with issues for a note without a title", async () => {
    const res = await app.request("/api/notes", { method: "POST", headers: json, body: "{}" });
    expect(res.status).toBe(400);
    expect(((await res.json()) as { issues: string[] }).issues.join()).toMatch(/title/);
  });

  it("serves the internal data endpoint only with the token", async () => {
    expect((await app.request("/_rcs/data/Note/_list", { method: "POST", body: "{}" })).status).toBe(401);
    const ok = await app.request("/_rcs/data/Note/_list", { method: "POST", body: "{}", headers: { authorization: "Bearer test-token" } });
    expect(ok.status).toBe(200);
  });
});
