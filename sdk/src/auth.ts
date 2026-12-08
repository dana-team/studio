// Login for generated apps. In broker mode studio authenticates the user
// through capp-backend and hands the app a short-lived EdDSA token for this
// app only (audience = RCS_APP_ID); this middleware verifies it, keeps it in
// the rcs_session cookie and checks the app's allowed users and groups.
import type { Context, MiddlewareHandler } from "hono";
import { getCookie, setCookie } from "hono/cookie";
import { createRemoteJWKSet, jwtVerify, type JWTPayload, type JWTVerifyGetKey } from "jose";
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
export const CALLBACK_PATH = "/_rcs/auth/callback";
const DATA_PATH = "/_rcs/data";
const USER_KEY = "rcsUser";

/** The user the middleware admitted. Throws when it did not run or auth is disabled. */
export function currentUser(c: Context): User {
  const user = c.get(USER_KEY as never) as User | undefined;
  if (!user) throw new Error("@rcs/sdk/auth: no user; is rcsAuth() installed and auth enabled?");
  return user;
}

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (!value) throw new Error(`@rcs/sdk/auth: ${name} must be set in broker mode`);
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

/** Hono middleware that logs users in to a generated app. Never guards /_rcs/data. */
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
      if (!skip(c)) c.set(USER_KEY as never, user as never);
      await next();
    };
  }

  if (env.RCS_AUTH_MODE !== "broker") {
    throw new Error(`@rcs/sdk/auth: RCS_AUTH_MODE must be "broker" or "preview", got ${JSON.stringify(env.RCS_AUTH_MODE)}`);
  }
  const issuer = required(env, "RCS_AUTH_ISSUER");
  const appId = required(env, "RCS_APP_ID");
  const loginUrl = required(env, "RCS_AUTH_LOGIN_URL");
  const keys = opts.jwks ?? createRemoteJWKSet(new URL(required(env, "RCS_AUTH_JWKS_URL")));
  const secure = env.NODE_ENV !== "development";

  async function verify(token: string | undefined): Promise<{ user: User; exp: number } | undefined> {
    if (!token) return undefined;
    try {
      const { payload } = await jwtVerify(token, keys, { issuer, audience: appId, algorithms: ["EdDSA"], requiredClaims: ["exp", "sub"] });
      const user = userOf(payload);
      return user && payload.exp ? { user, exp: payload.exp } : undefined;
    } catch {
      return undefined;
    }
  }

  return async (c, next) => {
    if (skip(c)) return next();

    if (c.req.path === CALLBACK_PATH) {
      const token = c.req.query("token");
      const verified = await verify(token);
      if (!verified) return c.json({ error: "invalid login token" }, 401);
      setCookie(c, SESSION_COOKIE, token!, {
        httpOnly: true,
        secure,
        sameSite: "Lax",
        path: "/",
        maxAge: Math.max(0, verified.exp - Math.floor(Date.now() / 1000)),
      });
      return c.redirect(safeReturn(c.req.query("return")), 302);
    }

    const verified = await verify(getCookie(c, SESSION_COOKIE));
    if (!verified) {
      if (c.req.method === "GET" && (c.req.header("accept") ?? "").includes("text/html")) {
        const url = new URL(c.req.url);
        const back = `${url.pathname}${url.search}`;
        return c.redirect(`${loginUrl}?app=${encodeURIComponent(appId)}&return=${encodeURIComponent(back)}`, 302);
      }
      return c.json({ error: "not logged in" }, 401);
    }
    if (!allowed(verified.user, auth)) return c.json({ error: "forbidden" }, 403);
    c.set(USER_KEY as never, verified.user as never);
    await next();
  };
}
