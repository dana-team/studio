import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { AppPage } from "../src/pages/AppPage";
import { errorResponse, jsonResponse, publish, routeFetch, shopApp } from "./helpers";
import { renderRoutes, Where } from "./render";

const NS = "/api/v1/clusters/c1/namespaces/team-a";
const APP = `${NS}/apps/shop`;

const base = {
  [`GET ${APP}`]: () => jsonResponse(shopApp),
  [`GET ${APP}/publishes`]: () => jsonResponse({ items: [publish("p0", "live")] }),
  [`GET ${NS}/prerequisites`]: () => jsonResponse({ items: [] }),
};

function page() {
  return renderRoutes("/c/c1/ns/team-a/apps/shop", { "/c/:cluster/ns/:namespace/apps/:app": <AppPage />, "/sessions/:id": <Where /> });
}

describe("AppPage", () => {
  beforeEach(() => {
    localStorage.clear();
    setToken("tok-1", "2099-01-01T00:00:00Z");
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("links the published app once a publish is live", async () => {
    vi.stubGlobal("fetch", routeFetch(base));
    page();
    const link = await screen.findByRole("link", { name: /open the app/i });
    expect(link.getAttribute("href")).toBe("https://shop-team-a.apps.example.com");
  });

  it("no app link before the first live publish", async () => {
    vi.stubGlobal("fetch", routeFetch({ ...base, [`GET ${APP}/publishes`]: () => jsonResponse({ items: [publish("p0", "building")] }) }));
    page();
    await screen.findByText("shop-team-a.apps.example.com");
    expect(screen.queryByRole("link", { name: /open the app/i })).toBeNull();
  });

  it("open editor goes to the session", async () => {
    vi.stubGlobal("fetch", routeFetch({ ...base, [`POST ${APP}/sessions`]: () => jsonResponse({ id: "sess-1", status: "ready" }, 201) }));
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Open editor" }));
    expect((await screen.findByTestId("where")).textContent).toBe("/sessions/sess-1");
  });

  it("LOCKED shows the owner", async () => {
    const until = "2026-12-10T12:30:00Z";
    vi.stubGlobal(
      "fetch",
      routeFetch({ ...base, [`POST ${APP}/sessions`]: () => errorResponse(409, "LOCKED", "app is locked", { owner: "bob", expiresAt: until }) }),
    );
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Open editor" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(`bob is editing until ${new Date(until).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`);
  });

  it.each([
    ["MAIN_CONFLICT", /main changed outside studio/],
    ["UNRESOLVED_CONFLICTS", /still has merge conflicts/],
    ["PREREQUISITES_MISSING", /missing something studio needs/],
    ["INVALID_APP", /rcs-app\.yaml is not valid/],
    ["NAME_TAKEN", /already in use/],
    ["EDIT_FORBIDDEN", /can read this namespace but not change it/],
  ])("publish error %s becomes a message", async (code, text) => {
    vi.stubGlobal("fetch", routeFetch({ ...base, [`POST ${APP}/publish`]: () => errorResponse(409, code, "server detail") }));
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Publish" }));
    expect((await screen.findByRole("alert")).textContent).toMatch(text);
  });

  it("publishing adds the new publish to the list", async () => {
    let items = [publish("p0", "live")];
    vi.stubGlobal(
      "fetch",
      routeFetch({
        ...base,
        [`GET ${APP}/publishes`]: () => jsonResponse({ items }),
        [`GET ${APP}/publishes/p1`]: () => jsonResponse(publish("p1", "building", { commitSha: "fff9999aaa" })),
        [`POST ${APP}/publish`]: () => {
          items = [publish("p1", "building", { commitSha: "fff9999aaa" }), ...items];
          return jsonResponse(items[0], 202);
        },
      }),
    );
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Publish" }));
    expect(await screen.findByText("fff9999")).toBeTruthy();
  });
});
