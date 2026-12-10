// Calls studio's API with the user's token. Errors arrive as
// {"error": {"code", "message", ...details}} and become ApiError.
import { getToken, sendToLogin } from "./auth";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: Record<string, unknown>;

  constructor(status: number, code: string, message: string, details: Record<string, unknown> = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export type ApiInit = RequestInit & { json?: unknown };

/** Turns a failed response into an ApiError. */
export async function toApiError(res: Response): Promise<ApiError> {
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    body = undefined;
  }
  const err = (body as { error?: Record<string, unknown> } | undefined)?.error;
  if (err && typeof err === "object") {
    const { code, message, ...details } = err;
    return new ApiError(
      res.status,
      typeof code === "string" ? code : `HTTP_${res.status}`,
      typeof message === "string" ? message : res.statusText || `HTTP ${res.status}`,
      details,
    );
  }
  return new ApiError(res.status, `HTTP_${res.status}`, res.statusText || `HTTP ${res.status}`);
}

/** fetch with JSON in and out, and without the token or the 401 redirect: for the login calls. */
export async function request<T>(path: string, init: ApiInit = {}): Promise<T> {
  const { json, ...rest } = init;
  const headers = new Headers(rest.headers);
  if (json !== undefined) {
    headers.set("content-type", "application/json");
    rest.body = JSON.stringify(json);
  }
  if (!headers.has("accept")) headers.set("accept", "application/json");
  const res = await fetch(path, { ...rest, headers });
  if (!res.ok) throw await toApiError(res);
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

/** Calls studio's API as the logged-in user. A 401 sends the user to log in. */
export async function api<T>(path: string, init: ApiInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  const token = getToken();
  if (token) headers.set("authorization", `Bearer ${token}`);
  try {
    return await request<T>(path, { ...init, headers });
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) sendToLogin();
    throw e;
  }
}
