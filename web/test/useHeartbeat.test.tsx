import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { HEARTBEAT_MS, useHeartbeat } from "../src/hooks/useHeartbeat";
import { errorResponse, jsonResponse, routeFetch } from "./helpers";
import { newQueryClient } from "./render";

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={newQueryClient()}>{children}</QueryClientProvider>;
}

async function tick(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

describe("useHeartbeat", () => {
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

  it("posts every 30 s", async () => {
    const fetch = routeFetch({ "POST /api/v1/sessions/s1/heartbeat": () => jsonResponse({ expiresAt: "2099-01-01T00:00:00Z" }) });
    vi.stubGlobal("fetch", fetch);
    expect(HEARTBEAT_MS).toBe(30_000);
    const { result } = renderHook(() => useHeartbeat("s1"), { wrapper });
    await tick(0);
    expect(fetch).toHaveBeenCalledTimes(1);
    await tick(30_000);
    expect(fetch).toHaveBeenCalledTimes(2);
    await tick(30_000);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(result.current.lockedBy).toBeUndefined();
  });

  it("LOCKED makes the session read-only", async () => {
    let n = 0;
    const fetch = routeFetch({
      "POST /api/v1/sessions/s1/heartbeat": () =>
        ++n === 1 ? jsonResponse({ expiresAt: "2099-01-01T00:00:00Z" }) : errorResponse(409, "LOCKED", "locked", { owner: "bob", expiresAt: "2099-01-01T00:00:00Z" }),
    });
    vi.stubGlobal("fetch", fetch);
    const { result } = renderHook(() => useHeartbeat("s1"), { wrapper });
    await tick(0);
    expect(result.current.lockedBy).toBeUndefined();
    await tick(30_000);
    expect(result.current.lockedBy).toBe("bob");
    await tick(120_000);
    expect(fetch).toHaveBeenCalledTimes(2);
  });
});
