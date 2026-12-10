import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../web/src/api";

function storage(): Storage {
  const items = new Map<string, string>();
  return {
    get length() {
      return items.size;
    },
    clear: () => items.clear(),
    getItem: (k) => items.get(k) ?? null,
    key: (i) => [...items.keys()][i] ?? null,
    removeItem: (k) => void items.delete(k),
    setItem: (k, v) => void items.set(k, String(v)),
  };
}

describe("api()", () => {
  let reload: ReturnType<typeof vi.fn>;
  let status: number;

  beforeEach(() => {
    vi.useFakeTimers({ now: new Date("2026-12-10T12:00:00Z") });
    reload = vi.fn();
    status = 200;
    vi.stubGlobal("sessionStorage", storage());
    vi.stubGlobal("location", { reload });
    vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status })));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("sends JSON to a relative path and returns the response", async () => {
    const res = await api("/api/notes", { method: "POST", body: "{}" });
    expect(res.status).toBe(200);
    const [path, init] = vi.mocked(fetch).mock.calls[0]!;
    expect(path).toBe("/api/notes");
    expect(new Headers(init?.headers).get("content-type")).toBe("application/json");
    expect(reload).not.toHaveBeenCalled();
  });

  it("reloads once on 401 and not again within 10 s", async () => {
    status = 401;
    expect((await api("/api/me")).status).toBe(401);
    expect(reload).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(9_000);
    await api("/api/me");
    expect(reload).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(2_000);
    await api("/api/me");
    expect(reload).toHaveBeenCalledTimes(2);
  });
});
