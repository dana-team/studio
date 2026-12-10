// "/c/:cluster/ns/:namespace/apps/:app": the app, its publishes, and the
// buttons to edit, publish and sync it.
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { appPath, type App, type Publish, type Session } from "../api/types";
import { PrereqBanner } from "../components/PrereqBanner";
import { PublishList } from "../components/PublishList";
import { Shell } from "../components/Shell";
import { usePublishes } from "../hooks/usePublishes";
import { explain } from "../lib/messages";

export function AppPage() {
  const { cluster = "", namespace = "", app: name = "" } = useParams();
  const navigate = useNavigate();
  const base = appPath(cluster, namespace, name);
  const app = useQuery({ queryKey: ["app", cluster, namespace, name], queryFn: () => api<App>(base) });
  const { publishes, refresh } = usePublishes(cluster, namespace, name);

  const edit = useMutation({
    mutationFn: () => api<Session>(`${base}/sessions`, { method: "POST" }),
    onSuccess: (s) => navigate(`/sessions/${s.id}`),
  });
  const publish = useMutation({
    mutationFn: (kind: "publish" | "sync") => api<Publish>(`${base}/${kind}`, { method: "POST" }),
    onSettled: () => refresh(),
  });
  const error = edit.error ?? publish.error ?? app.error;
  const live = publishes.some((p) => p.phase === "live");
  const busy = edit.isPending || publish.isPending;

  return (
    <Shell>
      <main className="mx-auto max-w-4xl px-6 py-8">
        <p className="mb-2 text-sm">
          <Link to={`/c/${cluster}/ns/${namespace}`} className="text-neutral-500 underline">
            {namespace}
          </Link>
        </p>
        <PrereqBanner cluster={cluster} namespace={namespace} />
        <div className="mb-6 flex flex-wrap items-center gap-3">
          <h1 className="mr-auto text-xl font-semibold">{name}</h1>
          <button type="button" disabled={busy} onClick={() => edit.mutate()} className="rounded-md bg-neutral-900 px-3 py-1.5 text-sm text-white disabled:opacity-50">
            Open editor
          </button>
          <button type="button" disabled={busy} onClick={() => publish.mutate("publish")} className="rounded-md border px-3 py-1.5 text-sm disabled:opacity-50">
            Publish
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => publish.mutate("sync")}
            title="Build and deploy main as it is, for changes made outside studio"
            className="rounded-md border px-3 py-1.5 text-sm disabled:opacity-50"
          >
            Sync from main
          </button>
        </div>
        {error && (
          <p role="alert" className="mb-4 rounded-md bg-red-50 p-3 text-sm text-red-800">
            {explain(error)}
          </p>
        )}
        {app.data && (
          <dl className="mb-6 grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
            <dt className="text-neutral-500">Repository</dt>
            <dd>
              <a className="underline" href={app.data.webUrl} target="_blank" rel="noreferrer">
                {app.data.webUrl}
              </a>
            </dd>
            <dt className="text-neutral-500">Address</dt>
            <dd className="flex flex-wrap gap-x-3">
              <span>{app.data.appUrl.replace(/^https:\/\//, "")}</span>
              {live ? (
                <a className="underline" href={app.data.appUrl} target="_blank" rel="noreferrer">
                  Open the app
                </a>
              ) : (
                <span className="text-neutral-500">served there once a publish is live</span>
              )}
            </dd>
            <dt className="text-neutral-500">Created by</dt>
            <dd>{app.data.createdBy}</dd>
            {app.data.functions.length > 0 && (
              <>
                <dt className="text-neutral-500">Functions</dt>
                <dd>{app.data.functions.join(", ")}</dd>
              </>
            )}
          </dl>
        )}
        <h2 className="mb-2 text-sm font-semibold">Publishes</h2>
        <PublishList publishes={publishes} />
      </main>
    </Shell>
  );
}
