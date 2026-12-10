// The editor's view of a session, built from its event stream. The reducer
// is pure: replaying the same events from an empty view (a reload) gives the
// same view, and a persisted event at or below the last seq applied (a
// replay onto a view that has it) changes nothing.
import type { StudioEvent } from "../api/events";
import { reasonFor } from "./reasons";

export type RoundStatus = "running" | "committed" | "failed" | "cancelled";

export interface ToolView {
  id: string;
  name: string;
  path?: string;
  error?: string;
}

export interface CheckFailure {
  check: string;
  exitCode: number;
  timedOut: boolean;
  output: string;
}

export interface RoundView {
  n: number;
  request: string;
  status: RoundStatus;
  /** The model's text, streamed (transient: not rebuilt by a replay). */
  text: string;
  tools: ToolView[];
  summary?: string;
  sha?: string;
  reason?: string;
  reasonText?: string;
  next?: string;
  message?: string;
  failures?: CheckFailure[];
}

export interface FileView {
  streaming?: string;
  written: boolean;
}

export interface SessionView {
  rounds: RoundView[];
  files: Record<string, FileView>;
  selected?: string;
  checks: Record<string, "running" | "passed" | "failed">;
  ended?: string;
  logs: string[];
  /** Files main and the draft conflict on, from session.conflict. */
  conflicts: string[];
  /** The last persisted seq applied. */
  seq: number;
}

export const MAX_LOG_LINES = 500;

export function emptyView(): SessionView {
  return { rounds: [], files: {}, checks: {}, logs: [], conflicts: [], seq: 0 };
}

type Data = Record<string, unknown>;

const str = (v: unknown): string | undefined => (typeof v === "string" ? v : undefined);
const num = (v: unknown): number | undefined => (typeof v === "number" ? v : undefined);

/** Replaces the round numbered n (or the last round) using f. */
function withRound(view: SessionView, n: number | undefined, f: (r: RoundView) => RoundView): SessionView {
  const i = n === undefined ? view.rounds.length - 1 : view.rounds.findLastIndex((r) => r.n === n);
  if (i < 0) return view;
  const rounds = view.rounds.slice();
  rounds[i] = f(rounds[i]!);
  return { ...view, rounds };
}

function apply(view: SessionView, type: string, d: Data): SessionView {
  switch (type) {
    case "session.started":
      return { ...view, ended: undefined };
    case "session.conflict": {
      const files = Array.isArray(d.files) ? d.files.filter((f): f is string => typeof f === "string") : [];
      return { ...view, conflicts: files };
    }
    case "round.started": {
      const n = num(d.round);
      if (n === undefined) return view;
      return { ...view, checks: {}, rounds: [...view.rounds, { n, request: str(d.request) ?? "", status: "running", text: "", tools: [] }] };
    }
    case "model.text": {
      const delta = str(d.delta);
      if (!delta) return view;
      return withRound(view, undefined, (r) => (r.status === "running" ? { ...r, text: r.text + delta } : r));
    }
    case "tool.call": {
      const name = str(d.name);
      if (!name) return view;
      const path = str(d.path) || undefined;
      let next = withRound(view, undefined, (r) => ({ ...r, tools: [...r.tools, { id: str(d.id) ?? "", name, ...(path ? { path } : {}) }] }));
      if (name === "delete_file" && path && next.files[path]) {
        const files = { ...next.files };
        delete files[path];
        next = { ...next, files, selected: next.selected === path ? undefined : next.selected };
      }
      return next;
    }
    case "tool.error": {
      const name = str(d.name);
      const message = str(d.message) ?? "";
      return withRound(view, undefined, (r) => {
        const i = r.tools.findLastIndex((t) => t.name === name && t.error === undefined);
        if (i < 0) return r;
        const tools = r.tools.slice();
        tools[i] = { ...tools[i]!, error: message };
        return { ...r, tools };
      });
    }
    case "file.streaming": {
      const path = str(d.path);
      const delta = str(d.delta);
      if (!path || delta === undefined) return view;
      const prev = view.files[path];
      const streaming = (prev?.streaming ?? "") + delta;
      const selected = prev?.streaming === undefined ? path : view.selected;
      return { ...view, selected, files: { ...view.files, [path]: { streaming, written: false } } };
    }
    case "file.written": {
      const path = str(d.path);
      if (!path) return view;
      return { ...view, files: { ...view.files, [path]: { written: true } } };
    }
    case "check.started": {
      const name = str(d.name);
      if (!name) return view;
      return { ...view, checks: { ...view.checks, [name]: "running" } };
    }
    case "check.finished": {
      const name = str(d.name);
      if (!name) return view;
      const passed = d.exitCode === 0 && d.timedOut !== true;
      return { ...view, checks: { ...view.checks, [name]: passed ? "passed" : "failed" } };
    }
    case "round.committed":
      return withRound(view, num(d.round), (r) => ({ ...r, status: "committed", sha: str(d.sha), summary: str(d.summary) }));
    case "round.failed": {
      const reason = str(d.reason);
      const why = reasonFor(reason);
      const failures = Array.isArray(d.checks) ? (d.checks as CheckFailure[]) : undefined;
      return withRound(view, num(d.round), (r) => ({
        ...r,
        status: reason === "cancelled" ? "cancelled" : "failed",
        reason,
        reasonText: why.text,
        next: why.next,
        message: str(d.message),
        ...(failures ? { failures } : {}),
      }));
    }
    case "round.cancelled":
      return withRound(view, num(d.round), (r) => ({ ...r, status: "cancelled" }));
    case "workspace.restored":
      return { ...view, logs: [...view.logs, `[studio] the preview workspace was restored (${num(d.files) ?? 0} files)`].slice(-MAX_LOG_LINES) };
    case "session.ended":
      return {
        ...view,
        ended: str(d.reason) ?? "ended",
        rounds: view.rounds.map((r) => (r.status === "running" ? { ...r, status: "failed", ...reasonText("interrupted") } : r)),
      };
    case "preview.log": {
      const line = str(d.line);
      if (line === undefined) return view;
      return { ...view, logs: [...view.logs, line].slice(-MAX_LOG_LINES) };
    }
    default:
      return view;
  }
}

function reasonText(code: string) {
  const r = reasonFor(code);
  return { reason: code, reasonText: r.text, next: r.next };
}

export function sessionReducer(view: SessionView, e: StudioEvent): SessionView {
  if (e.seq > 0 && e.seq <= view.seq) return view;
  const data = e.data && typeof e.data === "object" ? (e.data as Data) : {};
  const next = apply(view, e.type, data);
  if (next === view) return view;
  return e.seq > 0 ? { ...next, seq: e.seq } : next;
}
