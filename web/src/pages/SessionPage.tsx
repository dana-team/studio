// "/sessions/:id": the editor (spec D7): chat, files and the live app side
// by side, driven by the session's event stream.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { StudioEvent } from "../api/events";
import { appPath, type App, type Publish, type Session } from "../api/types";
import { ChatPane } from "../components/ChatPane";
import { FilesPane } from "../components/FilesPane";
import { PreviewPane } from "../components/PreviewPane";
import { useHeartbeat } from "../hooks/useHeartbeat";
import { usePublishes } from "../hooks/usePublishes";
import { useSessionEvents } from "../hooks/useSessionEvents";
import { explain } from "../lib/messages";

const ROUND_END = new Set(["round.committed", "round.failed", "round.cancelled"]);

function endedText(reason: string, lockedBy?: string): string {
  if (lockedBy) return `${lockedBy} took this app over. This editor is read-only now.`;
  if (reason === "taken_over") return "Someone else took this app over. This editor is read-only now.";
  return "This session has ended. Open the editor from the app page to start a new one.";
}

export function SessionPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const base = `/api/v1/sessions/${encodeURIComponent(id)}`;
  const [selected, setSelected] = useState<string>();

  const session = useQuery({ queryKey: ["session", id], queryFn: () => api<{ session: Session }>(base).then((r) => r.session) });
  const [cluster = "", namespace = "", appName = ""] = session.data?.appId.split("/") ?? [];
  const app = useQuery({
    queryKey: ["app", cluster, namespace, appName],
    enabled: !!appName,
    queryFn: () => api<App>(appPath(cluster, namespace, appName)),
  });

  const onEvent = useCallback(
    (e: StudioEvent) => {
      if (e.type === "file.written" || ROUND_END.has(e.type) || e.type === "workspace.restored") {
        void queryClient.invalidateQueries({ queryKey: ["files", id] });
        const path = typeof e.data?.path === "string" ? e.data.path : undefined;
        void queryClient.invalidateQueries({ queryKey: path ? ["file", id, path] : ["file", id] });
      }
    },
    [queryClient, id],
  );
  const { view } = useSessionEvents(id, onEvent);
  const { publishes, refresh: refreshPublishes } = usePublishes(cluster, namespace, appName, !!appName);
  const live = publishes.some((p) => p.phase === "live");
  const ended = view.ended !== undefined || session.data?.status === "ended";
  const { lockedBy } = useHeartbeat(id, !!session.data && !ended);
  const readOnly = ended || lockedBy !== undefined;

  const send = useMutation({ mutationFn: (text: string) => api<{ round: number }>(`${base}/messages`, { method: "POST", json: { text } }) });
  const cancel = useMutation({ mutationFn: () => api(`${base}/cancel`, { method: "POST" }) });
  const publish = useMutation({
    mutationFn: () => api<Publish>(`${appPath(cluster, namespace, appName)}/publish`, { method: "POST" }),
    onSettled: () => void refreshPublishes(),
  });
  const end = useMutation({
    mutationFn: () => api(base, { method: "DELETE" }),
    onSuccess: () => navigate(`/c/${cluster}/ns/${namespace}/apps/${appName}`),
  });

  const last = view.rounds.at(-1);
  const running = last?.status === "running";
  // Sent but the stream has not shown the round yet: still busy.
  const waiting = send.isSuccess && send.data !== undefined && (!last || last.n < send.data.round);
  const busy = send.isPending || running || waiting;
  const appPage = `/c/${cluster}/ns/${namespace}/apps/${appName}`;
  const headerError = publish.error ?? end.error ?? session.error;

  return (
    <div className="grid h-screen grid-rows-[auto_auto_1fr] bg-white text-neutral-900">
      <header className="flex flex-wrap items-center gap-3 border-b px-4 py-2 text-sm">
        <Link to="/" className="font-semibold">
          Studio
        </Link>
        {appName && (
          <Link to={appPage} className="text-neutral-600 underline">
            {namespace}/{appName}
          </Link>
        )}
        {app.data && (
          <a href={app.data.webUrl} target="_blank" rel="noreferrer" className="text-neutral-600 underline">
            GitLab project
          </a>
        )}
        {app.data && live && (
          <a href={app.data.appUrl} target="_blank" rel="noreferrer" className="text-neutral-600 underline">
            Open the app
          </a>
        )}
        <span className="ml-auto" />
        {publish.isSuccess && (
          <Link to={appPage} className="text-emerald-700 underline">
            Publishing started
          </Link>
        )}
        <button
          type="button"
          disabled={!appName || busy || publish.isPending}
          onClick={() => publish.mutate()}
          className="rounded-md border px-3 py-1 disabled:opacity-50"
        >
          Publish
        </button>
        <button type="button" disabled={readOnly || end.isPending} onClick={() => end.mutate()} className="rounded-md border px-3 py-1 disabled:opacity-50">
          End session
        </button>
      </header>
      <div>
        {readOnly && (
          <p role="status" className="bg-amber-50 px-4 py-2 text-sm text-amber-900">
            {endedText(view.ended ?? "", lockedBy)}
          </p>
        )}
        {view.conflicts.length > 0 && (
          <p className="bg-amber-50 px-4 py-2 text-sm text-amber-900">
            main and the draft conflict in {view.conflicts.join(", ")}. Ask for the conflicts to be resolved before publishing.
          </p>
        )}
        {headerError && (
          <p role="alert" className="bg-red-50 px-4 py-2 text-sm text-red-800">
            {explain(headerError)}
          </p>
        )}
      </div>
      <div className="grid min-h-0 grid-cols-[minmax(20rem,1fr)_minmax(24rem,1.3fr)_minmax(24rem,1.3fr)]">
        <ChatPane
          rounds={view.rounds}
          checks={view.checks}
          busy={busy}
          readOnly={readOnly}
          error={send.error ? explain(send.error) : cancel.error ? explain(cancel.error) : undefined}
          onSend={(text) => send.mutateAsync(text)}
          onCancel={() => cancel.mutate()}
        />
        <FilesPane sessionId={id} files={view.files} selected={selected ?? view.selected} onSelect={setSelected} />
        <PreviewPane sessionId={id} logs={view.logs} enabled={!!session.data && !ended} />
      </div>
    </div>
  );
}
