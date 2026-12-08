import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";

const dir = mkdtempSync(join(tmpdir(), "rcs-prod-"));
const webRoot = join(dir, "web");
mkdirSync(join(webRoot, "assets"), { recursive: true });
writeFileSync(join(webRoot, "index.html"), "<!doctype html><title>App</title>");
writeFileSync(join(webRoot, "assets", "app.js"), "console.log(1)");
Object.assign(process.env, {
  RCS_MANIFEST_PATH: join(import.meta.dirname, "..", "rcs-app.yaml"),
  RCS_DATA_PROVIDER: "sqlite",
  RCS_DATA_SQLITE_PATH: join(dir, "app.db"),
  RCS_DATA_TOKEN: "test-token",
  RCS_AUTH_MODE: "preview",
});

const { createProductionApp } = await import("../server/production.js");
const app = createProductionApp(webRoot);
afterAll(() => rmSync(dir, { recursive: true, force: true }));

describe("production server", () => {
  it("serves the web app, its assets, and index.html for client-side routes", async () => {
    expect(await (await app.request("/")).text()).toContain("<title>App</title>");
    expect(await (await app.request("/assets/app.js")).text()).toBe("console.log(1)");
    expect(await (await app.request("/notes/42")).text()).toContain("<title>App</title>");
  });

  it("answers 404 for unknown API routes", async () => {
    const res = await app.request("/api/nope");
    expect(res.status).toBe(404);
    expect(await res.json()).toEqual({ error: "not found" });
  });

  // Functions are served by RCS functions, not by the app; /_fn exists only in
  // the preview. A UI that calls it must fail visibly, not get index.html.
  it("answers 404 for /_fn routes", async () => {
    const res = await app.request("/_fn/report/run", { method: "POST" });
    expect(res.status).toBe(404);
    expect(await res.json()).toMatchObject({ error: expect.stringContaining("functions") });
  });
});
