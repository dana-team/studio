import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../src/api/auth";
import { nav } from "../src/api/nav";
import { AppLoginPage } from "../src/pages/AppLoginPage";
import { errorResponse, jsonResponse, routeFetch } from "./helpers";

const query = `app=${encodeURIComponent("c1/ns1/shop")}&return=${encodeURIComponent("/notes")}&state=${"s".repeat(43)}`;

function Where() {
  const loc = useLocation();
  return <p data-testid="where">{loc.pathname + loc.search}</p>;
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={[`/app-login?${query}`]}>
      <Routes>
        <Route path="/app-login" element={<AppLoginPage />} />
        <Route path="/login" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("AppLoginPage", () => {
  let submitted: HTMLFormElement[];

  beforeEach(() => {
    localStorage.clear();
    submitted = [];
    vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(function (this: HTMLFormElement) {
      submitted.push(this);
    });
    vi.spyOn(nav, "assign").mockImplementation(() => {});
  });
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("posts a form with token, state and return to the action", async () => {
    setToken("tok-1", "2099-01-01T00:00:00Z");
    const fetch = routeFetch({
      "POST /api/v1/app-login": () =>
        jsonResponse({
          action: "https://shop-ns1.apps.c1.example/_rcs/auth/callback",
          fields: { token: "app-token", state: "s".repeat(43), return: "/notes" },
        }),
    });
    vi.stubGlobal("fetch", fetch);
    renderPage();
    await vi.waitFor(() => expect(submitted).toHaveLength(1));
    const form = submitted[0]!;
    expect(form.method.toLowerCase()).toBe("post");
    expect(form.action).toBe("https://shop-ns1.apps.c1.example/_rcs/auth/callback");
    const fields = Object.fromEntries([...form.querySelectorAll("input")].map((i) => [i.name, i.value]));
    expect(fields).toEqual({ token: "app-token", state: "s".repeat(43), return: "/notes" });
    expect([...form.querySelectorAll("input")].every((i) => i.type === "hidden")).toBe(true);
    const [, init] = fetch.mock.calls[0]!;
    expect(JSON.parse(String(init!.body))).toEqual({ app: "c1/ns1/shop", state: "s".repeat(43), return: "/notes" });
  });

  it("no token goes to login and back", async () => {
    vi.stubGlobal("fetch", routeFetch({}));
    renderPage();
    const where = await screen.findByTestId("where");
    expect(where.textContent).toBe(`/login?next=${encodeURIComponent(`/app-login?${query}`)}`);
  });

  it("403 shows not allowed", async () => {
    setToken("tok-1", "2099-01-01T00:00:00Z");
    vi.stubGlobal("fetch", routeFetch({ "POST /api/v1/app-login": () => errorResponse(403, "NOT_ALLOWED", "you are not allowed to use this app") }));
    renderPage();
    expect(await screen.findByText("You are not allowed to use this app")).toBeTruthy();
    expect(submitted).toHaveLength(0);
  });
});
