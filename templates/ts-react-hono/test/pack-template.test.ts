// Tests studio's scripts/pack-template.mjs. The script leaves this file out
// of what it packs, because it reaches outside the template.
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";

const script = join(import.meta.dirname, "..", "..", "..", "scripts", "pack-template.mjs");
let out: string;

function pack(...args: string[]) {
  return execFileSync(process.execPath, [script, ...args], { encoding: "utf8", stdio: "pipe" });
}

afterEach(() => rmSync(out, { recursive: true, force: true }));

describe("pack-template", () => {
  it("pack-template copies the template and pins the SDK", () => {
    out = join(mkdtempSync(join(tmpdir(), "pack-")), "t");
    pack("--sdk-version", "0.2.0", "--registry", "https://npm.example.com/", "--out", out, "--skip-lock");
    const pkg = JSON.parse(readFileSync(join(out, "package.json"), "utf8"));
    expect(pkg.dependencies["@dana-team/sdk"]).toBe("0.2.0");
    for (const f of ["rcs-app.yaml", "Dockerfile", "AGENTS.md", "server/app.ts", "scripts/build-functions.mjs", "test/app.test.ts"]) {
      expect(existsSync(join(out, f)), f).toBe(true);
    }
    for (const f of ["node_modules", "dist", ".data", "test/pack-template.test.ts", "package-lock.json"]) {
      expect(existsSync(join(out, f)), f).toBe(false);
    }
  });

  it("refuses a missing version and a non-empty output", () => {
    out = mkdtempSync(join(tmpdir(), "pack-"));
    expect(() => pack("--registry", "https://npm.example.com/", "--out", join(out, "t"), "--skip-lock")).toThrow(/--sdk-version/);
    writeFileSync(join(out, "x"), "x");
    expect(() => pack("--sdk-version", "0.2.0", "--registry", "https://npm.example.com/", "--out", out, "--skip-lock")).toThrow(/not empty/);
  });
});
