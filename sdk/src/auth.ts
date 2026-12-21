// Login for generated apps. In broker mode studio authenticates the user
// through capp-backend and hands the app a short-lived EdDSA token for this
// app only (audience = RCS_APP_ID); this middleware verifies it, keeps it in
// the rcs_session cookie and checks the app's allowed users and groups.
//
// The token arrives by a form POST to /_rcs/auth/callback, never in a URL.
// Before sending the browser to log in, the app sets a random state in the
// rcs_login_state cookie and passes it along; the broker signs it into the
// token as its nonce. The callback accepts a token only when the cookie, the
// form's state and the token's nonce all agree, so a token cannot be planted
// in another browser (login CSRF) or replayed into a login it did not end.
import { randomBytes, timingSafeEqual } from "node:crypto";
import type { Context, MiddlewareHandler } from "hono";
import { deleteCookie, getCookie, setCookie } from "hono/cookie";
import { createRemoteJWKSet, errors, jwtVerify, type JWTPayload, type JWTVerifyGetKey } from "jose";
import { loadManifest, type Manifest } from "./manifest.js";

export interface User {
  username: string;
  groups: string[];
}

export interface RcsAuthOptions {
  manifest?: Manifest;
  env?: NodeJS.ProcessEnv;
  /** Key set override, for tests. Defaults to RCS_AUTH_JWKS_URL. */
  jwks?: JWTVerifyGetKey;
}

export const SESSION_COOKIE = "rcs_session";
export const STATE_COOKIE = "rcs_login_state";
const STATE_MAX_AGE = 600;
/** Browsers cap cookie lifetimes at 400 days, and Hono refuses longer ones. */
const MAX_COOKIE_AGE = 400 * 24 * 60 * 60;
export const CALLBACK_PATH = "/_rcs/auth/callback";
const DATA_PATH = "/_rcs/data";
const USER_KEY = "rcsUser";

/** The user the middleware admitted. Throws when it did not run or auth is disabled. */
export function currentUser(c: Context): User {
  const user = c.get(USER_KEY as never) as User | undefined;
  if (!user) throw new Error("@dana-team/sdk/auth: no user; is rcsAuth() installed and auth enabled?");
  return user;
}

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (!value) throw new Error(`@dana-team/sdk/auth: ${name} must be set in broker mode`);
  return value;
}

const BASE = "http://app.invalid";

/**
 * A same-origin path to return to after login, or "/". Browsers drop tabs and
 * newlines and read "\\" as "/" before resolving a Location, so a value with a
 * control character is refused, and the rest must keep a fixed origin when
 * resolved as a URL.
 */
function safeReturn(value: string | undefined): string {
  if (!value || !value.startsWith("/") || /[\x00-\x1f\x7f]/.test(value)) return "/";
  let url: URL;
  try {
    url = new URL(value, BASE);
  } catch {
    return "/";
  }
  if (url.origin !== BASE) return "/";
  return `${url.pathname}${url.search}${url.hash}`;
}

const HTML_ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };

function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (ch) => HTML_ESCAPES[ch]!);
}

/**
 * A refused callback: the login went stale (another tab started a newer
 * one, or the state cookie expired on the login page). A page, not JSON:
 * the user is in a browser, and opening the app again starts a new login.
 */
function loginFailed(c: Context, returnTo: string): Response {
  const href = escapeHtml(returnTo);
  return c.html(
    `<!doctype html><html><head><meta charset="utf-8"><title>Login expired</title></head>` +
      `<body style="font-family:system-ui,sans-serif;margin:48px"><h1>Your login expired</h1>` +
      `<p>The login took too long or was started again in another tab.</p>` +
      `<p><a href="${href}">Open the app again</a> to log in.</p></body></html>`,
    401,
  );
}

function sameState(a: string, b: string): boolean {
  const x = Buffer.from(a);
  const y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
}

