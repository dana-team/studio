import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { PrereqBanner } from "../src/components/PrereqBanner";
import { HomePage } from "../src/pages/HomePage";
import { errorResponse, jsonResponse, routeFetch, shopApp } from "./helpers";
import { renderRoutes } from "./render";

const NS = "/api/v1/clusters/c1/namespaces/team-a";

function home(url: string) {
  return renderRoutes(url, { "/": <HomePage />, "/c/:cluster/ns/:namespace": <HomePage />, "/c/:cluster/ns/:namespace/apps/:app": <p>app page</p> });
}

const base = {
  "GET /api/v1/me": () => jsonResponse({ username: "alice", groups: [] }),
  "GET /api/v1/clusters": () => jsonResponse({ items: ["c1"] }),
  "GET /api/v1/clusters/c1/namespaces": () => jsonResponse({ items: [{ name: "team-a", status: "Active" }, { name: "team-b", status: "Active" }], total: 2 }),
  [`GET ${NS}/prerequisites`]: () => jsonResponse({ items: [{ id: "nfs", status: "ok", message: "ok", fixable: false }] }),
};

describe("HomePage", () => {
  beforeEach(() => {
    localStorage.clear();
    setToken("tok-1", "2099-01-01T00:00:00Z");
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("choosing a namespace lists its apps", async () => {
    vi.stubGlobal("fetch", routeFetch({ ...base, [`GET ${NS}/apps`]: () => jsonResponse({ items: [shopApp] }) }));
    home("/");
    fireEvent.click(await screen.findByRole("link", { name: "team-a" }));
    const link = await screen.findByRole("link", { name: /shop/ });
    expect(link.getAttribute("href")).toBe("/c/c1/ns/team-a/apps/shop");
  });

  it("creating an app shows its warnings", async () => {
    let apps: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      routeFetch({
        ...base,
        [`GET ${NS}/apps`]: () => jsonResponse({ items: apps }),
        [`POST ${NS}/apps`]: (init) => {
          expect(JSON.parse(String(init!.body))).toEqual({ name: "shop" });
          apps = [shopApp];
          return jsonResponse({ app: shopApp, warnings: ["NFS is not set up in team-a; the app cannot keep data until it is"] }, 201);
        },
      }),
    );
    home("/c/c1/ns/team-a");
    fireEvent.click(await screen.findByRole("button", { name: "New app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Name"), { target: { value: "shop" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    expect(await within(dialog).findByText(/NFS is not set up in team-a/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(await screen.findByRole("link", { name: /shop/ })).toBeTruthy();
  });

  it("EDIT_FORBIDDEN on create explains the user can only read", async () => {
    vi.stubGlobal(
      "fetch",
      routeFetch({
        ...base,
        [`GET ${NS}/apps`]: () => jsonResponse({ items: [] }),
        [`POST ${NS}/apps`]: () => errorResponse(403, "EDIT_FORBIDDEN", "you can read namespace team-a but not change it"),
      }),
    );
    home("/c/c1/ns/team-a");
    fireEvent.click(await screen.findByRole("button", { name: "New app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Name"), { target: { value: "shop" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    expect((await within(dialog).findByRole("alert")).textContent).toMatch(/can read this namespace but not change it/);
  });
});

describe("PrereqBanner", () => {
  beforeEach(() => {
    localStorage.clear();
    setToken("tok-1", "2099-01-01T00:00:00Z");
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("missing items offer Fix and refresh after it", async () => {
    let fixed = false;
    const fetch = routeFetch({
      [`GET ${NS}/prerequisites`]: () =>
        jsonResponse({
          items: fixed
            ? [{ id: "pull-secret", status: "ok", message: "present", fixable: false }]
            : [
                { id: "pull-secret", status: "missing", message: "Secret studio-pull is missing", fixable: true },
                { id: "nfs", status: "info", message: "NFS is shared", fixable: false },
              ],
        }),
      [`POST ${NS}/prerequisites/fix`]: () => {
        fixed = true;
        return jsonResponse({ items: [] });
      },
    });
    vi.stubGlobal("fetch", fetch);
    renderRoutes("/x", { "/x": <PrereqBanner cluster="c1" namespace="team-a" /> });
    expect(await screen.findByText("Secret studio-pull is missing")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Fix" }));
    await vi.waitFor(() => expect(screen.queryByText("Secret studio-pull is missing")).toBeNull());
    const gets = fetch.mock.calls.filter(([u, i]) => String(u).endsWith("/prerequisites") && (i?.method ?? "GET") === "GET");
    expect(gets.length).toBeGreaterThanOrEqual(2);
  });
});
