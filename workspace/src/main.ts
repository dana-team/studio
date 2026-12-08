// Entry point of the workspace image: serves the agent on PORT (default 8080).
import { createAgent } from "./api.js";

const agent = createAgent({
  projectDir: process.env.PROJECT_DIR ?? "/workspace/app",
  token: process.env.WORKSPACE_TOKEN ?? "",
  commands: {
    typecheck: ["npm", "run", "typecheck"],
    test: ["npm", "test"],
    build: ["npm", "run", "build"],
    install: ["npm", "install", "--prefer-offline"],
  },
  devCommand: ["npm", "run", "dev"],
  // Set PREVIEW_COOKIE_SECURE=false only when the workspace is served over plain HTTP.
  preview: { secureCookie: process.env.PREVIEW_COOKIE_SECURE !== "false" },
});

const port = Number(process.env.PORT ?? 8080);
agent.server.listen(port, () => console.log(`workspace agent on :${port}`));

for (const signal of ["SIGTERM", "SIGINT"] as const) {
  process.on(signal, () => void agent.close().then(() => process.exit(0)));
}
