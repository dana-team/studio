import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const api = "http://127.0.0.1:3001";

export default defineConfig({
  root: fileURLToPath(new URL(".", import.meta.url)),
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    // The studio preview reaches Vite through its own hostname.
    allowedHosts: true,
    proxy: { "/api": api, "/_fn": api, "/_rcs": api },
  },
  build: { outDir: "../dist/web", emptyOutDir: true },
});
