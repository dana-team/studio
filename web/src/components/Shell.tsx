import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { clearToken } from "../api/auth";
import { api } from "../api/client";

export function Shell({ children }: { children: ReactNode }) {
  const me = useQuery({ queryKey: ["me"], queryFn: () => api<{ username: string }>("/api/v1/me"), staleTime: Infinity });
  return (
    <div className="min-h-screen bg-neutral-50 text-neutral-900">
      <header className="flex items-center justify-between border-b bg-white px-6 py-3 text-sm">
        <Link to="/" className="font-semibold">
          Studio
        </Link>
        {me.data && (
          <span className="flex items-center gap-3 text-neutral-600">
            {me.data.username}
            <button
              type="button"
              className="underline"
              onClick={() => {
                clearToken();
                window.location.assign("/login");
              }}
            >
              Log out
            </button>
          </span>
        )}
      </header>
      {children}
    </div>
  );
}
