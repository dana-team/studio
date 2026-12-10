import { useState, type FormEvent, type KeyboardEvent } from "react";
import type { RoundView } from "../session/reducer";

interface Props {
  rounds: RoundView[];
  checks: Record<string, "running" | "passed" | "failed">;
  /** A round is running or a message is being sent. */
  busy: boolean;
  readOnly: boolean;
  error?: string;
  onSend(text: string): Promise<unknown>;
  onCancel(): void;
}

const statusLabel: Record<RoundView["status"], string> = {
  running: "working…",
  committed: "done",
  failed: "failed",
  cancelled: "cancelled",
};

export function ChatPane({ rounds, checks, busy, readOnly, error, onSend, onCancel }: Props) {
  const [text, setText] = useState("");
  const running = rounds.at(-1)?.status === "running";

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    const t = text.trim();
    if (!t || busy || readOnly) return;
    try {
      await onSend(t);
      setText("");
    } catch {
      // The error is shown by the page; keep the text so it can be sent again.
    }
  }

  function onKey(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void submit();
  }

  return (
    <section className="flex min-h-0 flex-col border-r" aria-label="Chat">
      <ol className="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-sm">
        {rounds.length === 0 && <li className="text-neutral-500">Describe what the app should do or what to change.</li>}
        {rounds.map((r) => (
          <li key={r.n} className="space-y-2">
            <p className="ml-6 whitespace-pre-wrap rounded-lg bg-neutral-900 px-3 py-2 text-white">{r.request}</p>
            {r.text && <p className="whitespace-pre-wrap text-neutral-700">{r.text}</p>}
            {r.tools.length > 0 && (
              <ul className="space-y-0.5 font-mono text-xs text-neutral-500">
                {r.tools.map((t, i) => (
                  <li key={`${t.id}-${i}`} className={t.error ? "text-red-700" : ""}>
                    {t.name}
                    {t.path ? ` ${t.path}` : ""}
                    {t.error ? ` — ${t.error}` : ""}
                  </li>
                ))}
              </ul>
            )}
            {r.status === "running" && Object.keys(checks).length > 0 && (
              <p className="text-xs text-neutral-500">
                {Object.entries(checks)
                  .map(([name, s]) => `${name}: ${s}`)
                  .join(" · ")}
              </p>
            )}
            <div className={`rounded-md px-3 py-2 ${r.status === "committed" ? "bg-emerald-50" : r.status === "running" ? "bg-neutral-100" : "bg-amber-50"}`}>
              <p className="text-xs uppercase tracking-wide text-neutral-500">{statusLabel[r.status]}</p>
              {r.summary && <p className="whitespace-pre-wrap">{r.summary}</p>}
              {r.reasonText && (
                <>
                  <p>{r.reasonText}</p>
                  {r.message && r.message !== r.reasonText && <p className="mt-1 text-xs text-neutral-600">{r.message}</p>}
                  <p className="mt-1 text-neutral-600">{r.next}</p>
                </>
              )}
              {r.failures?.map((f) => (
                <details key={f.check} className="mt-1 text-xs">
                  <summary>
                    {f.check} {f.timedOut ? "timed out" : `exited ${f.exitCode}`}
                  </summary>
                  <pre className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap rounded bg-white p-2">{f.output}</pre>
                </details>
              ))}
            </div>
          </li>
        ))}
      </ol>
      <form onSubmit={submit} className="space-y-2 border-t p-3">
        {error && (
          <p role="alert" className="text-sm text-red-700">
            {error}
          </p>
        )}
        <label className="sr-only" htmlFor="chat-message">
          Message
        </label>
        <textarea
          id="chat-message"
          className="h-24 w-full resize-none rounded-md border px-3 py-2 text-sm disabled:bg-neutral-100"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={onKey}
          disabled={busy || readOnly}
          placeholder={readOnly ? "This session is read-only." : "Add a page that lists tickets…"}
        />
        <div className="flex justify-end gap-2">
          {running && !readOnly && (
            <button type="button" onClick={onCancel} className="rounded-md border px-3 py-1.5 text-sm">
              Cancel
            </button>
          )}
          <button type="submit" disabled={busy || readOnly || !text.trim()} className="rounded-md bg-neutral-900 px-3 py-1.5 text-sm text-white disabled:opacity-50">
            Send
          </button>
        </div>
      </form>
    </section>
  );
}
