import { Hono } from "hono";
import { createLocalJWKSet, exportJWK, generateKeyPair, SignJWT, type CryptoKey, type JWK } from "jose";
import { beforeAll, describe, expect, it } from "vitest";
import { currentUser, rcsAuth } from "../src/auth.js";
import { parseManifest, type Manifest } from "../src/manifest.js";

const ISSUER = "https://studio.example";
const APP_ID = "c1/team-a/tickets";
const LOGIN = "https://studio.example/app-login";

function manifestWith(auth: string): Manifest {
  return parseManifest(`
apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata: { name: tickets }
spec:
  template: { name: ts-react-hono, version: "1" }
  auth: ${auth}
`);
}

const brokerEnv = {
  RCS_AUTH_MODE: "broker",
  RCS_AUTH_ISSUER: ISSUER,
  RCS_AUTH_JWKS_URL: "https://studio.example/.well-known/jwks.json",
  RCS_AUTH_LOGIN_URL: LOGIN,
  RCS_APP_ID: APP_ID,
  NODE_ENV: "production",
};

let privateKey: CryptoKey;
let jwks: ReturnType<typeof createLocalJWKSet>;

beforeAll(async () => {
  const pair = await generateKeyPair("EdDSA");
  privateKey = pair.privateKey;
  const jwk: JWK = { ...(await exportJWK(pair.publicKey)), kid: "k1", alg: "EdDSA" };
  jwks = createLocalJWKSet({ keys: [jwk] });
});

const STATE = "s".repeat(43);
const OTHER_STATE = "o".repeat(43);

async function token(claims: { sub?: string; groups?: string[]; aud?: string; iss?: string; exp?: number | string; nonce?: string } = {}) {
  return new SignJWT({ groups: claims.groups ?? ["team-a"], ...(claims.nonce ? { nonce: claims.nonce } : {}) })
    .setProtectedHeader({ alg: "EdDSA", kid: "k1" })
    .setSubject(claims.sub ?? "alice")
    .setIssuer(claims.iss ?? ISSUER)
    .setAudience(claims.aud ?? APP_ID)
    .setIssuedAt()
    .setExpirationTime(claims.exp ?? "10m")
    .sign(privateKey);
}

function app(manifest: Manifest, env: NodeJS.ProcessEnv = brokerEnv) {
  const a = new Hono();
  a.use("*", rcsAuth({ manifest, env, jwks }));
  a.get("/api/me", (c) => c.json(currentUser(c)));
  a.get("/open", (c) => c.text("ok"));
  return a;
}

const html = { accept: "text/html,application/xhtml+xml" };

function callback(a: Hono, fields: Record<string, string>, stateCookie?: string) {
  return a.request("/_rcs/auth/callback", {
    method: "POST",
    headers: {
      "content-type": "application/x-www-form-urlencoded",
      ...(stateCookie ? { cookie: `rcs_login_state=${stateCookie}` } : {}),
    },
    body: new URLSearchParams(fields).toString(),
  });
}

