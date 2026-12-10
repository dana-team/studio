import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { defineConfig } from "vitest/config";
import { createMock } from "./mock-server/handler.ts";

// In development studio runs on :8080; the UI is served by Vite and proxies
// the API and the JWKS to it, so both still share one origin. With
// STUDIO_MOCK=1 (npm run dev:mock) Vite answers them itself from the
// in-memory mock backend (mock-server/), and no studio needs to run.
const studio = process.env.STUDIO_URL ?? "http://localhost:8080";
const useMock = process.env.STUDIO_MOCK === "1";

function mockBackend(): Plugin {
  return {
    name: "studio-mock-backend",
    configureServer(server) {
      const mock = createMock({ log: (line) => server.config.logger.info(`[mock] ${line}`) });
      server.httpServer?.once("close", () => mock.close());
      server.middlewares.use((req, res, next) => {
        const path = req.url ?? "";
        if (path.startsWith("/api/") || path.startsWith("/.well-known/") || path.startsWith("/__mock/")) mock.handle(req, res);
        else next();
      });
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), ...(useMock ? [mockBackend()] : [])],
  server: {
    port: 5173,
    proxy: useMock ? undefined : { "/api": studio, "/.well-known": studio },
  },
  build: { outDir: "dist", emptyOutDir: true },
  test: {
    environment: "happy-dom",
    include: ["test/**/*.test.{ts,tsx}"],
  },
});
