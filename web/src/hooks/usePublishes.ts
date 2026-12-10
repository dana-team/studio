// An app's publishes. Each one still building or deploying is polled every
// 5 s (GET of one publish also advances its phase on the server); polling
// stops once it is live, failed or superseded.
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";
import { api } from "../api/client";
import { appPath, type Items, type Publish } from "../api/types";

export const POLL_MS = 5000;
const ACTIVE = new Set(["building", "deploying"]);

export function isActive(p: Pick<Publish, "phase">): boolean {
  return ACTIVE.has(p.phase);
}

export function publishesKey(cluster: string, ns: string, app: string) {
  return ["publishes", cluster, ns, app] as const;
}

export function usePublishes(cluster: string, ns: string, app: string, enabled = true) {
  const base = appPath(cluster, ns, app);
  const queryClient = useQueryClient();
  const list = useQuery({
    queryKey: publishesKey(cluster, ns, app),
    enabled,
    queryFn: () => api<Items<Publish>>(`${base}/publishes`).then((r) => r.items),
  });
  const active = (list.data ?? []).filter(isActive);
  const polled = useQueries({
    queries: active.map((p) => ({
      queryKey: [...publishesKey(cluster, ns, app), p.id],
      queryFn: () => api<Publish>(`${base}/publishes/${encodeURIComponent(p.id)}`),
      refetchInterval: (q: { state: { data?: Publish } }) => (!q.state.data || isActive(q.state.data) ? POLL_MS : false),
      refetchIntervalInBackground: true,
    })),
  });
  const latest = new Map<string, Publish>();
  for (const q of polled) if (q.data) latest.set(q.data.id, q.data);
  const publishes = (list.data ?? []).map((p) => latest.get(p.id) ?? p);

  const refresh = useCallback(() => queryClient.invalidateQueries({ queryKey: publishesKey(cluster, ns, app), exact: true }), [queryClient, cluster, ns, app]);

  return { publishes, isLoading: list.isLoading, error: list.error, refresh };
}
