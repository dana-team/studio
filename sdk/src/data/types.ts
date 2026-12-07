/** A stored record: the entity's own fields plus the fields every record has. */
export type Stored<T> = T & { id: string; createdAt: string; updatedAt: string };

export type SystemField = "id" | "createdAt" | "updatedAt";

export interface ListOptions<T = Record<string, unknown>> {
  /** Equality filters, ANDed. */
  where?: Partial<T> & Partial<Record<SystemField, string>>;
  orderBy?: { field: (keyof T & string) | SystemField; dir?: "asc" | "desc" };
  /** Default 100, at most 1000. */
  limit?: number;
  offset?: number;
}

/**
 * Where an app's entity data lives. Implementations: SqliteProvider (one
 * file per app) and HttpProvider (the main Capp's internal data endpoint).
 */
export interface DataProvider {
  create(entity: string, value: object): Promise<Stored<object>>;
  get(entity: string, id: string): Promise<Stored<object> | null>;
  list(entity: string, opts?: ListOptions): Promise<Stored<object>[]>;
  update(entity: string, id: string, patch: object): Promise<Stored<object> | null>;
  delete(entity: string, id: string): Promise<boolean>;
  close(): Promise<void>;
}

/** A value, patch or query that does not fit the entity's declared fields. */
export class DataValidationError extends Error {
  constructor(readonly issues: string[]) {
    super(`invalid data: ${issues.join("; ")}`);
    this.name = "DataValidationError";
  }
}

export const DEFAULT_LIMIT = 100;
export const MAX_LIMIT = 1000;
