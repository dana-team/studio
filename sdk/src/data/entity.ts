import type { Manifest } from "../manifest.js";
import type { DataProvider, ListOptions, Stored } from "./types.js";
import { entitySpec, validateQuery, validateValue } from "./validate.js";
import type { EntitySpec } from "../manifest.js";

/** Typed access to one entity. Validates before calling the provider. */
export class Entity<T extends object> {
  constructor(
    private readonly provider: DataProvider,
    private readonly spec: EntitySpec,
  ) {}

  async create(value: T): Promise<Stored<T>> {
    validateValue(this.spec, value, false);
    return (await this.provider.create(this.spec.name, value)) as Stored<T>;
  }

  async get(id: string): Promise<Stored<T> | null> {
    return (await this.provider.get(this.spec.name, id)) as Stored<T> | null;
  }

  async list(opts: ListOptions<T> = {}): Promise<Stored<T>[]> {
    validateQuery(this.spec, opts as ListOptions);
    return (await this.provider.list(this.spec.name, opts as ListOptions)) as Stored<T>[];
  }

  async update(id: string, patch: Partial<T>): Promise<Stored<T> | null> {
    validateValue(this.spec, patch, true);
    return (await this.provider.update(this.spec.name, id, patch)) as Stored<T> | null;
  }

  async delete(id: string): Promise<boolean> {
    return this.provider.delete(this.spec.name, id);
  }
}

/** Binds a provider to the manifest's entities. */
export function createData(provider: DataProvider, manifest: Manifest) {
  return {
    entity<T extends object>(name: string): Entity<T> {
      return new Entity<T>(provider, entitySpec(manifest, name));
    },
    provider,
  };
}
