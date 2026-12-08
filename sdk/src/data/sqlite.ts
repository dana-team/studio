import { randomUUID } from "node:crypto";
import type { DatabaseSync, SQLInputValue } from "node:sqlite";
import type { Manifest } from "../manifest.js";
import { DEFAULT_LIMIT, MAX_LIMIT, type DataProvider, type ListOptions, type Stored } from "./types.js";
import { entitySpec, validateQuery, validateValue } from "./validate.js";

interface Row {
  id: string;
  data: string;
  created_at: string;
  updated_at: string;
}

const COLUMNS: Record<string, string> = { id: "id", createdAt: "created_at", updatedAt: "updated_at" };

/**
 * Stores each entity in its own table of one SQLite file: id, JSON data and
 * timestamps. The file may sit on NFS, so it uses a rollback journal (WAL
 * needs shared memory NFS does not give) and a busy timeout, and migrates in
 * one IMMEDIATE transaction so processes starting together create each table
 * once. Removing an entity from the manifest drops nothing.
 */
export class SqliteProvider implements DataProvider {
  private readonly db: DatabaseSync;

  constructor(path: string, private readonly manifest: Manifest) {
    // Loaded here, not imported at the top: function bundles contain this
    // module but never use it, and must not need node:sqlite to start.
    const { DatabaseSync: Database } = process.getBuiltinModule("node:sqlite");
    this.db = new Database(path, { timeout: 10_000 });
    this.db.exec("PRAGMA journal_mode=DELETE");
    this.db.exec("BEGIN IMMEDIATE");
    try {
      for (const entity of manifest.spec.entities ?? []) {
        this.db.exec(
          `CREATE TABLE IF NOT EXISTS ${table(entity.name)} (id TEXT PRIMARY KEY, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
        );
      }
      this.db.exec("COMMIT");
    } catch (err) {
      this.db.exec("ROLLBACK");
      throw err;
    }
  }

  async create(entity: string, value: object): Promise<Stored<object>> {
    validateValue(entitySpec(this.manifest, entity), value, false);
    const now = new Date().toISOString();
    const id = randomUUID();
    this.db.prepare(`INSERT INTO ${table(entity)} (id, data, created_at, updated_at) VALUES (?, ?, ?, ?)`).run(id, JSON.stringify(value), now, now);
    return { ...value, id, createdAt: now, updatedAt: now };
  }

  async get(entity: string, id: string): Promise<Stored<object> | null> {
    entitySpec(this.manifest, entity);
    const row = this.db.prepare(`SELECT * FROM ${table(entity)} WHERE id = ?`).get(id) as Row | undefined;
    return row ? fromRow(row) : null;
  }

  async list(entity: string, opts: ListOptions = {}): Promise<Stored<object>[]> {
    validateQuery(entitySpec(this.manifest, entity), opts);
    const params: SQLInputValue[] = [];
    const conditions = Object.entries(opts.where ?? {}).map(([field, value]) => {
      if (value === null) return `${column(field)} IS NULL`;
      params.push(typeof value === "boolean" ? Number(value) : (value as SQLInputValue));
      return `${column(field)} = ?`;
    });
    const dir = opts.orderBy?.dir === "desc" ? "DESC" : "ASC";
    const order = opts.orderBy ? `ORDER BY ${column(opts.orderBy.field)} ${dir}, rowid ${dir}` : "ORDER BY rowid";
    params.push(Math.min(opts.limit ?? DEFAULT_LIMIT, MAX_LIMIT), opts.offset ?? 0);
    const where = conditions.length > 0 ? `WHERE ${conditions.join(" AND ")}` : "";
    const rows = this.db.prepare(`SELECT * FROM ${table(entity)} ${where} ${order} LIMIT ? OFFSET ?`).all(...params) as unknown as Row[];
    return rows.map(fromRow);
  }

  async update(entity: string, id: string, patch: object): Promise<Stored<object> | null> {
    validateValue(entitySpec(this.manifest, entity), patch, true);
    const current = await this.get(entity, id);
    if (!current) return null;
    const { id: _id, createdAt, updatedAt: _u, ...data } = current;
    const merged = { ...data, ...patch };
    const now = new Date().toISOString();
    this.db.prepare(`UPDATE ${table(entity)} SET data = ?, updated_at = ? WHERE id = ?`).run(JSON.stringify(merged), now, id);
    return { ...merged, id, createdAt, updatedAt: now };
  }

  async delete(entity: string, id: string): Promise<boolean> {
    entitySpec(this.manifest, entity);
    return Number(this.db.prepare(`DELETE FROM ${table(entity)} WHERE id = ?`).run(id).changes) > 0;
  }

  async close(): Promise<void> {
    if (this.db.isOpen) this.db.close();
  }
}

// Entity and field names are checked against the manifest's patterns
// (letters and digits only) before they reach these, so quoting is enough.
function table(entity: string): string {
  return `"e_${entity}"`;
}

function column(field: string): string {
  return Object.hasOwn(COLUMNS, field) ? COLUMNS[field]! : `json_extract(data, '$.${field}')`;
}

function fromRow(row: Row): Stored<object> {
  return { ...(JSON.parse(row.data) as object), id: row.id, createdAt: row.created_at, updatedAt: row.updated_at };
}
