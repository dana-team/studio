// Loads and validates rcs-app.yaml against schema/rcs-app.schema.json, the
// single schema studio's Go core validates with too.
import { readFileSync } from "node:fs";
import { Ajv2020 } from "ajv/dist/2020.js";
import { parse } from "yaml";
// Copied from ../../schema by the copy-schema script; a JSON import so bundlers inline it.
import schema from "./rcs-app.schema.json" with { type: "json" };

export type FieldType = "string" | "number" | "boolean" | "datetime" | "json";

export interface FieldSpec {
  type: FieldType;
  required?: boolean;
  enum?: string[];
}

export interface EntitySpec {
  name: string;
  fields: Record<string, FieldSpec>;
}

export type Trigger =
  | { type: "http"; method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE"; path: string }
  | { type: "cron"; schedule: string };

export interface FunctionSpec {
  name: string;
  triggers: Trigger[];
}

export interface Manifest {
  apiVersion: "studio.rcs.dana.io/v1alpha1";
  kind: "App";
  metadata: { name: string };
  spec: {
    template: { name: string; version: string };
    service: { port: number; size?: string; env?: { name: string; value: string }[] };
    functions?: FunctionSpec[];
    entities?: EntitySpec[];
    auth: { enabled: boolean; allowedUsers?: string[]; allowedGroups?: string[] };
  };
}

/** Thrown for any manifest that is not valid; issues lists every problem found. */
export class ManifestError extends Error {
  constructor(readonly issues: string[]) {
    super(`invalid rcs-app.yaml:\n  ${issues.join("\n  ")}`);
    this.name = "ManifestError";
  }
}

const validate = new Ajv2020({ allErrors: true, useDefaults: true, strict: true }).compile(schema as object);

/** Field names every stored record carries; an entity may not declare them. */
export const RESERVED_FIELDS: ReadonlySet<string> = new Set(["id", "createdAt", "updatedAt"]);

/** Object.prototype names (toString, constructor, ...): as fields they would shadow methods every record needs. */
const PROTOTYPE_NAMES: ReadonlySet<string> = new Set(Object.getOwnPropertyNames(Object.prototype));

function duplicates(names: string[]): string[] {
  const seen = new Set<string>();
  return names.filter((n) => (seen.has(n) ? true : (seen.add(n), false)));
}

/** Parses rcs-app.yaml text, applies defaults and validates it. */
export function parseManifest(yamlText: string): Manifest {
  let doc: unknown;
  try {
    doc = parse(yamlText);
  } catch (err) {
    throw new ManifestError([`not valid YAML: ${(err as Error).message}`]);
  }
  if (!validate(doc)) {
    throw new ManifestError(
      (validate.errors ?? []).map((e) => `${e.instancePath || "/"} ${e.message ?? "is invalid"}`),
    );
  }
  const manifest = doc as Manifest;
  const issues = [
    ...(manifest.spec.entities ?? []).flatMap((e) =>
      Object.keys(e.fields).flatMap((f) =>
        RESERVED_FIELDS.has(f)
          ? [`entity "${e.name}": reserved field "${f}" (every record already has id, createdAt and updatedAt)`]
          : PROTOTYPE_NAMES.has(f)
            ? [`entity "${e.name}": reserved field "${f}" (a built-in JavaScript object property)`]
            : [],
      ),
    ),
    ...duplicates((manifest.spec.entities ?? []).map((e) => e.name)).map((n) => `duplicate entity "${n}"`),
    ...duplicates((manifest.spec.functions ?? []).map((f) => f.name)).map((n) => `duplicate function "${n}"`),
  ];
  if (issues.length > 0) throw new ManifestError(issues);
  return manifest;
}

/**
 * The app's manifest: the file at path if given; else RCS_MANIFEST_JSON (the
 * manifest inlined into function bundles at build time); else the file at
 * RCS_MANIFEST_PATH or ./rcs-app.yaml.
 */
export function loadManifest(path?: string): Manifest {
  // Written out in full so esbuild's define can replace it in function bundles.
  const inline = process.env.RCS_MANIFEST_JSON;
  if (!path && inline) return parseManifest(inline);
  return parseManifest(readFileSync(path ?? process.env.RCS_MANIFEST_PATH ?? "./rcs-app.yaml", "utf8"));
}
