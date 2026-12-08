import { describe, expect, it } from "vitest";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { loadManifest, ManifestError, parseManifest } from "../src/manifest.js";

const valid = `
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata:
  name: tickets
spec:
  template:
    name: ts-react-hono
    version: "1"
  service:
    env:
      - name: LOG_LEVEL
        value: info
  functions:
    - name: daily-report
      triggers:
        - type: cron
          schedule: "0 8 * * *"
        - type: http
          method: POST
          path: /run
  entities:
    - name: Ticket
      fields:
        title: { type: string, required: true }
        status: { type: string, enum: [open, closed] }
        createdOn: { type: datetime }
  auth:
    allowedGroups: [team-a]
`;

function issuesOf(yamlText: string): string[] {
  try {
    parseManifest(yamlText);
  } catch (err) {
    expect(err).toBeInstanceOf(ManifestError);
    return (err as ManifestError).issues;
  }
  throw new Error("expected parseManifest to throw");
}

describe("parseManifest", () => {
  it("parses a full valid manifest and applies defaults", () => {
    const m = parseManifest(valid);
    expect(m.metadata.name).toBe("tickets");
    expect(m.spec.service.port).toBe(8080);
    expect(m.spec.auth.enabled).toBe(true);
    expect(m.spec.entities?.[0]?.fields["title"]?.required).toBe(true);
    expect(m.spec.functions?.[0]?.triggers).toHaveLength(2);
  });

  it("defaults service and auth when absent", () => {
    const m = parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: a }
spec:
  template: { name: ts-react-hono, version: "1" }
`);
    expect(m.spec.service.port).toBe(8080);
    expect(m.spec.auth.enabled).toBe(true);
  });

  it.each([
    ["top level", valid + "extra: 1\n"],
    ["spec", valid.replace("  auth:", "  bogus: 1\n  auth:")],
    ["entity", valid.replace("    - name: Ticket\n", "    - name: Ticket\n      color: red\n")],
    ["field", valid.replace("title: { type: string, required: true }", "title: { type: string, unique: true }")],
  ])("rejects an unknown field at %s", (_level, text) => {
    expect(issuesOf(text).length).toBeGreaterThan(0);
  });

  it("rejects duplicate entity names", () => {
    const text = valid.replace(
      "  auth:",
      "    - name: Ticket\n      fields:\n        title: { type: string }\n  auth:",
    );
    expect(issuesOf(text).join("\n")).toMatch(/duplicate entity "Ticket"/);
  });

  it("rejects duplicate function names", () => {
    const text = valid.replace(
      "  entities:",
      "    - name: daily-report\n      triggers:\n        - type: cron\n          schedule: \"* * * * *\"\n  entities:",
    );
    expect(issuesOf(text).join("\n")).toMatch(/duplicate function "daily-report"/);
  });

  it.each([
    ["entity ticket", valid.replace("name: Ticket", "name: ticket")],
    ["field Title", valid.replace("title: {", "Title: {")],
    ["field a.b", valid.replace("title: {", "\"a.b\": {")],
    ["function My_Fn", valid.replace("name: daily-report", "name: My_Fn")],
    ["app name", valid.replace("name: tickets", "name: Tickets")],
  ])("rejects bad name: %s", (_what, text) => {
    expect(issuesOf(text).length).toBeGreaterThan(0);
  });

  it.each(["id", "createdAt", "updatedAt"])("rejects the reserved field name %s", (name) => {
    expect(issuesOf(valid.replace("title: {", `${name}: {`)).join("\n")).toMatch(new RegExp(`reserved field "${name}"`));
  });

  it.each(["constructor", "toString", "hasOwnProperty", "valueOf", "isPrototypeOf"])("rejects the Object.prototype field name %s", (name) => {
    expect(issuesOf(valid.replace("title: {", `${name}: {`)).join("\n")).toMatch(new RegExp(`reserved field "${name}"`));
  });

  it("rejects a wrong apiVersion", () => {
    expect(issuesOf(valid.replace("v1alpha1", "v9")).length).toBeGreaterThan(0);
  });

  it("requires schedule on cron triggers and method and path on http triggers", () => {
    expect(issuesOf(valid.replace('          schedule: "0 8 * * *"\n', "")).length).toBeGreaterThan(0);
    expect(issuesOf(valid.replace("          method: POST\n", "")).length).toBeGreaterThan(0);
    expect(issuesOf(valid.replace("          path: /run\n", "")).length).toBeGreaterThan(0);
  });

  it("rejects text that is not YAML", () => {
    expect(issuesOf("a: [").length).toBeGreaterThan(0);
  });
});

describe("loadManifest", () => {
  it("prefers RCS_MANIFEST_JSON, which function bundles carry instead of a file", () => {
    const json = JSON.stringify(parseManifest(valid));
    process.env.RCS_MANIFEST_JSON = json;
    try {
      expect(loadManifest().metadata.name).toBe("tickets");
    } finally {
      delete process.env.RCS_MANIFEST_JSON;
    }
  });

  // The same files are checked by studio's Go validator (internal/manifest), so the two cannot drift apart.
  it("agrees with the shared fixtures", () => {
    const root = join(import.meta.dirname, "..", "..", "schema", "testdata");
    for (const file of readdirSync(join(root, "valid"))) {
      expect(() => parseManifest(readFileSync(join(root, "valid", file), "utf8")), file).not.toThrow();
    }
    for (const file of readdirSync(join(root, "invalid"))) {
      const text = readFileSync(join(root, "invalid", file), "utf8");
      const expected = text.split("\n")[0]!.replace("# expect: ", "");
      expect(issuesOf(text).join("\n"), file).toContain(expected);
    }
  });
});
