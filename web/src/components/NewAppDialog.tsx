import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import { nsPath, type App } from "../api/types";
import { explain } from "../lib/messages";

interface Created {
  app: App;
  warnings: string[];
}

export function NewAppDialog({ cluster, namespace, onClose }: { cluster: string; namespace: string; onClose(): void }) {
  const queryClient = useQueryClient();
  const [name, setName] = useState("");
  const create = useMutation({
    mutationFn: (n: string) => api<Created>(`${nsPath(cluster, namespace)}/apps`, { method: "POST", json: { name: n } }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["apps", cluster, namespace] }),
  });

  function submit(e: FormEvent) {
    e.preventDefault();
    create.mutate(name.trim());
  }

  const created = create.data;
  return (
    <div className="fixed inset-0 flex items-center justify-center bg-black/30 p-6">
      <div role="dialog" aria-modal="true" aria-labelledby="new-app-title" className="w-full max-w-md rounded-lg bg-white p-6 shadow-lg">
        <h2 id="new-app-title" className="text-base font-semibold">
          New app in {namespace}
        </h2>
        {created ? (
          <div className="mt-4 space-y-3 text-sm">
            <p>
              Created <Link className="font-medium underline" to={`/c/${cluster}/ns/${namespace}/apps/${created.app.name}`}>{created.app.name}</Link>.
            </p>
            {created.warnings.length > 0 && (
              <ul className="list-disc space-y-1 rounded-md bg-amber-50 p-3 pl-7 text-amber-900">
                {created.warnings.map((w) => (
                  <li key={w}>{w}</li>
                ))}
              </ul>
            )}
            <div className="flex justify-end">
              <button type="button" className="rounded-md border px-3 py-1.5" onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        ) : (
          <form onSubmit={submit} className="mt-4 space-y-3 text-sm">
            <label className="block space-y-1">
              <span>Name</span>
              <input
                className="w-full rounded-md border border-neutral-300 px-3 py-2"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="tickets"
                autoFocus
                required
              />
            </label>
            {create.error && (
              <p role="alert" className="text-red-700">
                {explain(create.error)}
              </p>
            )}
            <div className="flex justify-end gap-2">
              <button type="button" className="rounded-md border px-3 py-1.5" onClick={onClose}>
                Cancel
              </button>
              <button type="submit" disabled={create.isPending} className="rounded-md bg-neutral-900 px-3 py-1.5 text-white disabled:opacity-50">
                Create
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
