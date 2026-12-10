import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getToken, setToken } from "../src/api/auth";
import { ApiError, api } from "../src/api/client";
import { nav } from "../src/api/nav";
import { errorResponse, jsonResponse } from "./helpers";

describe("api client", () => {
  beforeEach(() => {
    localStorage.clear();
    setToken("tok-1", new Date(Date.now() + 3600_000).toISOString());
    vi.spyOn(nav, "assign").mockImplementation(() => {});
    vi.spyOn(nav, "here").mockReturnValue("/apps/c1/ns1/shop?tab=chat");
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("sends the bearer token", async () => {
    const fetch = vi.fn(async () => jsonResponse({ ok: true }));
    vi.stubGlobal("fetch", fetch);
    expect(await api<{ ok: boolean }>("/api/v1/me")).toEqual({ ok: true });
    const [, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(new Headers(init.headers).get("authorization")).toBe("Bearer tok-1");
  });

  it("sends json bodies and resolves a 204 to undefined", async () => {
    const fetch = vi.fn(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetch);
    expect(await api("/api/v1/x", { method: "POST", json: { a: 1 } })).toBeUndefined();
    const [, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(init.body).toBe('{"a":1}');
    expect(new Headers(init.headers).get("content-type")).toBe("application/json");
  });

  it("401 clears the token and redirects to login with next", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => errorResponse(401, "UNAUTHORIZED", "token expired")));
    await expect(api("/api/v1/me")).rejects.toMatchObject({ status: 401 });
    await expect(api("/api/v1/me")).rejects.toMatchObject({ status: 401 });
    expect(getToken()).toBeNull();
    expect(nav.assign).toHaveBeenCalledTimes(1);
    expect(nav.assign).toHaveBeenCalledWith(`/login?next=${encodeURIComponent("/apps/c1/ns1/shop?tab=chat")}`);
  });

  it("error bodies become ApiError with code and details", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => errorResponse(409, "LOCKED", "held by bob", { owner: "bob", expiresAt: "2026-12-10T12:00:00Z" })));
    const err = await api("/api/v1/x").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 409, code: "LOCKED", message: "held by bob", details: { owner: "bob", expiresAt: "2026-12-10T12:00:00Z" } });
  });

  it("a non-JSON error still becomes an ApiError", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("bad gateway", { status: 502 })));
    await expect(api("/api/v1/x")).rejects.toMatchObject({ status: 502, code: "HTTP_502" });
  });
});

describe("token store", () => {
  beforeEach(() => localStorage.clear());

  it("forgets an expired token", () => {
    setToken("old", new Date(Date.now() - 1000).toISOString());
    expect(getToken()).toBeNull();
    setToken("new", new Date(Date.now() + 1000).toISOString());
    expect(getToken()).toBe("new");
  });

  it("ignores a corrupt entry", () => {
    localStorage.setItem("studio.auth", "{not json");
    expect(getToken()).toBeNull();
  });
});
