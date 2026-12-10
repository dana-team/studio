// Every call from the web app to its own /api goes through api(). When the
// login session has expired the server answers 401; reloading the page then
// takes the browser through the login page and back. The reload happens at
// most once in 10 seconds, so a 401 that a login cannot fix never loops.
const RELOADED_AT = "rcs.reloadedAt";
const RELOAD_WINDOW_MS = 10_000;

export async function api(path: string, init?: RequestInit): Promise<Response> {
  const headers = new Headers(init?.headers);
  if (!headers.has("content-type")) headers.set("content-type", "application/json");
  const res = await fetch(path, { ...init, headers });
  if (res.status === 401) reloadOnce();
  return res;
}

function reloadOnce(): void {
  const last = Number(sessionStorage.getItem(RELOADED_AT) ?? 0);
  if (Date.now() - last < RELOAD_WINDOW_MS) return;
  sessionStorage.setItem(RELOADED_AT, String(Date.now()));
  location.reload();
}
