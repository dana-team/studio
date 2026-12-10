import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { getToken, loginPath } from "./api/auth";
import { AppLoginPage } from "./pages/AppLoginPage";
import { AppPage } from "./pages/AppPage";
import { HomePage } from "./pages/HomePage";
import { LoginPage } from "./pages/LoginPage";
import { SessionPage } from "./pages/SessionPage";

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } } });

/** Pages that need a token send the user to log in first, and back after. */
function RequireLogin({ children }: { children: ReactNode }) {
  const loc = useLocation();
  if (!getToken()) return <Navigate to={loginPath(loc.pathname + loc.search)} replace />;
  return children;
}

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/app-login" element={<AppLoginPage />} />
          <Route path="/" element={<RequireLogin><HomePage /></RequireLogin>} />
          <Route path="/c/:cluster/ns/:namespace?" element={<RequireLogin><HomePage /></RequireLogin>} />
          <Route path="/c/:cluster/ns/:namespace/apps/:app" element={<RequireLogin><AppPage /></RequireLogin>} />
          <Route path="/sessions/:id" element={<RequireLogin><SessionPage /></RequireLogin>} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  );
}
