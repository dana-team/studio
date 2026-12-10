// The capp-backend-shaped part of the mock: login, identity, clusters and
// namespaces. Studio passes these through from capp-backend, so this module
// is meant to move into the mock capp-frontend uses too (its own repository
// or capp-backend's); keep it free of studio's own concepts.
import { randomBytes } from "node:crypto";
import { fail, route, send, str, type Route, type User } from "./http.ts";

export interface Namespace {
  name: string;
  /** The user may create and change things here (studio needs edit rights). */
  canEdit: boolean;
}

export interface BackendOptions {
  now: () => number;
  /** capp-backend's auth mode: openshift and ldap show a password form. */
  mode?: string;
  tokenTtlMs?: number;
}

export const CLUSTER = "cluster-a";

export const NAMESPACES: Namespace[] = [
  { name: "team-a", canEdit: true },
  { name: "team-b", canEdit: true },
  { name: "shared", canEdit: false },
];

/** Groups by username; anyone else gets no groups. */
const GROUPS: Record<string, string[]> = { alice: ["team-a"], bob: ["team-a", "team-b"] };

export class Backend {
  private readonly tokens = new Map<string, { user: User; expires: number }>();
  readonly mode: string;
  private readonly ttl: number;
  private readonly now: () => number;

  constructor(opts: BackendOptions) {
    this.now = opts.now;
    this.mode = opts.mode ?? "openshift";
    this.ttl = opts.tokenTtlMs ?? 8 * 60 * 60 * 1000;
    // A fixed token to paste in "Use a token" (as `oc whoami -t` would give).
    this.tokens.set("dev-token", { user: userOf("dev"), expires: Number.MAX_SAFE_INTEGER });
  }

  /** The user behind a token, or undefined when it is unknown or expired. */
  whoami(token: string | undefined): User | undefined {
    const t = token ? this.tokens.get(token) : undefined;
    return t && t.expires > this.now() ? t.user : undefined;
  }

  login(username: string): { accessToken: string; expiresAt: string } {
    const accessToken = `mock-${randomBytes(16).toString("hex")}`;
    const expires = this.now() + this.ttl;
    this.tokens.set(accessToken, { user: userOf(username), expires });
    return { accessToken, expiresAt: new Date(expires).toISOString() };
  }

  routes(): Route[] {
    return [
      route("GET", "/api/v1/auth/mode", ({ res }) => send(res, 200, { mode: this.mode }), { auth: false }),
      route(
        "POST",
        "/api/v1/auth/login",
        ({ res, body }) => {
          const username = str(body, "username");
          const password = str(body, "password");
          if (!username || !password) return fail(res, 400, "INVALID_REQUEST", "username and password are required");
          // Any password logs in, except "wrong" (to try the error path).
          if (password === "wrong") return fail(res, 401, "UNAUTHORIZED", "invalid username or password");
          send(res, 200, this.login(username));
        },
        { auth: false },
      ),
      route("GET", "/api/v1/me", ({ res, user }) => send(res, 200, user)),
      route("GET", "/api/v1/clusters", ({ res }) => send(res, 200, { items: [CLUSTER] })),
      route("GET", "/api/v1/clusters/:cluster/namespaces", ({ res, params }) => {
        if (params.cluster !== CLUSTER) return fail(res, 404, "NOT_FOUND", `unknown cluster ${params.cluster}`);
        send(res, 200, {
          items: NAMESPACES.map((n) => ({ name: n.name, status: "Active", canEdit: n.canEdit })),
          total: NAMESPACES.length,
          canCreate: false,
        });
      }),
    ];
  }
}

function userOf(username: string): User {
  return { username, groups: GROUPS[username] ?? [] };
}

export function namespace(name: string): Namespace | undefined {
  return NAMESPACES.find((n) => n.name === name);
}
