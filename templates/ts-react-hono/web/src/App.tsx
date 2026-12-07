import { useEffect, useState, type FormEvent } from "react";
import type { Note } from "../../shared/entities";

type Stored<T> = T & { id: string; createdAt: string; updatedAt: string };
interface User {
  username: string;
  groups: string[];
}

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { ...init, headers: { "content-type": "application/json", ...init?.headers } });
  if (!res.ok) throw new Error(`${init?.method ?? "GET"} ${path}: ${res.status}`);
  return (await res.json()) as T;
}

export function App() {
  const [user, setUser] = useState<User>();
  const [notes, setNotes] = useState<Stored<Note>[]>([]);
  const [title, setTitle] = useState("");
  const [error, setError] = useState<string>();

  useEffect(() => {
    api<User>("/api/me").then(setUser, (e: Error) => setError(e.message));
    api<Stored<Note>[]>("/api/notes").then(setNotes, (e: Error) => setError(e.message));
  }, []);

  async function add(e: FormEvent) {
    e.preventDefault();
    if (!title.trim()) return;
    const note = await api<Stored<Note>>("/api/notes", { method: "POST", body: JSON.stringify({ title }) });
    setNotes([note, ...notes]);
    setTitle("");
  }

  async function toggle(note: Stored<Note>) {
    const updated = await api<Stored<Note>>(`/api/notes/${note.id}`, { method: "PATCH", body: JSON.stringify({ done: !note.done }) });
    setNotes(notes.map((n) => (n.id === note.id ? updated : n)));
  }

  return (
    <main style={{ maxWidth: 560, margin: "48px auto", fontFamily: "system-ui, sans-serif" }}>
      <header style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline" }}>
        <h1>Notes</h1>
        {user && <span>Signed in as {user.username}</span>}
      </header>
      {error && <p role="alert">{error}</p>}
      <form onSubmit={add} style={{ display: "flex", gap: 8 }}>
        <input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="New note" style={{ flex: 1 }} />
        <button type="submit">Add</button>
      </form>
      <ul style={{ listStyle: "none", padding: 0 }}>
        {notes.map((note) => (
          <li key={note.id}>
            <label>
              <input type="checkbox" checked={!!note.done} onChange={() => toggle(note)} />{" "}
              <span style={{ textDecoration: note.done ? "line-through" : "none" }}>{note.title}</span>
            </label>
          </li>
        ))}
      </ul>
    </main>
  );
}
