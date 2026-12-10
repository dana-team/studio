import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getToken } from "../src/api/auth";
import { LoginPage } from "../src/pages/LoginPage";
import { errorResponse, jsonResponse, routeFetch } from "./helpers";

function renderAt(url: string) {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/" element={<p>home page</p>} />
        <Route path="/apps/:x" element={<p>apps page</p>} />
      </Routes>
    </MemoryRouter>,
  );
}

const expiresAt = "2099-01-01T00:00:00Z";

describe("LoginPage", () => {
  beforeEach(() => localStorage.clear());
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("logs in and returns to next", async () => {
    const fetch = routeFetch({
      "GET /api/v1/auth/mode": () => jsonResponse({ mode: "openshift" }),
      "POST /api/v1/auth/login": () => jsonResponse({ accessToken: "tok-9", expiresAt }),
    });
    vi.stubGlobal("fetch", fetch);
    renderAt(`/login?next=${encodeURIComponent("/apps/shop")}`);
    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "pw" } });
    fireEvent.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("apps page")).toBeTruthy();
    expect(getToken()).toBe("tok-9");
    const login = fetch.mock.calls.find(([u]) => String(u).endsWith("/auth/login"))!;
    expect(JSON.parse(String(login[1]!.body))).toEqual({ username: "alice", password: "pw" });
  });

  it("refuses an absolute next", async () => {
    vi.stubGlobal(
      "fetch",
      routeFetch({
        "GET /api/v1/auth/mode": () => jsonResponse({ mode: "openshift" }),
        "POST /api/v1/auth/login": () => jsonResponse({ accessToken: "tok-9", expiresAt }),
      }),
    );
    renderAt(`/login?next=${encodeURIComponent("https://evil.example/x")}`);
    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "pw" } });
    fireEvent.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("home page")).toBeTruthy();
  });

  it("shows a wrong password and stays", async () => {
    vi.stubGlobal(
      "fetch",
      routeFetch({
        "GET /api/v1/auth/mode": () => jsonResponse({ mode: "ldap" }),
        "POST /api/v1/auth/login": () => errorResponse(401, "UNAUTHORIZED", "invalid username or password"),
      }),
    );
    renderAt("/login");
    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "bad" } });
    fireEvent.click(screen.getByRole("button", { name: "Log in" }));
    expect((await screen.findByRole("alert")).textContent).toMatch(/invalid username or password/);
    expect(getToken()).toBeNull();
  });

  it("accepts a pasted token after checking it", async () => {
    const fetch = routeFetch({
      "GET /api/v1/auth/mode": () => jsonResponse({ mode: "openshift" }),
      "GET /api/v1/me": () => jsonResponse({ username: "alice", groups: [] }),
    });
    vi.stubGlobal("fetch", fetch);
    renderAt(`/login?next=${encodeURIComponent("/apps/shop")}`);
    fireEvent.click(await screen.findByRole("button", { name: "Use a token" }));
    fireEvent.change(screen.getByLabelText("Token"), { target: { value: " sha256~abc " } });
    fireEvent.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("apps page")).toBeTruthy();
    expect(getToken()).toBe("sha256~abc");
    const me = fetch.mock.calls.find(([u]) => String(u).endsWith("/me"))!;
    expect(new Headers(me[1]!.headers).get("authorization")).toBe("Bearer sha256~abc");
  });

  it("shows only the token form when the mode has no password login", async () => {
    vi.stubGlobal("fetch", routeFetch({ "GET /api/v1/auth/mode": () => jsonResponse({ mode: "jwt" }) }));
    renderAt("/login");
    expect(await screen.findByLabelText("Token")).toBeTruthy();
    expect(screen.queryByLabelText("Password")).toBeNull();
  });
});
