import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { nav } from "../src/api/nav";
import { openEvents, parseSSE, type StudioEvent } from "../src/api/events";

function frame(seq: number, type = "message.delta"): string {
  const ev = { seq, type, at: "2026-12-10T12:00:00Z", data: { n: seq } };
  return `${seq > 0 ? `id: ${seq}\n` : ""}event: ${type}\ndata: ${JSON.stringify(ev)}\n\n`;
}

function stream(chunks: string[]): Response {
  const enc = new TextEncoder();
  return new Response(
    new ReadableStream({
      start(c) {
        for (const ch of chunks) c.enqueue(enc.encode(ch));
        c.close();
      },
    }),
    { status: 200, headers: { "content-type": "text/event-stream" } },
  );
}

describe("parseSSE", () => {
  it("parses id, event and data across chunk boundaries", () => {
    const whole = frame(1) + frame(2);
    const cut = 17;
    const first = parseSSE(whole.slice(0, cut));
    expect(first.events).toEqual([]);
    const second = parseSSE(first.rest + whole.slice(cut));
    expect(second.rest).toBe("");
    expect(second.events.map((e) => [e.id, e.event])).toEqual([
      ["1", "message.delta"],
      ["2", "message.delta"],
    ]);
    expect(JSON.parse(second.events[1]!.data)).toMatchObject({ seq: 2 });
  });

  it("ignores keepalive comments", () => {
    const { events, rest } = parseSSE(`: keepalive\n\n${frame(0, "file.streaming")}: keepalive\n\n`);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({ event: "file.streaming" });
    expect(events[0]!.id).toBeUndefined();
    expect(rest).toBe("");
  });

  it("accepts CRLF line endings and joins multi-line data", () => {
    const { events } = parseSSE("event: x\r\ndata: a\r\ndata: b\r\n\r\n");
    expect(events).toEqual([{ event: "x", data: "a\nb" }]);
  });
});

describe("openEvents", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    setToken("tok-1", new Date(Date.now() + 3600_000).toISOString());
    vi.spyOn(nav, "assign").mockImplementation(() => {});
    vi.spyOn(nav, "here").mockReturnValue("/apps/x");
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("reconnects with Last-Event-ID of the last persisted event", async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(stream([frame(1), frame(2).slice(0, 10), frame(2).slice(10) + frame(0, "file.streaming") + frame(3)]))
      .mockResolvedValueOnce(stream([frame(3), frame(4)]))
      .mockImplementation(() => new Promise(() => {}));
    vi.stubGlobal("fetch", fetch);
    const seen: StudioEvent[] = [];
    const statuses: string[] = [];
    const close = openEvents("s1", { onEvent: (e) => seen.push(e), onStatus: (s) => statuses.push(s) });

    await vi.advanceTimersByTimeAsync(0);
    expect(seen.map((e) => e.seq)).toEqual([1, 2, 0, 3]);
    expect(statuses).toContain("reconnecting");

    await vi.advanceTimersByTimeAsync(1000);
    expect(fetch).toHaveBeenCalledTimes(2);
    const [url, init] = fetch.mock.calls[1] as [string, RequestInit];
    expect(url).toBe("/api/v1/sessions/s1/events");
    const headers = new Headers(init.headers);
    expect(headers.get("last-event-id")).toBe("3");
    expect(headers.get("authorization")).toBe("Bearer tok-1");
    expect(seen.map((e) => e.seq)).toEqual([1, 2, 0, 3, 4]);
    close();
  });

  it("starts after the given seq", async () => {
    const fetch = vi.fn(() => new Promise<Response>(() => {}));
    vi.stubGlobal("fetch", fetch);
    const close = openEvents("s1", { after: 7, onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(0);
    const [, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(new Headers(init.headers).get("last-event-id")).toBe("7");
    close();
  });

  it("backs off 1 s doubling up to 15 s", async () => {
    const fetch = vi.fn(async () => new Response("down", { status: 503 }));
    vi.stubGlobal("fetch", fetch);
    const close = openEvents("s1", { onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(0);
    const at: number[] = [];
    for (let i = 0; i < 6; i++) {
      const before = fetch.mock.calls.length;
      let waited = 0;
      while (fetch.mock.calls.length === before) {
        await vi.advanceTimersByTimeAsync(500);
        waited += 500;
      }
      at.push(waited);
    }
    expect(at).toEqual([1000, 2000, 4000, 8000, 15000, 15000]);
    close();
  });

  it("stops on 404", async () => {
    const fetch = vi.fn(async () => new Response("{}", { status: 404 }));
    vi.stubGlobal("fetch", fetch);
    const statuses: string[] = [];
    openEvents("s1", { onEvent: () => {}, onStatus: (s) => statuses.push(s) });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(statuses.at(-1)).toBe("ended");
  });

  it("goes to login on 401 and stops", async () => {
    const fetch = vi.fn(async () => new Response("{}", { status: 401 }));
    vi.stubGlobal("fetch", fetch);
    openEvents("s1", { onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(nav.assign).toHaveBeenCalledWith(`/login?next=${encodeURIComponent("/apps/x")}`);
  });

  it("close stops reconnecting", async () => {
    const fetch = vi.fn(async () => stream([frame(1)]));
    vi.stubGlobal("fetch", fetch);
    const close = openEvents("s1", { onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(0);
    close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetch).toHaveBeenCalledTimes(1);
  });
});