describe("broker mode", () => {
  const m = manifestWith("{ enabled: true }");

  it("lets a valid session cookie through and exposes the user", async () => {
    const res = await app(m).request("/api/me", { headers: { cookie: `rcs_session=${await token()}` } });
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ username: "alice", groups: ["team-a"] });
  });

  it.each([
    ["expired", { exp: Math.floor(Date.now() / 1000) - 60 }],
    ["wrong audience", { aud: "c1/team-b/other" }],
    ["wrong issuer", { iss: "https://evil.example" }],
  ])("redirects html and 401s json for a %s token", async (_what, claims) => {
    const cookie = `rcs_session=${await token(claims)}`;
    const page = await app(m).request("/api/me?x=1", { headers: { ...html, cookie } });
    expect(page.status).toBe(302);
    expect(page.headers.get("location")).toMatch(
      new RegExp(`^${LOGIN.replace(/[.?/]/g, "\\$&")}\\?app=${encodeURIComponent(APP_ID)}&return=${encodeURIComponent("/api/me?x=1")}&state=[A-Za-z0-9_-]{43}$`),
    );
    const api = await app(m).request("/api/me", { headers: { cookie } });
    expect(api.status).toBe(401);
  });

  it("rejects an HS256 token signed with a guessed secret", async () => {
    const forged = await new SignJWT({ groups: [] })
      .setProtectedHeader({ alg: "HS256" })
      .setSubject("mallory")
      .setIssuer(ISSUER)
      .setAudience(APP_ID)
      .setExpirationTime("10m")
      .sign(new TextEncoder().encode("guessed-secret-guessed-secret-32"));
    expect((await app(m).request("/api/me", { headers: { cookie: `rcs_session=${forged}` } })).status).toBe(401);
  });

  it("401s without a cookie", async () => {
    expect((await app(m).request("/api/me")).status).toBe(401);
  });

  it("redirects to login with a state and sets the state cookie", async () => {
    const res = await app(m).request("/notes?id=2", { headers: html });
    expect(res.status).toBe(302);
    const location = new URL(res.headers.get("location")!);
    expect(`${location.origin}${location.pathname}`).toBe(LOGIN);
    expect(location.searchParams.get("app")).toBe(APP_ID);
    expect(location.searchParams.get("return")).toBe("/notes?id=2");
    const state = location.searchParams.get("state")!;
    expect(state).toMatch(/^[A-Za-z0-9_-]{43}$/);
    const cookie = res.headers.get("set-cookie") ?? "";
    expect(cookie).toMatch(new RegExp(`^rcs_login_state=${state};`));
    expect(cookie).toMatch(/HttpOnly/i);
    expect(cookie).toMatch(/Secure/i);
    expect(cookie).toMatch(/SameSite=None/i);
    expect(cookie).toMatch(/Path=\/_rcs\/auth\/callback/);
    expect(cookie).toMatch(/Max-Age=600/);
    const other = await app(m).request("/notes?id=2", { headers: html });
    expect(new URL(other.headers.get("location")!).searchParams.get("state")).not.toBe(state);
  });

  it("uses a Lax, non-Secure state cookie in development", async () => {
    const res = await app(m, { ...brokerEnv, NODE_ENV: "development" }).request("/", { headers: html });
    const cookie = res.headers.get("set-cookie") ?? "";
    expect(cookie).toMatch(/SameSite=Lax/i);
    expect(cookie).not.toMatch(/Secure/i);
  });

  it("accepts a POSTed token whose nonce matches the state cookie", async () => {
    const res = await callback(app(m), { token: await token({ nonce: STATE }), state: STATE, return: "/notes?id=2" }, STATE);
    expect(res.status).toBe(303);
    expect(res.headers.get("location")).toBe("/notes?id=2");
    const cookies = res.headers.getSetCookie();
    const session = cookies.find((c) => c.startsWith("rcs_session=")) ?? "";
    expect(session).toMatch(/HttpOnly/i);
    expect(session).toMatch(/Secure/i);
    expect(session).toMatch(/SameSite=Lax/i);
    expect(session).toMatch(/Path=\//);
    const cleared = cookies.find((c) => c.startsWith("rcs_login_state=")) ?? "";
    expect(cleared).toMatch(/Max-Age=0/);
    expect(cleared).toMatch(/Path=\/_rcs\/auth\/callback/);
  });

  it("keeps the session until the token expires", async () => {
    const exp = Math.floor(Date.now() / 1000) + 3600;
    const res = await callback(app(m), { token: await token({ nonce: STATE, exp }), state: STATE, return: "/" }, STATE);
    const session = res.headers.getSetCookie().find((c) => c.startsWith("rcs_session=")) ?? "";
    expect(session).toMatch(/Max-Age=(359\d|3600)/);
  });

  it.each([
    ["without the state cookie", { nonce: STATE }, STATE, undefined],
    ["with another state", { nonce: STATE }, STATE, OTHER_STATE],
    ["with a token for another nonce", { nonce: OTHER_STATE }, STATE, STATE],
    ["with a token without a nonce", {}, STATE, STATE],
    ["without a state field", { nonce: STATE }, "", STATE],
  ])("refuses a callback %s", async (_what, claims, state, cookie) => {
    const res = await callback(app(m), { token: await token(claims), state, return: "/" }, cookie);
    expect(res.status).toBe(401);
    expect(res.headers.getSetCookie().some((c) => c.startsWith("rcs_session="))).toBe(false);
  });

  // A login that went stale (two tabs, a long wait on the login page) is a
  // browser on a page, not an API client: it gets a page that starts over.
  it("answers a refused callback with a page that leads back to the app", async () => {
    const res = await callback(app(m), { token: await token({ nonce: STATE }), state: STATE, return: "/notes?id=2&x=<b>" }, OTHER_STATE);
    expect(res.status).toBe(401);
    expect(res.headers.get("content-type")).toMatch(/text\/html/);
    const body = await res.text();
    expect(body).toContain('href="/notes?id=2&amp;x=%3Cb%3E"');
    expect(body).not.toContain("<b>");
  });

  it("refuses GET on the callback", async () => {
    const res = await app(m).request(`/_rcs/auth/callback?token=${await token({ nonce: STATE })}&state=${STATE}`, {
      headers: { cookie: `rcs_login_state=${STATE}` },
    });
    expect(res.status).toBe(405);
    expect(res.headers.getSetCookie().some((c) => c.startsWith("rcs_session="))).toBe(false);
  });

  it.each(["https://evil.example/x", "//evil.example/x", "/\\evil.example", "/\t/evil.example", "/\n/evil.example", "/\r/x", "/\u0000/x", "/\x7f/x"])("redirects an off-site return %j to /", async (ret) => {
    const res = await callback(app(m), { token: await token({ nonce: STATE }), state: STATE, return: ret }, STATE);
    expect(res.headers.get("location")).toBe("/");
  });

  it("refuses a token for another app", async () => {
    const res = await callback(app(m), { token: await token({ nonce: STATE, aud: "c1/team-b/other" }), state: STATE, return: "/" }, STATE);
    expect(res.status).toBe(401);
  });

  it("enforces allowedGroups with 403", async () => {
    const restricted = manifestWith("{ enabled: true, allowedGroups: [ops] }");
    const res = await app(restricted).request("/api/me", { headers: { cookie: `rcs_session=${await token({ groups: ["team-a"] })}` } });
    expect(res.status).toBe(403);
    const ok = await app(restricted).request("/api/me", { headers: { cookie: `rcs_session=${await token({ groups: ["ops"] })}` } });
    expect(ok.status).toBe(200);
  });

  it("enforces allowedUsers with 403", async () => {
    const restricted = manifestWith("{ enabled: true, allowedUsers: [bob] }");
    expect((await app(restricted).request("/api/me", { headers: { cookie: `rcs_session=${await token()}` } })).status).toBe(403);
  });

  it("never guards the internal data endpoint", async () => {
    const a = new Hono();
    a.use("*", rcsAuth({ manifest: m, env: brokerEnv, jwks }));
    a.get("/_rcs/data/Ticket/1", (c) => c.text("data"));
    expect((await a.request("/_rcs/data/Ticket/1")).status).toBe(200);
  });
});

