// Keeps the session's lock (spec D7) while the editor is open: a heartbeat
// now and every 30 s. A 409 LOCKED means someone else took the app over;
// the editor becomes read-only and the heartbeat stops.
import { useEffect, useState } from "react";
import { ApiError, api } from "../api/client";

export const HEARTBEAT_MS = 30_000;

export function useHeartbeat(sessionId: string, enabled = true): { lockedBy?: string } {
  const [lockedBy, setLockedBy] = useState<string>();

  useEffect(() => {
    if (!enabled || lockedBy !== undefined) return;
    let stopped = false;
    const beat = () =>
      api(`/api/v1/sessions/${encodeURIComponent(sessionId)}/heartbeat`, { method: "POST" }).catch((e: unknown) => {
        if (stopped || !(e instanceof ApiError) || e.code !== "LOCKED") return;
        setLockedBy(typeof e.details.owner === "string" ? e.details.owner : "someone else");
      });
    void beat();
    const timer = setInterval(beat, HEARTBEAT_MS);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [sessionId, enabled, lockedBy]);

  return lockedBy === undefined ? {} : { lockedBy };
}
