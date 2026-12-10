import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { usePublishes } from "../src/hooks/usePublishes";
import { jsonResponse, publish, routeFetch } from "./helpers";
import { newQueryClient } from "./render";

const APP = "/api/v1/clusters/c1/namespaces/team-a/apps/shop";

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={newQueryClient()}>{children}</QueryClientProvider>;
}

/** Advances fake time, then lets the fetch it started settle. */
async function tick(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1);
  });
}

describe("usePublishes", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    setToken("tok-1", "2099-01-01T00:00:00Z");
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("polls until live and then stops", async () => {
    const phases = ["building", "deploying", "live"];
    let polls = 0;
    const fetch = routeFetch({
      [`GET ${APP}/publishes`]: () => jsonResponse({ items: [publish("p1", "building"), publish("p0", "live")] }),
      [`GET ${APP}/publishes/p1`]: () => jsonResponse(publish("p1", phases[Math.min(polls++, phases.length - 1)]!)),
    });
    vi.stubGlobal("fetch", fetch);
    const { result } = renderHook(() => usePublishes("c1", "team-a", "shop"), { wrapper });
    await tick(0);
    expect(result.current.publishes.map((p) => p.phase)).toEqual(["building", "live"]);
    await tick(5000);
    expect(result.current.publishes[0]!.phase).toBe("deploying");
    await tick(5000);
    expect(result.current.publishes[0]!.phase).toBe("live");
    const after = polls;
    await tick(30_000);
    expect(polls).toBe(after);
    expect(fetch.mock.calls.some(([u]) => String(u).endsWith("/publishes/p0"))).toBe(false);
  });

  it("superseded stops polling", async () => {
    let polls = 0;
    vi.stubGlobal(
      "fetch",
      routeFetch({
        [`GET ${APP}/publishes`]: () => jsonResponse({ items: [publish("p1", "deploying")] }),
        [`GET ${APP}/publishes/p1`]: () => {
          polls++;
          return jsonResponse(publish("p1", "superseded"));
        },
      }),
    );
    const { result } = renderHook(() => usePublishes("c1", "team-a", "shop"), { wrapper });
    await tick(0);
    await tick(5000);
    expect(result.current.publishes[0]!.phase).toBe("superseded");
    const after = polls;
    await tick(30_000);
    expect(polls).toBe(after);
  });
});
