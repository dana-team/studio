import { loadManifest, type Manifest } from "../manifest.js";
import { createData } from "./entity.js";
import { HttpProvider } from "./http.js";
import { SqliteProvider } from "./sqlite.js";
import type { DataProvider } from "./types.js";

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (!value) throw new Error(`@rcs/sdk: ${name} must be set`);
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
      throw new Error(`@rcs/sdk: RCS_DATA_PROVIDER must be "sqlite" or "http", got ${JSON.stringify(env.RCS_DATA_PROVIDER)}`);
  }
}

/** Entity access configured from the environment and the app's manifest. */
export function dataFromEnv(manifest: Manifest = loadManifest(), env: NodeJS.ProcessEnv = process.env) {
  return createData(providerFromEnv(manifest, env), manifest);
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