describe("other modes", () => {
  it("injects the preview user", async () => {
    const res = await app(manifestWith("{ enabled: true }"), {
      RCS_AUTH_MODE: "preview",
      RCS_PREVIEW_USER: "alice",
      RCS_PREVIEW_GROUPS: "team-a,ops",
    }).request("/api/me");
    expect(await res.json()).toEqual({ username: "alice", groups: ["team-a", "ops"] });
  });

  it("passes without a user when auth is disabled", async () => {
    const res = await app(manifestWith("{ enabled: false }"), {}).request("/open");
    expect(res.status).toBe(200);
  });

  it("refuses to start in broker mode without its settings", () => {
    expect(() => rcsAuth({ manifest: manifestWith("{ enabled: true }"), env: { RCS_AUTH_MODE: "broker" }, jwks })).toThrow(/RCS_AUTH_ISSUER/);
  });

  it("refuses an unknown RCS_AUTH_MODE", () => {
    expect(() => rcsAuth({ manifest: manifestWith("{ enabled: true }"), env: { RCS_AUTH_MODE: "none" } })).toThrow(/RCS_AUTH_MODE/);
  });
});

// Every app (and every workspace preview) is served under the same apps
// domain, so another app's page is same-site: SameSite=Lax does not keep the
// session cookie off its form posts. The middleware refuses a state-changing
// request that a browser says came from another origin.
describe("cross-origin requests", () => {
  const m = manifestWith("{ enabled: true }");
  function writer(env: NodeJS.ProcessEnv = brokerEnv) {
    const a = new Hono();
    a.use("*", rcsAuth({ manifest: m, env, jwks }));
    a.post("/api/tickets", (c) => c.text("created"));
    a.get("/api/tickets", (c) => c.text("list"));
    a.post("/_rcs/data/Ticket", (c) => c.text("data"));
    return a;
  }
  async function post(a: Hono, headers: Record<string, string>, path = "/api/tickets") {
    return a.request(`https://tickets.apps.example${path}`, {
      method: "POST",
      headers: { cookie: `rcs_session=${await token()}`, "content-type": "text/plain", ...headers },
      body: "{}",
    });
  }

  it("refuses a POST another site or origin sent", async () => {
    for (const site of ["same-site", "cross-site"]) {
      const res = await post(writer(), { "sec-fetch-site": site, origin: "https://evil.apps.example" });
      expect(res.status, site).toBe(403);
    }
  });

  it("refuses a POST whose Origin is another host when the browser sends no Sec-Fetch-Site", async () => {
    expect((await post(writer(), { origin: "https://evil.apps.example" })).status).toBe(403);
    expect((await post(writer(), { origin: "null" })).status).toBe(403);
  });

  it("lets the app's own requests through", async () => {
    expect((await post(writer(), { "sec-fetch-site": "same-origin", origin: "https://tickets.apps.example" })).status).toBe(200);
    expect((await post(writer(), { origin: "https://tickets.apps.example" })).status).toBe(200);
    // Behind a proxy that rewrites Host, the original host is in X-Forwarded-Host.
    expect((await post(writer(), { origin: "https://tickets.example.org", "x-forwarded-host": "tickets.example.org" })).status).toBe(200);
    // A client that is not a browser sends neither header.
    expect((await post(writer(), {})).status).toBe(200);
  });

  it("lets a cross-site GET through: reads are not guarded", async () => {
    const res = await writer().request("https://tickets.apps.example/api/tickets", {
      headers: { cookie: `rcs_session=${await token()}`, "sec-fetch-site": "cross-site" },
    });
    expect(res.status).toBe(200);
  });

  it("guards the preview too, and never the data endpoint or the login callback", async () => {
    const preview = writer({ RCS_AUTH_MODE: "preview", RCS_PREVIEW_USER: "alice" });
    expect((await post(preview, { "sec-fetch-site": "same-site" })).status).toBe(403);
    expect((await post(writer(), { "sec-fetch-site": "cross-site" }, "/_rcs/data/Ticket")).status).toBe(200);
    // The callback is a form post from the console: its state check guards it.
    const res = await writer().request("https://tickets.apps.example/_rcs/auth/callback", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded", "sec-fetch-site": "cross-site" },
      body: "state=x&token=y",
    });
    expect(res.status).toBe(401);
  });
});

describe("token checks", () => {
  it("logs why a token could not be checked when the key set fails, not when the token is bad", async () => {
    const warnings: unknown[][] = [];
    const warn = console.warn;
    console.warn = (...args: unknown[]) => void warnings.push(args);
    try {
      const failing = (async () => {
        throw new Error("connect ECONNREFUSED 10.0.0.1:443");
      }) as unknown as typeof jwks;
      const a = new Hono();
      a.use("*", rcsAuth({ manifest: manifestWith("{ enabled: true }"), env: brokerEnv, jwks: failing }));
      a.get("/api/me", (c) => c.json(currentUser(c)));
      expect((await a.request("/api/me", { headers: { cookie: `rcs_session=${await token()}` } })).status).toBe(401);
      expect(String(warnings[0]?.join(" "))).toMatch(/ECONNREFUSED/);

      warnings.length = 0;
      const expired = await token({ exp: Math.floor(Date.now() / 1000) - 60 });
      expect((await app(manifestWith("{ enabled: true }")).request("/api/me", { headers: { cookie: `rcs_session=${expired}` } })).status).toBe(401);
      expect(warnings).toEqual([]);
    } finally {
      console.warn = warn;
    }
  });
});
