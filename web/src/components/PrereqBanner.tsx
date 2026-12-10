import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import { nsPath, type Items, type PrereqItem } from "../api/types";
import { explain } from "../lib/messages";

/** Shows what the namespace is missing for studio, with a Fix button when studio can fix it. */
export function PrereqBanner({ cluster, namespace }: { cluster: string; namespace: string }) {
  const queryClient = useQueryClient();
  const key = ["prerequisites", cluster, namespace];
  const check = useQuery({
    queryKey: key,
    queryFn: () => api<Items<PrereqItem>>(`${nsPath(cluster, namespace)}/prerequisites`).then((r) => r.items),
  });
  const fix = useMutation({
    mutationFn: () => api<Items<PrereqItem>>(`${nsPath(cluster, namespace)}/prerequisites/fix`, { method: "POST" }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: key }),
  });
  const missing = (check.data ?? []).filter((i) => i.status === "missing");
  if (missing.length === 0 && !fix.error) return null;

  return (
    <section className="mb-6 rounded-md border border-amber-300 bg-amber-50 p-4 text-sm">
      {missing.length > 0 && (
        <>
          <p className="font-medium text-amber-900">This namespace is not ready for publishing yet.</p>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-amber-900">
            {missing.map((i) => (
              <li key={i.id}>{i.message}</li>
            ))}
          </ul>
        </>
      )}
      {fix.error && (
        <p role="alert" className="mt-2 text-red-700">
          {explain(fix.error)}
        </p>
      )}
      {missing.some((i) => i.fixable) && (
        <button
          type="button"
          onClick={() => fix.mutate()}
          disabled={fix.isPending}
          className="mt-3 rounded-md bg-amber-900 px-3 py-1.5 text-white disabled:opacity-50"
        >
          Fix
        </button>
      )}
    </section>
  );
}