function field(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

const SAFE_METHODS = new Set(["GET", "HEAD", "OPTIONS"]);

/**
 * Whether a state-changing request came from another origin. All apps and
 * workspace previews share the apps domain, so another app's page is
 * same-site and SameSite=Lax does not keep the session cookie off its form
 * posts. Browsers say where a request came from in Sec-Fetch-Site, and older
 * ones in Origin; a client that sends neither is not a browser.
 */
function crossOrigin(c: Context): boolean {
  if (SAFE_METHODS.has(c.req.method)) return false;
  const site = c.req.header("sec-fetch-site");
  if (site) return site !== "same-origin" && site !== "none";
  const origin = c.req.header("origin");
  if (!origin) return false;
  let host: string;
  try {
    host = new URL(origin).host;
  } catch {
    return true; // "null": a sandboxed frame or a redirect from elsewhere
  }
  const own = [new URL(c.req.url).host, c.req.header("host"), ...(c.req.header("x-forwarded-host") ?? "").split(",")];
  return !own.some((h) => h !== undefined && h.trim() === host);
}

const CROSS_ORIGIN = { error: "cross-origin request refused" };

/** A token that is wrong, as opposed to one that could not be checked. */
function badToken(err: unknown): boolean {
  return (
    err instanceof errors.JWTExpired ||
    err instanceof errors.JWTClaimValidationFailed ||
    err instanceof errors.JWTInvalid ||
    err instanceof errors.JWSInvalid ||
    err instanceof errors.JWSSignatureVerificationFailed ||
    err instanceof errors.JOSEAlgNotAllowed ||
    err instanceof errors.JOSENotSupported
  );
}

function allowed(user: User, auth: Manifest["spec"]["auth"]): boolean {
  const users = auth.allowedUsers ?? [];
  const groups = auth.allowedGroups ?? [];
  if (users.length === 0 && groups.length === 0) return true;
  return users.includes(user.username) || user.groups.some((g) => groups.includes(g));
}

function userOf(payload: JWTPayload): User | undefined {
  const groups = payload["groups"];
  if (typeof payload.sub !== "string" || payload.sub === "") return undefined;
  if (groups !== undefined && !(Array.isArray(groups) && groups.every((g) => typeof g === "string"))) return undefined;
  return { username: payload.sub, groups: (groups as string[] | undefined) ?? [] };
}

/**
 * Hono middleware that logs users in to a generated app. It also refuses a
 * state-changing request from another origin (403). Never guards /_rcs/data.
 */
export function rcsAuth(opts: RcsAuthOptions = {}): MiddlewareHandler {
  const env = opts.env ?? process.env;
  const manifest = opts.manifest ?? loadManifest(env.RCS_MANIFEST_PATH);
  const auth = manifest.spec.auth;
  const skip = (c: Context) => c.req.path === DATA_PATH || c.req.path.startsWith(`${DATA_PATH}/`);

  if (!auth.enabled) return async (_c, next) => next();

  if (env.RCS_AUTH_MODE === "preview") {
    const user: User = {
      username: env.RCS_PREVIEW_USER ?? "preview",
      groups: env.RCS_PREVIEW_GROUPS ? env.RCS_PREVIEW_GROUPS.split(",").filter(Boolean) : [],
    };
    return async (c, next) => {
      if (!skip(c)) {
        if (crossOrigin(c)) return c.json(CROSS_ORIGIN, 403);
        c.set(USER_KEY as never, user as never);
      }
      await next();
    };
  }

  if (env.RCS_AUTH_MODE !== "broker") {
    throw new Error(`@dana-team/sdk/auth: RCS_AUTH_MODE must be "broker" or "preview", got ${JSON.stringify(env.RCS_AUTH_MODE)}`);
  }
  const issuer = required(env, "RCS_AUTH_ISSUER");
  const appId = required(env, "RCS_APP_ID");
  const loginUrl = required(env, "RCS_AUTH_LOGIN_URL");
  const keys = opts.jwks ?? createRemoteJWKSet(new URL(required(env, "RCS_AUTH_JWKS_URL")));
  const secure = env.NODE_ENV !== "development";

  const stateCookie = {
    httpOnly: true,
    secure,
    sameSite: secure ? ("None" as const) : ("Lax" as const),
    path: CALLBACK_PATH,
  };

  async function verify(token: string | undefined): Promise<{ user: User; exp: number; nonce: unknown } | undefined> {
    if (!token) return undefined;
    try {
      const { payload } = await jwtVerify(token, keys, { issuer, audience: appId, algorithms: ["EdDSA"], requiredClaims: ["exp", "sub"] });
      const user = userOf(payload);
      return user && payload.exp ? { user, exp: payload.exp, nonce: payload["nonce"] } : undefined;
    } catch (err) {
      // A bad token only means a new login. Anything else (the key set
      // cannot be fetched, no key matches) would log every user out with no
      // trace, so say why.
      if (!badToken(err)) console.warn("@dana-team/sdk/auth: could not check a login token:", err instanceof Error ? err.message : err);
      return undefined;
    }
  }

  async function callback(c: Context): Promise<Response> {
    if (c.req.method !== "POST") {
      c.header("allow", "POST");
      return c.json({ error: "method not allowed" }, 405);
    }
    let form: Record<string, unknown>;
    try {
      form = await c.req.parseBody();
    } catch {
      return c.json({ error: "invalid login form" }, 400);
    }
    const token = field(form["token"]);
    const state = field(form["state"]);
    const returnTo = safeReturn(field(form["return"]));
    const cookie = getCookie(c, STATE_COOKIE);
    if (!cookie || !state || !sameState(cookie, state)) return loginFailed(c, returnTo);
    const verified = await verify(token);
    if (!verified || typeof verified.nonce !== "string" || !sameState(verified.nonce, state)) {
      return loginFailed(c, returnTo);
    }
    setCookie(c, SESSION_COOKIE, token!, {
      httpOnly: true,
      secure,
      sameSite: "Lax",
      path: "/",
      maxAge: Math.min(MAX_COOKIE_AGE, Math.max(0, verified.exp - Math.floor(Date.now() / 1000))),
    });
    deleteCookie(c, STATE_COOKIE, stateCookie);
    return c.redirect(returnTo, 303);
  }

  return async (c, next) => {
    if (skip(c)) return next();
    if (c.req.path === CALLBACK_PATH) return callback(c);
    if (crossOrigin(c)) return c.json(CROSS_ORIGIN, 403);

    const verified = await verify(getCookie(c, SESSION_COOKIE));
    if (!verified) {
      if (c.req.method === "GET" && (c.req.header("accept") ?? "").includes("text/html")) {
        const url = new URL(c.req.url);
        const back = `${url.pathname}${url.search}`;
        const state = randomBytes(32).toString("base64url");
        setCookie(c, STATE_COOKIE, state, { ...stateCookie, maxAge: STATE_MAX_AGE });
        const query = new URLSearchParams({ app: appId, return: back, state });
        return c.redirect(`${loginUrl}?${query.toString().replaceAll("+", "%20")}`, 302);
      }
      return c.json({ error: "not logged in" }, 401);
    }
    if (!allowed(verified.user, auth)) return c.json({ error: "forbidden" }, 403);
    c.set(USER_KEY as never, verified.user as never);
    await next();
  };
}
