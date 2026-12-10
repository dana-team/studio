import { vi } from "vitest";

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
}

export function errorResponse(status: number, code: string, message: string, extra: Record<string, unknown> = {}): Response {
  return jsonResponse({ error: { code, message, ...extra } }, status);
}

/** A fetch mock that answers by "METHOD path". */
export function routeFetch(routes: Record<string, (init?: RequestInit) => Response | Promise<Response>>) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.href : input.url, "http://studio.test");
    const key = `${init?.method ?? "GET"} ${url.pathname}`;
    const route = routes[key];
    if (!route) throw new Error(`unexpected fetch ${key}`);
    return route(init);
  });
}

export const shopApp = {
  id: "c1/team-a/shop",
  cluster: "c1",
  namespace: "team-a",
  name: "shop",
  cloneUrl: "https://gitlab.example/team-a/shop.git",
  webUrl: "https://gitlab.example/team-a/shop",
  template: "ts-react-hono",
  templateVersion: "1",
  createdBy: "alice",
  createdAt: "2026-12-10T10:00:00Z",
  functions: [],
  appUrl: "https://shop-team-a.apps.example.com",
};

export function publish(id: string, phase: string, extra: Record<string, unknown> = {}) {
  return {
    id,
    appId: "c1/team-a/shop",
    kind: "publish",
    commitSha: "abc1234def",
    phase,
    message: phase,
    startedBy: "alice",
    startedAt: "2026-12-10T11:00:00Z",
    updatedAt: "2026-12-10T11:00:00Z",
    ...extra,
  };
}
