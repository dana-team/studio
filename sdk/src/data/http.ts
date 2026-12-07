import { DataValidationError, type DataProvider, type ListOptions, type Stored } from "./types.js";

/** Reaches the main Capp's internal data endpoint (dataEndpoint). Used by functions. */
export class HttpProvider implements DataProvider {
  private readonly base: string;

  constructor(baseUrl: string, private readonly token: string) {
    this.base = baseUrl.replace(/\/+$/, "");
  }

  private async call(method: string, path: string, body?: unknown): Promise<Response> {
    const res = await fetch(`${this.base}${path}`, {
      method,
      headers: { authorization: `Bearer ${this.token}`, ...(body === undefined ? {} : { "content-type": "application/json" }) },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (res.status === 400) {
      const err = (await res.json()) as { issues?: string[] };
      throw new DataValidationError(err.issues ?? ["rejected by the data endpoint"]);
    }
    if (!res.ok && res.status !== 404) throw new Error(`rcs data endpoint: ${method} ${path} answered ${res.status}`);
    return res;
  }

  async create(entity: string, value: object): Promise<Stored<object>> {
    return (await this.call("POST", `/${enc(entity)}`, value)).json() as Promise<Stored<object>>;
  }

  async get(entity: string, id: string): Promise<Stored<object> | null> {
    const res = await this.call("GET", `/${enc(entity)}/${enc(id)}`);
    return res.status === 404 ? null : ((await res.json()) as Stored<object>);
  }

  async list(entity: string, opts: ListOptions = {}): Promise<Stored<object>[]> {
    return ((await (await this.call("POST", `/${enc(entity)}/_list`, opts)).json()) as { items: Stored<object>[] }).items;
  }

  async update(entity: string, id: string, patch: object): Promise<Stored<object> | null> {
    const res = await this.call("PATCH", `/${enc(entity)}/${enc(id)}`, patch);
    return res.status === 404 ? null : ((await res.json()) as Stored<object>);
  }

  async delete(entity: string, id: string): Promise<boolean> {
    return (await this.call("DELETE", `/${enc(entity)}/${enc(id)}`)).status === 204;
  }

  async close(): Promise<void> {}
}

const enc = encodeURIComponent;
