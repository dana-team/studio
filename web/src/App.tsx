import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { getToken, loginPath } from "./api/auth";
import { AppLoginPage } from "./pages/AppLoginPage";
import { LoginPage } from "./pages/LoginPage";

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } } });

function Home() {
  if (!getToken()) return <Navigate to={loginPath("/")} replace />;
  return <main className="p-8 text-sm text-neutral-600">Studio</main>;
}

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/app-login" element={<AppLoginPage />} />
          <Route path="*" element={<Home />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  );
}
