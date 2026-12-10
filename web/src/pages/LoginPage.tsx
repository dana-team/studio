import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { PASTED_TOKEN_TTL_MS, safeNext, setToken } from "../api/auth";
import { ApiError, request } from "../api/client";

/** capp-backend modes whose login takes a username and password. */
const PASSWORD_MODES = new Set(["openshift", "ldap"]);

function message(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  return "Studio did not answer; try again.";
}

export function LoginPage() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const next = safeNext(params.get("next"));
  const [mode, setMode] = useState<string>();
  const [useToken, setUseToken] = useState(false);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [token, setPasted] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    request<{ mode: string }>("/api/v1/auth/mode").then(
      (r) => setMode(r.mode),
      () => setMode(""),
    );
  }, []);

  const passwordLogin = mode !== undefined && PASSWORD_MODES.has(mode) && !useToken;

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(undefined);
    setBusy(true);
    try {
      if (passwordLogin) {
        const r = await request<{ accessToken: string; expiresAt: string }>("/api/v1/auth/login", {
          method: "POST",
          json: { username, password },
        });
        setToken(r.accessToken, r.expiresAt);
      } else {
        const pasted = token.trim();
        await request("/api/v1/me", { headers: { authorization: `Bearer ${pasted}` } });
        setToken(pasted, new Date(Date.now() + PASTED_TOKEN_TTL_MS).toISOString());
      }
      navigate(next, { replace: true });
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 && !passwordLogin ? "That token was not accepted." : message(err));
    } finally {
      setBusy(false);
    }
  }

  if (mode === undefined) return <main className="p-8 text-sm text-neutral-500">Loading…</main>;

  const field = "w-full rounded-md border border-neutral-300 px-3 py-2 text-sm focus:border-neutral-900 focus:outline-none";
  return (
    <main className="flex min-h-screen items-center justify-center bg-neutral-50 p-6">
      <form onSubmit={submit} className="w-full max-w-sm space-y-4 rounded-lg border border-neutral-200 bg-white p-6 shadow-sm">
        <h1 className="text-lg font-semibold">Log in to Studio</h1>
        {passwordLogin ? (
          <>
            <label className="block space-y-1 text-sm">
              <span>Username</span>
              <input className={field} autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
            </label>
            <label className="block space-y-1 text-sm">
              <span>Password</span>
              <input className={field} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
            </label>
          </>
        ) : (
          <div className="space-y-1 text-sm">
            <label className="block space-y-1">
              <span>Token</span>
              <input className={field} type="password" autoComplete="off" value={token} onChange={(e) => setPasted(e.target.value)} required />
            </label>
            <p className="text-xs text-neutral-500">
              For example the output of <code>oc whoami -t</code>.
            </p>
          </div>
        )}
        {error && (
          <p role="alert" className="text-sm text-red-700">
            {error}
          </p>
        )}
        <button type="submit" disabled={busy} className="w-full rounded-md bg-neutral-900 px-3 py-2 text-sm font-medium text-white disabled:opacity-50">
          Log in
        </button>
        {PASSWORD_MODES.has(mode) && (
          <button type="button" className="w-full text-sm text-neutral-600 underline" onClick={() => setUseToken(!useToken)}>
            {useToken ? "Use a username and password" : "Use a token"}
          </button>
        )}
      </form>
    </main>
  );
}
