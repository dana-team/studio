// The session's event stream (SSE). EventSource cannot send the Authorization
// header, so this reads the stream with fetch. Persisted events carry an id
// (their seq); after a drop the stream resumes with Last-Event-ID, and an
// event at or below the last seq seen is dropped, so nothing arrives twice.
import { getToken, sendToLogin } from "./auth";

export interface SSEEvent {
  id?: string;
  event: string;
  data: string;
}

export interface StudioEvent {
  /** 0 for transient events (such as file.streaming), which are not replayed. */
  seq: number;
  type: string;
  at: string;
  data: any;
}

export type StreamStatus = "open" | "reconnecting" | "ended";

export interface EventHandlers {
  /** Resume after this seq (the last one the caller already has). */
  after?: number;
  onEvent(e: StudioEvent): void;
  onStatus?(s: StreamStatus): void;
}

/** Splits complete events off the front of buffer; rest is the incomplete tail. */
export function parseSSE(buffer: string): { events: SSEEvent[]; rest: string } {
  const text = buffer.replace(/\r\n?/g, "\n");
  const events: SSEEvent[] = [];
  let start = 0;
  for (let end = text.indexOf("\n\n", start); end !== -1; end = text.indexOf("\n\n", start)) {
    const block = text.slice(start, end);
    start = end + 2;
    let id: string | undefined;
    let event = "message";
    const data: string[] = [];
    for (const line of block.split("\n")) {
      if (line === "" || line.startsWith(":")) continue;
      const colon = line.indexOf(":");
      const field = colon === -1 ? line : line.slice(0, colon);
      let value = colon === -1 ? "" : line.slice(colon + 1);
      if (value.startsWith(" ")) value = value.slice(1);
      if (field === "id") id = value;
      else if (field === "event") event = value;
      else if (field === "data") data.push(value);
    }
    if (data.length === 0) continue;
    events.push(id === undefined ? { event, data: data.join("\n") } : { id, event, data: data.join("\n") });
  }
  return { events, rest: text.slice(start) };
}

const FIRST_DELAY_MS = 1000;
const MAX_DELAY_MS = 15_000;

/** Opens the session's event stream; returns a function that closes it. */
export function openEvents(sessionId: string, h: EventHandlers): () => void {
  let lastSeq = h.after ?? 0;
  let delay = FIRST_DELAY_MS;
  let closed = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let abort: AbortController | undefined;

  const status = (s: StreamStatus) => {
    if (!closed) h.onStatus?.(s);
  };

  const deliver = (raw: SSEEvent) => {
    let ev: StudioEvent;
    try {
      ev = JSON.parse(raw.data) as StudioEvent;
    } catch {
      return;
    }
    if (ev.seq > 0) {
      if (ev.seq <= lastSeq) return;
      lastSeq = ev.seq;
    }
    h.onEvent(ev);
  };

  const retry = () => {
    if (closed) return;
    status("reconnecting");
    timer = setTimeout(connect, delay);
    delay = Math.min(delay * 2, MAX_DELAY_MS);
  };

  const end = () => {
    status("ended");
    closed = true;
  };

  async function connect(): Promise<void> {
    if (closed) return;
    abort = new AbortController();
    const headers = new Headers({ accept: "text/event-stream" });
    const token = getToken();
    if (token) headers.set("authorization", `Bearer ${token}`);
    if (lastSeq > 0) headers.set("last-event-id", String(lastSeq));
    let res: Response;
    try {
      res = await fetch(`/api/v1/sessions/${encodeURIComponent(sessionId)}/events`, { headers, signal: abort.signal });
    } catch {
      return retry();
    }
    if (res.status === 401) {
      end();
      sendToLogin();
      return;
    }
    if (res.status === 403 || res.status === 404) return end();
    if (!res.ok || !res.body) return retry();

    delay = FIRST_DELAY_MS;
    status("open");
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done || closed) break;
        const parsed = parseSSE(buffer + decoder.decode(value, { stream: true }));
        buffer = parsed.rest;
        for (const ev of parsed.events) {
          if (closed) break;
          deliver(ev);
        }
      }
    } catch {
      // A dropped connection: reconnect below.
    }
    retry();
  }

  void connect();
  return () => {
    closed = true;
    clearTimeout(timer);
    abort?.abort();
  };
}
