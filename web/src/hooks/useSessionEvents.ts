// The session's view, built by replaying its event stream from the start and
// following it live. onEvent sees each event too, for side effects such as
// refreshing the file tree.
import { useEffect, useReducer, useRef, useState } from "react";
import { openEvents, type StreamStatus, type StudioEvent } from "../api/events";
import { emptyView, sessionReducer } from "../session/reducer";

export function useSessionEvents(sessionId: string, onEvent?: (e: StudioEvent) => void) {
  const [view, dispatch] = useReducer(sessionReducer, undefined, emptyView);
  const [status, setStatus] = useState<StreamStatus>("reconnecting");
  const handler = useRef(onEvent);
  handler.current = onEvent;

  useEffect(() => {
    return openEvents(sessionId, {
      onEvent: (e) => {
        dispatch(e);
        handler.current?.(e);
      },
      onStatus: setStatus,
    });
  }, [sessionId]);

  return { view, status };
}
