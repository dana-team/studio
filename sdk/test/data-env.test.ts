import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { dataFromEnv, HttpProvider, mountedEnv } from "../src/data/index.js";
import { parseManifest } from "../src/manifest.js";

const manifest = parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: app }
spec:
  template: { name: ts-react-hono, version: "1" }
  entities:
    - name: Note
      fields:
        title: { type: string }
`);

let root: string;

function mount(ns: string, secret: string, files: Record<string, string>) {
  const dir = join(root, ns, secret);
  mkdirSync(dir, { recursive: true });
  for (const [k, v] of Object.entries(files)) writeFileSync(join(dir, k), v);
}

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "rcs-secrets-"));
});
afterEach(() => rmSync(root, { recursive: true, force: true }));

describe("mountedEnv", () => {
  it("reads the mounted runtime secret", () => {
    mount("ns1", "studio-rt-app", { RCS_DATA_PROVIDER: "http", RCS_DATA_URL: "https://data.example.com", RCS_DATA_TOKEN: "tok" });
    mount("ns1", "studio-rt-other", { RCS_DATA_URL: "https://wrong.example.com" });
    mount("ns1", "unrelated", { X: "1" });
    expect(mountedEnv("app", root)).toEqual({
      RCS_DATA_PROVIDER: "http",
      RCS_DATA_URL: "https://data.example.com",
      RCS_DATA_TOKEN: "tok",
    });
  });

  it("skips Kubernetes' hidden ..data entries", () => {
    mount("ns1", "studio-rt-app", { RCS_APP_ID: "c1/ns1/app" });
    mkdirSync(join(root, "ns1", "studio-rt-app", "..2026_12_10"), { recursive: true });
    expect(mountedEnv("app", root)).toEqual({ RCS_APP_ID: "c1/ns1/app" });
  });

  it("no mount gives {}", () => {
    expect(mountedEnv("app", root)).toEqual({});
    expect(mountedEnv("app", join(root, "missing"))).toEqual({});
  });

  it("two namespaces with the same app is an error", () => {
    mount("ns1", "studio-rt-app", { RCS_DATA_URL: "a" });
    mount("ns2", "studio-rt-app", { RCS_DATA_URL: "b" });
    expect(() => mountedEnv("app", root)).toThrow(/ns1\/studio-rt-app.*ns2\/studio-rt-app/);
  });
});

describe("dataFromEnv with a mounted secret", () => {
  it("uses the files when the environment has nothing", () => {
    mount("ns1", "studio-rt-app", { RCS_DATA_PROVIDER: "http", RCS_DATA_URL: "https://data.example.com", RCS_DATA_TOKEN: "tok" });
    const d = dataFromEnv(manifest, { RCS_SECRETS_ROOT: root });
    expect(d.provider).toBeInstanceOf(HttpProvider);
  });

  it("real env wins over files", () => {
    mount("ns1", "studio-rt-app", { RCS_DATA_PROVIDER: "bogus" });
    const d = dataFromEnv(manifest, {
      RCS_SECRETS_ROOT: root,
      RCS_DATA_PROVIDER: "http",
      RCS_DATA_URL: "https://env.example.com",
      RCS_DATA_TOKEN: "t",
    });
    expect(d.provider).toBeInstanceOf(HttpProvider);
  });
});
