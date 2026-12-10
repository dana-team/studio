import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import { explain } from "../lib/messages";

/**
 * The live preview: an iframe on a one-time login link to the session's
 * workspace. "New link" asks for a fresh one (a link works once).
 */
export function PreviewPane({ sessionId, logs, enabled }: { sessionId: string; logs: string[]; enabled: boolean }) {
  const [showLogs, setShowLogs] = useState(false);
  const link = useQuery({
    queryKey: ["preview-link", sessionId],
    enabled,
    staleTime: Infinity,
    gcTime: 0,
    queryFn: () => api<{ url: string }>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/preview-link`, { method: "POST" }).then((r) => r.url),
  });

  return (
    <section className="flex min-h-0 flex-col" aria-label="Live app">
      <div className="flex items-center gap-2 border-b px-3 py-1.5 text-xs">
        <span className="mr-auto font-medium">Live app</span>
        <button type="button" className="underline" onClick={() => setShowLogs(!showLogs)}>
          {showLogs ? "Hide logs" : `Logs (${logs.length})`}
        </button>
        <button type="button" className="underline disabled:opacity-50" disabled={!enabled || link.isFetching} onClick={() => void link.refetch()}>
          New link
        </button>
      </div>
      {link.error && <p className="p-3 text-sm text-red-700">{explain(link.error)}</p>}
      <iframe
        title="Live app"
        src={link.data}
        className={`min-h-0 w-full flex-1 bg-white ${showLogs ? "hidden" : ""}`}
        sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-downloads"
      />
      {showLogs && <pre className="min-h-0 flex-1 overflow-auto bg-neutral-950 p-3 font-mono text-xs text-neutral-100">{logs.join("\n")}</pre>}
    </section>
  );
}
