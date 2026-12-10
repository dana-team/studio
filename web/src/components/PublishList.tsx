import type { Publish } from "../api/types";

const phaseStyle: Record<string, string> = {
  building: "bg-sky-100 text-sky-800",
  deploying: "bg-sky-100 text-sky-800",
  live: "bg-emerald-100 text-emerald-800",
  failed: "bg-red-100 text-red-800",
  superseded: "bg-neutral-100 text-neutral-600",
};

export function PublishList({ publishes }: { publishes: Publish[] }) {
  if (publishes.length === 0) return <p className="text-sm text-neutral-500">Not published yet.</p>;
  return (
    <ul className="divide-y rounded-md border text-sm">
      {publishes.map((p) => (
        <li key={p.id} className="flex items-center gap-3 px-3 py-2">
          <span className={`rounded px-2 py-0.5 text-xs font-medium ${phaseStyle[p.phase] ?? ""}`}>{p.phase}</span>
          <code className="text-xs">{p.commitSha.slice(0, 7)}</code>
          <span className="flex-1 truncate text-neutral-600" title={p.message}>
            {p.kind === "sync" ? "sync of main" : "publish"} by {p.startedBy}
            {p.phase === "failed" && p.message ? `: ${p.message}` : ""}
          </span>
          <time className="text-xs text-neutral-500" dateTime={p.startedAt}>
            {new Date(p.startedAt).toLocaleString()}
          </time>
        </li>
      ))}
    </ul>
  );
}
