import { mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { buildFunctions, MAX_BUNDLE_BYTES } from "../scripts/build-functions.mjs";

const templateDir = join(import.meta.dirname, "..");
let root: string;

// Inside the template, so the bundle resolves @dana-team/sdk from its node_modules.
function fixture(fnSource: string) {
  root = mkdtempSync(join(templateDir, ".test-"));
  writeFileSync(
    join(root, "rcs-app.yaml"),
    `apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: app }
spec:
  template: { name: ts-react-hono, version: "1" }
  functions:
    - name: hello
      triggers: [{ type: http, method: GET, path: /hi }]
  entities:
    - name: Note
      fields: { title: { type: string, required: true } }
`,
  );
  mkdirSync(join(root, "functions", "hello"), { recursive: true });
  writeFileSync(join(root, "functions", "hello", "index.ts"), fnSource);
}

afterEach(() => rmSync(root, { recursive: true, force: true }));

describe("build-functions", () => {
  it("bundles a function into one CJS file under 256 KiB that Fission can call", async () => {
    fixture(`
import { defineFunction } from "@dana-team/sdk/functions";
import { loadManifest } from "@dana-team/sdk/manifest";
export default defineFunction(async (req) => ({ body: { hi: req.query.name, app: loadManifest().metadata.name } }));
`);
    await buildFunctions(root);
    const out = join(root, "functions", "hello", "dist", "index.js");
    expect(statSync(out).size).toBeLessThanOrEqual(MAX_BUNDLE_BYTES);
    const fn = createRequire(import.meta.url)(out);
    expect(typeof fn).toBe("function");
    const res = await fn({ request: { method: "GET", path: "/hi", query: { name: "bob" }, headers: {} } });
    expect(JSON.parse(res.body)).toEqual({ hi: "bob", app: "app" });
  });

  // The manifest is validated at build time, so the YAML parser and the schema
  // validator stay out of the bundle and leave room for the app's own code.
  it("keeps a function that uses data small", async () => {
    fixture(`
import { defineFunction } from "@dana-team/sdk/functions";
import { data } from "@dana-team/sdk/data";
export default defineFunction(async () => ({ body: await data.entity("Note").list() }));
`);
    await buildFunctions(root);
    expect(statSync(join(root, "functions", "hello", "dist", "index.js")).size).toBeLessThan(64 * 1024);
  });

  // Functions use the http provider; loading node:sqlite at startup would make
  // them need Node >= 22.13 on the Fission image for nothing.
  it("does not load node:sqlite when a data function starts", async () => {
    fixture(`
import { defineFunction } from "@dana-team/sdk/functions";
import { data } from "@dana-team/sdk/data";
export default defineFunction(async () => ({ body: await data.entity("Note").list() }));
`);
    await buildFunctions(root);
    const bundle = readFileSync(join(root, "functions", "hello", "dist", "index.js"), "utf8");
    expect(bundle).not.toMatch(/require\(["']node:sqlite["']\)/);
    expect(bundle).not.toMatch(/from\s*["']node:sqlite["']/);
  });

  it("fails when a bundle is over the limit", async () => {
    fixture(`
import { defineFunction } from "@dana-team/sdk/functions";
const big = ${JSON.stringify("x".repeat(300_000))};
export default defineFunction(async () => ({ body: big.length }));
`);
    await expect(buildFunctions(root)).rejects.toThrow(/hello.*262144/);
  });
});
