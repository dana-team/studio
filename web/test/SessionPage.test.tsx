import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { SessionPage } from "../src/pages/SessionPage";
import { jsonResponse, publish, routeFetch, shopApp } from "./helpers";
import { renderRoutes } from "./render";

const S = "/api/v1/sessions/s1";
const PREVIEW = "https://shop-ws.apps.c1.example/_rcs/preview-login?t=one-time";

function controlledStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({ start: (c) => void (controller = c) });
  let seq = 0;
  return {
    response: () => new Response(body, { status: 200, headers: { "content-type": "text/event-stream" } }),
    push(type: string, data: unknown) {
      const e = { seq: ++seq, type, at: "2026-12-10T12:00:00Z", data };
      controller.enqueue(new TextEncoder().encode(`id: ${e.seq}\nevent: ${type}\ndata: ${JSON.stringify(e)}\n\n`));
    },
  };
}

function routes(stream: ReturnType<typeof controlledStream>, extra: Record<string, (init?: RequestInit) => Response> = {}) {
  return routeFetch({
    [`GET ${S}`]: () =>
      jsonResponse({
        session: { id: "s1", appId: "c1/team-a/shop", owner: "alice", status: "ready", workspaceUrl: "", draftHead: "abc", createdAt: "", lastSeen: "" },
        rounds: [],
      }),
    [`GET ${S}/events`]: () => stream.response(),
    [`POST ${S}/heartbeat`]: () => jsonResponse({ expiresAt: "2099-01-01T00:00:00Z" }),
    [`POST ${S}/preview-link`]: () => jsonResponse({ url: PREVIEW }),
    [`GET ${S}/files`]: () => jsonResponse({ items: ["rcs-app.yaml", "web/src/App.tsx"] }),
    "GET /api/v1/clusters/c1/namespaces/team-a/apps/shop": () => jsonResponse(shopApp),
    "GET /api/v1/clusters/c1/namespaces/team-a/apps/shop/publishes": () => jsonResponse({ items: [] }),
    ...extra,
  });
}

describe("SessionPage", () => {
  beforeEach(() => {
    localStorage.clear();
    setToken("tok-1", "2099-01-01T00:00:00Z");
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("sending disables the box until the round ends", async () => {
    const stream = controlledStream();
    const fetch = routes(stream, { [`POST ${S}/messages`]: () => jsonResponse({ round: 1 }, 202) });
    vi.stubGlobal("fetch", fetch);
    renderRoutes("/sessions/s1", { "/sessions/:id": <SessionPage /> });
    const box = (await screen.findByLabelText("Message")) as HTMLTextAreaElement;
    await vi.waitFor(() => expect(box.disabled).toBe(false));
    fireEvent.change(box, { target: { value: "add a tickets page" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await vi.waitFor(() => expect(box.disabled).toBe(true));
    const sent = fetch.mock.calls.find(([u]) => String(u).endsWith("/messages"))!;
    expect(JSON.parse(String(sent[1]!.body))).toEqual({ text: "add a tickets page" });

    act(() => stream.push("round.started", { round: 1, request: "add a tickets page" }));
    expect(await screen.findByRole("button", { name: "Cancel" })).toBeTruthy();
    expect(box.disabled).toBe(true);

    act(() => stream.push("round.committed", { round: 1, sha: "deadbeef", summary: "Added a tickets page" }));
    expect(await screen.findByText("Added a tickets page")).toBeTruthy();
    await vi.waitFor(() => expect(box.disabled).toBe(false));
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
  });

  it("the preview iframe uses the link", async () => {
    const stream = controlledStream();
    let links = 0;
    vi.stubGlobal("fetch", routes(stream, { [`POST ${S}/preview-link`]: () => jsonResponse({ url: `${PREVIEW}-${++links}` }) }));
    renderRoutes("/sessions/s1", { "/sessions/:id": <SessionPage /> });
    const frame = (await screen.findByTitle("Live app")) as HTMLIFrameElement;
    await vi.waitFor(() => expect(frame.getAttribute("src")).toMatch(new RegExp(`^${PREVIEW.replace(/[.?/]/g, "\\$&")}-\\d$`)));
    const first = frame.getAttribute("src");
    fireEvent.click(screen.getByRole("button", { name: "New link" }));
    await vi.waitFor(() => expect(frame.getAttribute("src")).not.toBe(first));
  });

  it("a taken-over session is read-only", async () => {
    const stream = controlledStream();
    vi.stubGlobal("fetch", routes(stream));
    renderRoutes("/sessions/s1", { "/sessions/:id": <SessionPage /> });
    const box = (await screen.findByLabelText("Message")) as HTMLTextAreaElement;
    act(() => stream.push("session.ended", { reason: "taken_over" }));
    expect(await screen.findByText(/took this app over|session has ended/i)).toBeTruthy();
    expect(box.disabled).toBe(true);
  });
  it("links the published app once a publish is live", async () => {
    const stream = controlledStream();
    vi.stubGlobal(
      "fetch",
      routes(stream, { "GET /api/v1/clusters/c1/namespaces/team-a/apps/shop/publishes": () => jsonResponse({ items: [publish("p0", "live")] }) }),
    );
    renderRoutes("/sessions/s1", { "/sessions/:id": <SessionPage /> });
    const link = await screen.findByRole("link", { name: /open the app/i });
    expect(link.getAttribute("href")).toBe(shopApp.appUrl);
  });
});
