import { describe, expect, it } from "vitest";
import type { StudioEvent } from "../src/api/events";
import { emptyView, sessionReducer, type SessionView } from "../src/session/reducer";
import { reasons } from "../src/session/reasons";

let seq = 0;
function ev(type: string, data: unknown, persisted = true): StudioEvent {
  return { seq: persisted ? ++seq : 0, type, at: "2026-12-10T12:00:00Z", data };
}

function apply(events: StudioEvent[], from: SessionView = emptyView()): SessionView {
  return events.reduce(sessionReducer, from);
}

describe("sessionReducer", () => {
  it("streams a file from deltas and marks it written", () => {
    const started = apply([ev("round.started", { round: 1, request: "add a page" })]);
    const streaming = apply(
      [
        ev("file.streaming", { path: "web/src/A.tsx", delta: "export " }, false),
        ev("file.streaming", { path: "web/src/B.tsx", delta: "// b" }, false),
        ev("file.streaming", { path: "web/src/A.tsx", delta: "const a = 1;" }, false),
      ],
      started,
    );
    expect(streaming.files["web/src/A.tsx"]).toEqual({ streaming: "export const a = 1;", written: false });
    expect(streaming.files["web/src/B.tsx"]).toEqual({ streaming: "// b", written: false });
    // The viewer follows the file most recently started.
    expect(streaming.selected).toBe("web/src/B.tsx");
    const written = sessionReducer(streaming, ev("file.written", { path: "web/src/A.tsx", bytes: 19 }));
    expect(written.files["web/src/A.tsx"]).toEqual({ written: true });
    expect(written.files["web/src/B.tsx"]).toEqual({ streaming: "// b", written: false });
  });

  it("a replay after reload rebuilds the same view", () => {
    const events = [
      ev("session.started", { appId: "c1/team-a/shop", draftHead: "abc" }),
      ev("session.conflict", { files: ["web/src/App.tsx"] }),
      ev("round.started", { round: 1, request: "add tickets" }),
      ev("tool.call", { id: "t1", name: "write_file", path: "web/src/T.tsx" }),
      ev("file.written", { path: "web/src/T.tsx", bytes: 10 }),
      ev("tool.call", { id: "t2", name: "run_check", path: "" }),
      ev("tool.error", { name: "run_check", message: "unknown check" }),
      ev("check.started", { name: "typecheck" }),
      ev("check.finished", { name: "typecheck", exitCode: 0, timedOut: false, outputTail: "" }),
      ev("check.started", { name: "test" }),
      ev("check.finished", { name: "test", exitCode: 1, timedOut: false, outputTail: "1 failed" }),
      ev("round.committed", { round: 1, sha: "deadbeef", summary: "Added tickets" }),
      ev("workspace.restored", { files: 12 }),
      ev("round.started", { round: 2, request: "more" }),
      ev("round.failed", { round: 2, reason: "step_limit", message: "too many steps" }),
      ev("session.ended", { reason: "ended" }),
    ];
    const once = apply(events);
    expect(apply(events)).toEqual(once);
    // Replaying onto a view that already has the events changes nothing (a
    // reconnect that replays from the start).
    expect(apply(events, once)).toEqual(once);
    expect(once.rounds.map((r) => [r.n, r.status])).toEqual([
      [1, "committed"],
      [2, "failed"],
    ]);
    expect(once.rounds[0]!.summary).toBe("Added tickets");
    expect(once.rounds[0]!.tools.map((t) => [t.name, t.error])).toEqual([
      ["write_file", undefined],
      ["run_check", "unknown check"],
    ]);
    // Checks belong to the current round: round 2 started with none.
    expect(once.checks).toEqual({});
    expect(apply(events.slice(0, 12)).checks).toEqual({ typecheck: "passed", test: "failed" });
    expect(once.conflicts).toEqual(["web/src/App.tsx"]);
    expect(once.ended).toBe("ended");
  });

  it("round.failed shows the reason text", () => {
    const view = apply([ev("round.started", { round: 1, request: "x" }), ev("round.failed", { round: 1, reason: "checks_failed", message: "test failed" })]);
    const round = view.rounds[0]!;
    expect(round.status).toBe("failed");
    expect(round.reasonText).toBe(reasons.checks_failed!.text);
    expect(round.next).toBe(reasons.checks_failed!.next);
    expect(round.message).toBe("test failed");
  });

  it("a cancelled round is shown as cancelled", () => {
    const view = apply([ev("round.started", { round: 1, request: "x" }), ev("round.failed", { round: 1, reason: "cancelled", message: "cancelled" })]);
    expect(view.rounds[0]!.status).toBe("cancelled");
    const other = apply([ev("round.started", { round: 1, request: "x" }), ev("round.cancelled", { round: 1 })]);
    expect(other.rounds[0]!.status).toBe("cancelled");
  });

  it("every plan 3 reason has a sentence and a next step", () => {
    for (const code of ["step_limit", "checks_failed", "model_error", "auth_expired", "draft_moved", "workspace_error", "cancelled", "interrupted", "internal_error"]) {
      expect(reasons[code]?.text, code).toBeTruthy();
      expect(reasons[code]?.next, code).toBeTruthy();
    }
  });

  it("keeps the last 500 preview log lines", () => {
    const lines = Array.from({ length: 510 }, (_, i) => ev("preview.log", { line: `line ${i}` }, false));
    const view = apply(lines);
    expect(view.logs).toHaveLength(500);
    expect(view.logs[0]).toBe("line 10");
    expect(view.logs.at(-1)).toBe("line 509");
  });

  it("streams the model's text into the running round", () => {
    const view = apply([ev("round.started", { round: 1, request: "x" }), ev("model.text", { delta: "Hel" }, false), ev("model.text", { delta: "lo" }, false)]);
    expect(view.rounds[0]!.text).toBe("Hello");
  });

  it("unknown events change nothing", () => {
    const before = apply([ev("round.started", { round: 1, request: "x" })]);
    expect(sessionReducer(before, ev("something.new", { x: 1 }))).toBe(before);
    expect(sessionReducer(before, ev("file.streaming", { nope: true }, false))).toBe(before);
  });
});
