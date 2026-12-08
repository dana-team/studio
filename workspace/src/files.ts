// The app tree inside the workspace: path containment, listing and tree replacement.
import { randomBytes } from "node:crypto";
import { existsSync, realpathSync } from "node:fs";
import { mkdir, readdir, rename, rm } from "node:fs/promises";
import { dirname, join, relative, resolve, sep } from "node:path";
import { entries, extract } from "tar";

/** A path or archive the agent refuses; answered with 400. */
export class InvalidInputError extends Error {}

const STAGING_PREFIX = ".rcs-staging-";
const KEPT = "node_modules";
const FILE_TYPES = new Set(["File", "OldFile", "ContiguousFile"]);

function inside(root: string, abs: string): boolean {
  return abs === root || abs.startsWith(root + sep);
}

/**
 * The absolute path of rel inside root. Refuses absolute paths, ".." segments,
 * NUL bytes, and paths whose nearest existing ancestor resolves (through
 * symlinks, e.g. in node_modules) outside root.
 */
export function resolveInside(root: string, rel: string): string {
  const norm = rel.replace(/\\/g, "/");
  if (norm === "" || norm.includes("\0") || norm.startsWith("/") || /^[A-Za-z]:/.test(norm) || norm.split("/").includes("..")) {
    throw new InvalidInputError(`path ${JSON.stringify(rel)} is not inside the project`);
  }
  const abs = resolve(root, norm);
  if (!inside(root, abs) || abs === root) throw new InvalidInputError(`path ${JSON.stringify(rel)} is not inside the project`);
  let existing = abs;
  while (!existsSync(existing)) existing = dirname(existing);
  if (!inside(realpathSync(root), realpathSync(existing))) {
    throw new InvalidInputError(`path ${JSON.stringify(rel)} resolves outside the project`);
  }
  return abs;
}

/** Project files as relative POSIX paths, without node_modules, .git and the top-level dist. */
export async function listFiles(root: string): Promise<string[]> {
  const out: string[] = [];
  async function walk(dir: string): Promise<void> {
    for (const entry of await readdir(dir, { withFileTypes: true })) {
      const abs = join(dir, entry.name);
      const rel = relative(root, abs).split(sep).join("/");
      if (entry.isDirectory()) {
        if (entry.name === KEPT || entry.name === ".git" || rel === "dist" || entry.name.startsWith(STAGING_PREFIX)) continue;
        await walk(abs);
      } else if (entry.isFile()) {
        out.push(rel);
      }
    }
  }
  await walk(root);
  return out.sort();
}

function underKept(path: string): boolean {
  const first = path.replace(/^\.\//, "").split("/")[0];
  return first === KEPT;
}

/**
 * Replaces root's contents, except node_modules, with a tar.gz of the app
 * tree. The whole archive is checked before anything is written: only regular
 * files and directories, every path inside root. It is then extracted to a
 * staging directory and swapped in, so a failed upload leaves root unchanged.
 * Entries under node_modules/ are ignored.
 */
export async function replaceTree(root: string, archive: Uint8Array): Promise<void> {
  let count = 0;
  try {
    for await (const entry of entries(archive)) {
      count++;
      if (!FILE_TYPES.has(entry.type) && entry.type !== "Directory") {
        throw new InvalidInputError(`archive entry ${JSON.stringify(entry.path)}: ${entry.type} entries are not allowed`);
      }
      const path = entry.path.replace(/^(\.\/)+/, "").replace(/\/+$/, "");
      // "tar -C dir ." writes the root itself as "./".
      if ((path === "" || path === ".") && entry.type === "Directory") continue;
      resolveInside(root, path);
    }
  } catch (err) {
    if (err instanceof InvalidInputError) throw err;
    throw new InvalidInputError(`not a valid tar.gz archive: ${(err as Error).message}`);
  }
  if (count === 0) throw new InvalidInputError("the archive is empty");

  const staging = join(root, `${STAGING_PREFIX}${randomBytes(6).toString("hex")}`);
  await mkdir(staging);
  try {
    await extract({ input: archive, cwd: staging, strict: true, filter: (path: string) => !underKept(path) });
    for (const name of await readdir(root)) {
      if (name === KEPT || join(root, name) === staging) continue;
      await rm(join(root, name), { recursive: true, force: true });
    }
    for (const name of await readdir(staging)) await rename(join(staging, name), join(root, name));
  } finally {
    await rm(staging, { recursive: true, force: true });
  }
}
