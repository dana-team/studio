// "/" and "/c/:cluster/ns/:namespace": pick a namespace, list its apps,
// create one.
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link, NavLink, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { nsPath, type App, type Items } from "../api/types";
import { NewAppDialog } from "../components/NewAppDialog";
import { PrereqBanner } from "../components/PrereqBanner";
import { Shell } from "../components/Shell";
import { explain } from "../lib/messages";

interface NamespaceItem {
  name: string;
  status?: string;
}

export function HomePage() {
  const params = useParams();
  const navigate = useNavigate();
  const clusters = useQuery({ queryKey: ["clusters"], queryFn: () => api<Items<string>>("/api/v1/clusters").then((r) => r.items) });
  const cluster = params.cluster ?? clusters.data?.[0];
  const namespace = params.namespace;
  const namespaces = useQuery({
    queryKey: ["namespaces", cluster],
    enabled: !!cluster,
    queryFn: () => api<Items<NamespaceItem>>(`/api/v1/clusters/${encodeURIComponent(cluster!)}/namespaces`).then((r) => r.items),
  });

  return (
    <Shell>
      <div className="mx-auto flex max-w-6xl gap-8 px-6 py-8">
        <nav className="w-56 shrink-0 text-sm" aria-label="Namespaces">
          {(clusters.data?.length ?? 0) > 1 && (
            <label className="mb-4 block space-y-1">
              <span className="text-xs uppercase tracking-wide text-neutral-500">Cluster</span>
              <select className="w-full rounded-md border px-2 py-1.5" value={cluster} onChange={(e) => navigate(`/c/${e.target.value}/ns`)}>
                {clusters.data!.map((c) => (
                  <option key={c}>{c}</option>
                ))}
              </select>
            </label>
          )}
          <p className="mb-2 text-xs uppercase tracking-wide text-neutral-500">Namespaces</p>
          {namespaces.error && <p className="text-red-700">{explain(namespaces.error)}</p>}
          <ul className="space-y-0.5">
            {(namespaces.data ?? []).map((ns) => (
              <li key={ns.name}>
                <NavLink
                  to={`/c/${cluster}/ns/${ns.name}`}
                  className={({ isActive }) => `block rounded px-2 py-1 ${isActive ? "bg-neutral-900 text-white" : "hover:bg-neutral-200"}`}
                >
                  {ns.name}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
        <main className="min-w-0 flex-1">
          {cluster && namespace ? <Apps cluster={cluster} namespace={namespace} /> : <p className="text-sm text-neutral-500">Choose a namespace.</p>}
        </main>
      </div>
    </Shell>
  );
}

function Apps({ cluster, namespace }: { cluster: string; namespace: string }) {
  const [creating, setCreating] = useState(false);
  const apps = useQuery({
    queryKey: ["apps", cluster, namespace],
    queryFn: () => api<Items<App>>(`${nsPath(cluster, namespace)}/apps`).then((r) => r.items),
  });
  return (
    <>
      <PrereqBanner cluster={cluster} namespace={namespace} />
      <div className="mb-4 flex items-center justify-between">
        <h1 className="text-lg font-semibold">Apps in {namespace}</h1>
        <button type="button" className="rounded-md bg-neutral-900 px-3 py-1.5 text-sm text-white" onClick={() => setCreating(true)}>
          New app
        </button>
      </div>
      {apps.error && (
        <p role="alert" className="text-sm text-red-700">
          {explain(apps.error)}
        </p>
      )}
      {apps.data && apps.data.length === 0 && <p className="text-sm text-neutral-500">No apps yet.</p>}
      <ul className="grid gap-3 sm:grid-cols-2">
        {(apps.data ?? []).map((a) => (
          <li key={a.id}>
            <Link to={`/c/${cluster}/ns/${namespace}/apps/${a.name}`} className="block rounded-md border bg-white p-4 hover:border-neutral-400">
              <span className="font-medium">{a.name}</span>
              <span className="mt-1 block text-xs text-neutral-500">created by {a.createdBy}</span>
            </Link>
          </li>
        ))}
      </ul>
      {creating && <NewAppDialog cluster={cluster} namespace={namespace} onClose={() => setCreating(false)} />}
    </>
  );
}
