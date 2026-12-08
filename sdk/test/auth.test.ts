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

async function token(claims: { sub?: string; groups?: string[]; aud?: string; iss?: string; exp?: number | string } = {}) {
  return new SignJWT({ groups: claims.groups ?? ["team-a"] })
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
    expect(page.headers.get("location")).toBe(`${LOGIN}?app=${encodeURIComponent(APP_ID)}&return=${encodeURIComponent("/api/me?x=1")}`);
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

  it("sets the cookie on callback and redirects to a relative return path", async () => {
    const t = await token();
    const res = await app(m).request(`/_rcs/auth/callback?token=${t}&return=${encodeURIComponent("/notes?id=2")}`);
    expect(res.status).toBe(302);
    expect(res.headers.get("location")).toBe("/notes?id=2");
    const cookie = res.headers.get("set-cookie") ?? "";
    expect(cookie).toMatch(/^rcs_session=/);
    expect(cookie).toMatch(/HttpOnly/i);
    expect(cookie).toMatch(/Secure/i);
    expect(cookie).toMatch(/SameSite=Lax/i);
    expect(cookie).toMatch(/Max-Age=(59\d|600)/);
  });

  it.each(["https://evil.example/x", "//evil.example/x", "/\\evil.example", "/\t/evil.example", "/\n/evil.example", "/\r/x", "/\u0000/x", "/\x7f/x"])("redirects an off-site return %j to /", async (ret) => {
    const res = await app(m).request(`/_rcs/auth/callback?token=${await token()}&return=${encodeURIComponent(ret)}`);
    expect(res.headers.get("location")).toBe("/");
  });

  it("401s a callback with an invalid token", async () => {
    expect((await app(m).request(`/_rcs/auth/callback?token=${await token({ aud: "other" })}`)).status).toBe(401);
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
