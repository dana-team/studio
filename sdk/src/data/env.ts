import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { loadManifest, type Manifest } from "../manifest.js";
import { createData } from "./entity.js";
import { HttpProvider } from "./http.js";
import { SqliteProvider } from "./sqlite.js";
import type { DataProvider } from "./types.js";

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (!value) throw new Error(`@dana-team/sdk: ${name} must be set`);
  return value;
}

/** The provider RCS_DATA_PROVIDER names: sqlite (RCS_DATA_SQLITE_PATH) or http (RCS_DATA_URL, RCS_DATA_TOKEN). */
export function providerFromEnv(manifest: Manifest, env: NodeJS.ProcessEnv = process.env): DataProvider {
  switch (env.RCS_DATA_PROVIDER) {
    case "sqlite":
      return new SqliteProvider(required(env, "RCS_DATA_SQLITE_PATH"), manifest);
    case "http":
      return new HttpProvider(required(env, "RCS_DATA_URL"), required(env, "RCS_DATA_TOKEN"));
    default:
      throw new Error(`@dana-team/sdk: RCS_DATA_PROVIDER must be "sqlite" or "http", got ${JSON.stringify(env.RCS_DATA_PROVIDER)}`);
  }
}

/**
 * The manifest a function bundle carries in RCS_MANIFEST_JSON (validated when
 * it was built), else the validated rcs-app.yaml. process.env.RCS_MANIFEST_JSON
 * is spelled out so esbuild's define folds the branch and drops the YAML parser
 * and schema validator from function bundles.
 */
function appManifest(): Manifest {
  return process.env.RCS_MANIFEST_JSON ? (JSON.parse(process.env.RCS_MANIFEST_JSON) as Manifest) : loadManifest();
}

function isDir(p: string): boolean {
  try {
    return statSync(p).isDirectory();
  } catch {
    return false;
  }
}

/**
 * The app's runtime Secret as Fission mounts it into a function:
 * <root>/<namespace>/studio-rt-<appName>/<key>, one file per key. Functions
 * get no environment variables of their own, so they read their settings
 * here. No mount gives {}; the same app mounted from two namespaces is an
 * error, since studio could not tell which one is meant.
 */
export function mountedEnv(appName: string, root = process.env.RCS_SECRETS_ROOT ?? "/secrets"): Record<string, string> {
  if (!isDir(root)) return {};
  const secret = `studio-rt-${appName}`;
  const matches = readdirSync(root)
    .sort()
    .map((ns) => join(root, ns, secret))
    .filter(isDir);
  const [dir] = matches;
  if (dir === undefined) return {};
  if (matches.length > 1) {
    throw new Error(`@dana-team/sdk: the runtime secret ${secret} is mounted more than once: ${matches.join(", ")}`);
  }
  const env: Record<string, string> = {};
  for (const key of readdirSync(dir)) {
    // Kubernetes keeps the real files under hidden ..data directories.
    if (key.startsWith("..")) continue;
    const file = join(dir, key);
    if (statSync(file).isFile()) env[key] = readFileSync(file, "utf8");
  }
  return env;
}

/**
 * Entity access configured from the environment and the app's manifest. The
 * mounted runtime Secret fills in what the environment does not set.
 */
export function dataFromEnv(manifest: Manifest = appManifest(), env: NodeJS.ProcessEnv = process.env) {
  const merged = { ...mountedEnv(manifest.metadata.name, env.RCS_SECRETS_ROOT ?? "/secrets"), ...env };
  return createData(providerFromEnv(manifest, merged), manifest);
}

let shared: ReturnType<typeof dataFromEnv> | undefined;

/** The app's data, built from the environment on first use. */
export const data = {
  entity<T extends object>(name: string) {
    shared ??= dataFromEnv();
    return shared.entity<T>(name);
  },
  get provider(): DataProvider {
    shared ??= dataFromEnv();
    return shared.provider;
  },
};
