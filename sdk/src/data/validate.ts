import type { EntitySpec, FieldSpec, Manifest } from "../manifest.js";
import { DataValidationError, type ListOptions } from "./types.js";

const ISO_DATETIME = /^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?(Z|[+-]\d{2}:\d{2})?)?$/;

/** The entity's spec; throws DataValidationError when the manifest lacks it. */
export function entitySpec(manifest: Manifest, name: string): EntitySpec {
  const spec = manifest.spec.entities?.find((e) => e.name === name);
  if (!spec) throw new DataValidationError([`unknown entity "${name}"`]);
  return spec;
}

function typeIssue(field: string, spec: FieldSpec, value: unknown): string | undefined {
  if (value === null || value === undefined) return undefined;
  switch (spec.type) {
    case "string":
      if (typeof value !== "string") return `${field}: expected a string`;
      break;
    case "number":
      if (typeof value !== "number" || !Number.isFinite(value)) return `${field}: expected a finite number`;
      break;
    case "boolean":
      if (typeof value !== "boolean") return `${field}: expected a boolean`;
      break;
    case "datetime":
      if (typeof value !== "string" || !ISO_DATETIME.test(value) || Number.isNaN(Date.parse(value))) {
        return `${field}: expected an ISO-8601 datetime`;
      }
      break;
    case "json":
      break;
  }
  if (spec.enum && !spec.enum.includes(value as string)) return `${field}: must be one of ${spec.enum.join(", ")}`;
  return undefined;
}

/**
 * Checks a value against the entity's fields. A full value (create) must have
 * every required field; a patch (update) is checked for types and enums only.
 */
export function validateValue(spec: EntitySpec, value: unknown, patch: boolean): void {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new DataValidationError([`${spec.name}: expected an object`]);
  }
  const record = value as Record<string, unknown>;
  const issues: string[] = [];
  for (const [field, v] of Object.entries(record)) {
    const fieldSpec = Object.hasOwn(spec.fields, field) ? spec.fields[field] : undefined;
    if (!fieldSpec) {
      issues.push(`${field}: not a field of ${spec.name}`);
      continue;
    }
    const issue = typeIssue(field, fieldSpec, v);
    if (issue) issues.push(issue);
  }
  if (!patch) {
    for (const [field, fieldSpec] of Object.entries(spec.fields)) {
      if (fieldSpec.required && (record[field] === undefined || record[field] === null)) {
        issues.push(`${field}: required`);
      }
    }
  }
  if (issues.length > 0) throw new DataValidationError(issues);
}

const SYSTEM_FIELDS = new Set(["id", "createdAt", "updatedAt"]);

/** Checks that every field a query names is declared, so it is safe to use in SQL. */
export function validateQuery(spec: EntitySpec, opts: ListOptions): void {
  const issues: string[] = [];
  const known = (f: string) => SYSTEM_FIELDS.has(f) || Object.hasOwn(spec.fields, f);
  for (const [field, v] of Object.entries(opts.where ?? {})) {
    if (!known(field)) issues.push(`where: ${field} is not a field of ${spec.name}`);
    else if (v !== null && !["string", "number", "boolean"].includes(typeof v)) {
      issues.push(`where: ${field} must be a string, number, boolean or null`);
    }
  }
  if (opts.orderBy && !known(opts.orderBy.field)) issues.push(`orderBy: ${opts.orderBy.field} is not a field of ${spec.name}`);
  if (opts.orderBy?.dir && opts.orderBy.dir !== "asc" && opts.orderBy.dir !== "desc") issues.push("orderBy: dir must be asc or desc");
  for (const key of ["limit", "offset"] as const) {
    const n = opts[key];
    if (n !== undefined && (!Number.isInteger(n) || n < 0)) issues.push(`${key}: must be a non-negative integer`);
  }
  if (issues.length > 0) throw new DataValidationError(issues);
}
