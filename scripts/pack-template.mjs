#!/usr/bin/env node
// Packs templates/ts-react-hono for the studio image: copies it without
// build output, pins @dana-team/sdk to one version, and generates package-lock.json
// against the npm mirror, so every generated app starts from the same lockfile.
//
//   node scripts/pack-template.mjs --sdk-version 0.3.1 --registry https://npm.example.com/ --out /opt/studio/templates/ts-react-hono
//
// --skip-lock skips only the lockfile step (tests; it needs @dana-team/sdk published).
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join, relative, resolve } from "node:path";
import { parseArgs } from "node:util";

const { values: opts } = parseArgs({
  options: {
    "sdk-version": { type: "string" },
    registry: { type: "string" },
    out: { type: "string" },
    "skip-lock": { type: "boolean", default: false },
  },
});

function fail(msg) {
  console.error(`pack-template: ${msg}`);
  process.exit(1);
}

if (!opts["sdk-version"]) fail("--sdk-version is required");
if (!opts.out) fail("--out is required");
if (!opts["skip-lock"] && !opts.registry) fail("--registry is required");

const src = resolve(dirname(import.meta.dirname), "templates", "ts-react-hono");
const out = resolve(opts.out);
if (existsSync(out) && readdirSync(out).length > 0) fail(`${out} is not empty`);

// Left out: dependencies and local data at any depth, the server build
// (function bundles under functions/*/dist are committed), test scratch
// folders, and this script's own test, which reaches outside the template.
const skip = (rel) => {
  const name = basename(rel);
  return (
    name === "node_modules" ||
    name === ".data" ||
    name.startsWith(".test-") ||
    rel === "dist" ||
    rel === "package-lock.json" ||
    rel === join("test", "pack-template.test.ts")
  );
};
cpSync(src, out, {
  recursive: true,
  filter: (p) => {
    const rel = relative(src, p);
    return rel === "" || !skip(rel);
  },
});

const pkgPath = join(out, "package.json");
const pkg = JSON.parse(readFileSync(pkgPath, "utf8"));
pkg.dependencies["@dana-team/sdk"] = opts["sdk-version"];
writeFileSync(pkgPath, JSON.stringify(pkg, null, 2) + "\n");

if (!opts["skip-lock"]) {
  execFileSync("npm", ["install", "--package-lock-only", "--ignore-scripts", "--no-audit", "--no-fund", "--registry", opts.registry], {
    cwd: out,
    stdio: "inherit",
  });
  if (!existsSync(join(out, "package-lock.json"))) fail("npm did not write package-lock.json");
}
console.log(`pack-template: ${out} (@dana-team/sdk ${opts["sdk-version"]})`);
