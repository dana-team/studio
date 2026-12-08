// The contract for an app's functions. A function is written once against
// FnRequest/FnResponse; defineFunction makes it a Fission Node handler for
// production (cfunc) and exposes the plain handler to the preview shim.

export interface FnRequest {
  method: string;
  /** The trigger's own path, e.g. "/run" (without the cfunc /<namespace>/<function> prefix). */
  path: string;
  query: Record<string, string>;
  /** Lower-case header names. */
  headers: Record<string, string>;
  body: unknown;
  /**
   * "cron" when the request carries Fission's X-Fission-Timer-Name header.
   * Any HTTP caller can send that header, so this is not proof that the
   * scheduler made the call: never base an access decision on it.
   */
  trigger: "http" | "cron";
}

export interface FnResponse {
  status?: number;
  headers?: Record<string, string>;
  body?: unknown;
}

export type FnHandler = (req: FnRequest) => Promise<FnResponse | void>;

export interface FissionResponse {
  status: number;
  headers: Record<string, string>;
  body: string | undefined;
}

/** A Fission Node handler that also carries the plain handler. */
export type DefinedFunction = ((context: { request: FissionRequestLike }) => Promise<FissionResponse>) & { handler: FnHandler };

interface FissionRequestLike {
  method?: string;
  path?: string;
  query?: Record<string, unknown>;
  headers?: Record<string, unknown>;
  body?: unknown;
}

const TIMER_HEADER = "x-fission-timer-name";

function stringRecord(input: Record<string, unknown> | undefined, lower: boolean): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(input ?? {})) {
    if (v === undefined) continue;
    out[lower ? k.toLowerCase() : k] = Array.isArray(v) ? v.join(",") : String(v);
  }
  return out;
}

/** Turns a handler result into the status, headers and body to send. */
export function toResponse(result: FnResponse | void): FissionResponse {
  if (!result) return { status: 204, headers: {}, body: undefined };
  const headers = stringRecord(result.headers, true);
  let body: string | undefined;
  if (result.body === undefined || typeof result.body === "string") {
    body = result.body;
  } else {
    body = JSON.stringify(result.body);
    headers["content-type"] ??= "application/json";
  }
  return { status: result.status ?? 200, headers, body };
}

/** Runs a handler, answering 500 without the error's text when it throws. */
export async function invoke(handler: FnHandler, req: FnRequest): Promise<FissionResponse> {
  try {
    return toResponse(await handler(req));
  } catch (err) {
    console.error(`rcs function ${req.method} ${req.path} failed:`, err);
    return { status: 500, headers: { "content-type": "application/json" }, body: JSON.stringify({ error: "internal error" }) };
  }
}

/** Defines an app function. Export the result as the module's default export. */
export function defineFunction(handler: FnHandler): DefinedFunction {
  const fission = async (context: { request: FissionRequestLike }): Promise<FissionResponse> => {
    const r = context.request;
    const headers = stringRecord(r.headers, true);
    return invoke(handler, {
      method: (r.method ?? "GET").toUpperCase(),
      path: r.path ?? "/",
      query: stringRecord(r.query, false),
      headers,
      body: r.body,
      trigger: headers[TIMER_HEADER] ? "cron" : "http",
    });
  };
  return Object.assign(fission, { handler });
}
