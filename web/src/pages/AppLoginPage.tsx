// /app-login?app&return&state: the login broker page (spec D11). It gets a
// token for one app as the logged-in user and posts it to the app's callback
// in a form, so the token never appears in a URL.
import { useEffect, useRef, useState } from "react";
import { Navigate, useSearchParams } from "react-router-dom";
import { getToken, loginPath } from "../api/auth";
import { ApiError, api } from "../api/client";

interface AppLogin {
  action: string;
  fields: Record<string, string>;
}

export function AppLoginPage() {
  const [params] = useSearchParams();
  const [login, setLogin] = useState<AppLogin>();
  const [error, setError] = useState<string>();
  const form = useRef<HTMLFormElement>(null);
  const asked = useRef(false);
  const hasToken = getToken() !== null;

  useEffect(() => {
    if (!hasToken || asked.current) return;
    asked.current = true;
    api<AppLogin>("/api/v1/app-login", {
      method: "POST",
      json: { app: params.get("app") ?? "", state: params.get("state") ?? "", return: params.get("return") ?? "/" },
    }).then(setLogin, (e: unknown) => {
      if (e instanceof ApiError && e.status === 401) return;
      if (e instanceof ApiError && e.status === 403) setError("You are not allowed to use this app");
      else setError(e instanceof ApiError ? e.message : "Studio did not answer; try again.");
    });
  }, [hasToken, params]);

  useEffect(() => {
    if (login) form.current?.submit();
  }, [login]);

  if (!hasToken) return <Navigate to={loginPath(`/app-login?${params.toString()}`)} replace />;

  return (
    <main className="flex min-h-screen items-center justify-center bg-neutral-50 p-6 text-sm">
      {error ? (
        <p role="alert" className="text-red-700">
          {error}
        </p>
      ) : (
        <p className="text-neutral-500">Opening the app…</p>
      )}
      {login && (
        <form ref={form} method="POST" action={login.action} hidden>
          {Object.entries(login.fields).map(([name, value]) => (
            <input key={name} type="hidden" name={name} value={value} />
          ))}
        </form>
      )}
    </main>
  );
}
