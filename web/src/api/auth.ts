// The user's capp-backend token, kept in localStorage as capp-frontend does.
import { nav } from "./nav";

const KEY = "studio.auth";
/** A pasted token has no known expiry; it is kept this long. */
export const PASTED_TOKEN_TTL_MS = 8 * 60 * 60 * 1000;

interface Stored {
  token: string;
  expiresAt: string;
}

export function getToken(): string | null {
  let stored: Partial<Stored>;
  try {
    stored = JSON.parse(localStorage.getItem(KEY) ?? "null") ?? {};
  } catch {
    return null;
  }
  if (typeof stored.token !== "string" || typeof stored.expiresAt !== "string") return null;
  const expires = Date.parse(stored.expiresAt);
  if (!(expires > Date.now())) {
    localStorage.removeItem(KEY);
    return null;
  }
  return stored.token;
}

export function setToken(token: string, expiresAt: string): void {
  localStorage.setItem(KEY, JSON.stringify({ token, expiresAt } satisfies Stored));
  sentToLogin = false;
}

export function clearToken(): void {
  localStorage.removeItem(KEY);
}

/**
 * A same-origin path to go to after login, or "/". Anything that would leave
 * the origin once a browser resolves it (absolute URLs, "//host", "/\host",
 * control characters) is refused.
 */
export function safeNext(value: string | null | undefined): string {
  if (!value || !value.startsWith("/") || /[\x00-\x1f\x7f\\]/.test(value)) return "/";
  const base = "http://studio.invalid";
  let url: URL;
  try {
    url = new URL(value, base);
  } catch {
    return "/";
  }
  if (url.origin !== base || url.pathname === "/login") return "/";
  return `${url.pathname}${url.search}${url.hash}`;
}

export function loginPath(next: string): string {
  return `/login?next=${encodeURIComponent(next)}`;
}

let sentToLogin = false;

/**
 * The token was refused: forget it and go to login, coming back here after.
 * Only the first refusal navigates, so parallel calls that all get a 401
 * cause one redirect.
 */
export function sendToLogin(): void {
  clearToken();
  if (sentToLogin) return;
  sentToLogin = true;
  nav.assign(loginPath(safeNext(nav.here())));
}
