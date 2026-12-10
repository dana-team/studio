import { useQuery } from "@tanstack/react-query";
import { api, apiText } from "../api/client";
import type { Items } from "../api/types";
import type { SessionView } from "../session/reducer";
import { explain } from "../lib/messages";

export function filePath(sessionId: string, path: string): string {
  return `/api/v1/sessions/${encodeURIComponent(sessionId)}/files/${path.split("/").map(encodeURIComponent).join("/")}`;
}

interface Props {
  sessionId: string;
  files: SessionView["files"];
  selected?: string;
  onSelect(path: string): void;
}

export function FilesPane({ sessionId, files, selected, onSelect }: Props) {
  const tree = useQuery({
    queryKey: ["files", sessionId],
    queryFn: () => api<Items<string>>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/files`).then((r) => r.items),
  });
  const paths = [...new Set([...(tree.data ?? []), ...Object.keys(files).filter((p) => files[p]?.streaming !== undefined)])].sort();
  const current = selected ? files[selected] : undefined;
  const streaming = current?.streaming !== undefined && !current.written;
  const content = useQuery({
    queryKey: ["file", sessionId, selected],
    enabled: !!selected && !streaming,
    queryFn: () => apiText(filePath(sessionId, selected!)),
  });

  return (
    <section className="grid min-h-0 grid-cols-[minmax(10rem,14rem)_1fr] border-r" aria-label="Files">
      <ul className="min-h-0 overflow-y-auto border-r py-2 font-mono text-xs">
        {tree.error && <li className="px-3 text-red-700">{explain(tree.error)}</li>}
        {paths.map((p) => {
          const depth = p.split("/").length - 1;
          const live = files[p]?.streaming !== undefined && !files[p]?.written;
          return (
            <li key={p}>
              <button
                type="button"
                onClick={() => onSelect(p)}
                style={{ paddingLeft: `${0.75 + depth * 0.75}rem` }}
                className={`block w-full truncate py-0.5 pr-2 text-left ${p === selected ? "bg-neutral-900 text-white" : "hover:bg-neutral-100"}`}
                title={p}
              >
                {p.split("/").at(-1)}
                {live && " ●"}
              </button>
            </li>
          );
        })}
      </ul>
      <div className="min-h-0 overflow-auto">
        {selected ? (
          <>
            <p className="sticky top-0 border-b bg-white px-3 py-1.5 font-mono text-xs text-neutral-500">{selected}</p>
            {content.error && !streaming ? (
              <p className="p-3 text-sm text-red-700">{explain(content.error)}</p>
            ) : (
              <pre className="p-3 font-mono text-xs leading-5" aria-label="File content">
                {streaming ? current!.streaming : (content.data ?? "")}
                {streaming && <span className="animate-pulse">▌</span>}
              </pre>
            )}
          </>
        ) : (
          <p className="p-4 text-sm text-neutral-500">Choose a file.</p>
        )}
      </div>
    </section>
  );
}
