import { execFile, execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { promisify } from "node:util";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { createData, DataValidationError, SqliteProvider } from "../src/data/index.js";
import { parseManifest } from "../src/manifest.js";

const manifest = parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: tickets }
spec:
  template: { name: ts-react-hono, version: "1" }
  entities:
    - name: Ticket
      fields:
        title: { type: string, required: true }
        status: { type: string, enum: [open, closed] }
        priority: { type: number }
        urgent: { type: boolean }
        dueAt: { type: datetime }
        meta: { type: json }
    - name: Comment
      fields:
        body: { type: string, required: true }
`);

interface Ticket {
  title: string;
  status?: "open" | "closed";
  priority?: number;
  urgent?: boolean;
  dueAt?: string;
  meta?: unknown;
}

let dir: string;
let provider: SqliteProvider;

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "rcs-sdk-"));
  provider = new SqliteProvider(join(dir, "app.db"), manifest);
});

afterEach(async () => {
  await provider.close();
  rmSync(dir, { recursive: true, force: true });
});

describe("SqliteProvider through createData", () => {
  it("create then get round-trips, with id, createdAt and updatedAt", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    const created = await tickets.create({ title: "VPN down", meta: { tags: ["net"] } });
    expect(created.id).toMatch(/^[0-9a-f-]{36}$/);
    expect(Date.parse(created.createdAt)).not.toBeNaN();
    expect(created.updatedAt).toBe(created.createdAt);
    expect(await tickets.get(created.id)).toEqual(created);
    expect(await tickets.get("missing")).toBeNull();
  });

  it("list filters by where, orders and limits", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    for (const [title, priority, status] of [["a", 3, "open"], ["b", 1, "open"], ["c", 2, "closed"]] as const) {
      await tickets.create({ title, priority, status });
    }
    const open = await tickets.list({ where: { status: "open" }, orderBy: { field: "priority", dir: "asc" } });
    expect(open.map((t) => t.title)).toEqual(["b", "a"]);
    expect(await tickets.list({ limit: 1, orderBy: { field: "priority", dir: "desc" } })).toHaveLength(1);
    expect((await tickets.list({ orderBy: { field: "createdAt" } })).map((t) => t.title)).toEqual(["a", "b", "c"]);
    expect(await tickets.list({ offset: 2, orderBy: { field: "createdAt" } })).toHaveLength(1);
  });

  it("caps limit at 1000", async () => {
    const comments = createData(provider, manifest).entity<{ body: string }>("Comment");
    for (let i = 0; i < 1005; i++) await comments.create({ body: String(i) });
    expect(await comments.list({ limit: 2000 })).toHaveLength(1000);
    expect(await comments.list()).toHaveLength(100);
  }, 60_000);

  it("update merges the patch and bumps updatedAt; returns null for a missing id", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    const created = await tickets.create({ title: "x", priority: 1 });
    await new Promise((r) => setTimeout(r, 5));
    const updated = await tickets.update(created.id, { priority: 2 });
    expect(updated).toMatchObject({ id: created.id, title: "x", priority: 2, createdAt: created.createdAt });
    expect(updated!.updatedAt > created.updatedAt).toBe(true);
    expect(await tickets.update("missing", { priority: 3 })).toBeNull();
  });

  it("delete returns true then false", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    const created = await tickets.create({ title: "x" });
    expect(await tickets.delete(created.id)).toBe(true);
    expect(await tickets.delete(created.id)).toBe(false);
  });

  it("throws for an entity the manifest does not declare", () => {
    expect(() => createData(provider, manifest).entity("Nope")).toThrow(/Nope/);
  });
});

describe("validation", () => {
  it.each([
    ["unknown field", { title: "x", color: "red" }],
    ["wrong number type", { title: "x", priority: "high" }],
    ["wrong boolean type", { title: "x", urgent: "yes" }],
    ["missing required field", { priority: 1 }],
    ["value outside enum", { title: "x", status: "pending" }],
    ["datetime not ISO", { title: "x", dueAt: "tomorrow" }],
    ["non-finite number", { title: "x", priority: Number.NaN }],
  ])("rejects %s on create, in the entity and in the provider", async (_what, value) => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    await expect(tickets.create(value as Ticket)).rejects.toBeInstanceOf(DataValidationError);
    await expect(provider.create("Ticket", value)).rejects.toBeInstanceOf(DataValidationError);
  });

  it.each(["toString", "hasOwnProperty", "constructor", "__proto__", "valueOf"])(
    "rejects the Object.prototype name %s as an unknown field, in the entity and in the provider",
    async (name) => {
      const value = JSON.parse(`{"title": "x", "${name}": {"a": 1}}`) as Ticket;
      await expect(createData(provider, manifest).entity<Ticket>("Ticket").create(value)).rejects.toBeInstanceOf(DataValidationError);
      await expect(provider.create("Ticket", value)).rejects.toBeInstanceOf(DataValidationError);
      await expect(provider.list("Ticket", { where: { [name]: 1 } })).rejects.toBeInstanceOf(DataValidationError);
    },
  );

  it("checks only type and enum on update", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    const created = await tickets.create({ title: "x" });
    await expect(tickets.update(created.id, { priority: 5 })).resolves.toMatchObject({ priority: 5 });
    await expect(tickets.update(created.id, { status: "pending" } as never)).rejects.toBeInstanceOf(DataValidationError);
  });

  it("rejects a where or orderBy on an undeclared field instead of building SQL from it", async () => {
    const injection = "x') OR 1=1 --";
    await expect(provider.list("Ticket", { where: { [injection]: 1 } })).rejects.toBeInstanceOf(DataValidationError);
    await expect(provider.list("Ticket", { orderBy: { field: injection } })).rejects.toBeInstanceOf(DataValidationError);
  });

  it("accepts a valid ISO datetime", async () => {
    const tickets = createData(provider, manifest).entity<Ticket>("Ticket");
    await expect(tickets.create({ title: "x", dueAt: "2026-12-07T10:00:00.000Z" })).resolves.toBeTruthy();
  });
});

describe("migration", () => {
  const sdkDir = join(import.meta.dirname, "..");

  beforeAll(() => {
    execFileSync("npx", ["tsc", "-p", "tsconfig.build.json"], { cwd: sdkDir, stdio: "pipe" });
  }, 120_000);

  it("lets two processes migrate the same file at once, creating each table once", async () => {
    const file = join(dir, "shared.db");
    const script = `
      import { SqliteProvider } from ${JSON.stringify(join(sdkDir, "dist/data/index.js"))};
      import { parseManifest } from ${JSON.stringify(join(sdkDir, "dist/manifest.js"))};
      const m = parseManifest(process.env.MANIFEST);
      const p = new SqliteProvider(process.env.DB, m);
      await p.create("Comment", { body: "hi" });
      await p.close();
    `;
    const run = promisify(execFile);
    const env = { ...process.env, DB: file, MANIFEST: JSON.stringify(manifest) };
    await Promise.all([1, 2, 3].map(() => run(process.execPath, ["--input-type=module", "-e", script], { env })));
    const db = new DatabaseSync(file);
    const tables = db.prepare("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name").all();
    const comments = db.prepare("SELECT count(*) AS n FROM e_Comment").get() as { n: number };
    db.close();
    expect(tables.map((t) => t["name"])).toEqual(["e_Comment", "e_Ticket"]);
    expect(comments.n).toBe(3);
  }, 60_000);
});
