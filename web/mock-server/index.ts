// A stateful in-memory stand-in for studio's API (and the capp-backend calls
// studio passes through), so UI work needs no Go server, capp-backend,
// GitLab, cluster or model. State is lost on restart.
//
//   npm run mock -w web        # the mock alone, on :8080
//   npm run dev:mock -w web    # the mock plus Vite (which proxies to it)
//
// Environment: MOCK_PORT (8080), MOCK_AUTH_MODE (openshift; "static" hides
// the password form), MOCK_AGENT_DELAY_MS (120).
// Log in with any username and password ("wrong" is refused), or paste the
// token "dev-token". See mock-server/README.md for the seeded data.
import { createServer } from "node:http";
import { createMock } from "./handler.ts";

const port = Number(process.env.MOCK_PORT ?? 8080);
const mock = createMock({
  mode: process.env.MOCK_AUTH_MODE ?? "openshift",
  agentDelayMs: Number(process.env.MOCK_AGENT_DELAY_MS ?? 120),
  log: (line) => console.log(line),
});

const server = createServer((req, res) => mock.handle(req, res));
server.listen(port, () => console.log(`studio mock backend on http://localhost:${port}`));

for (const signal of ["SIGINT", "SIGTERM"] as const) {
  process.on(signal, () => {
    mock.close();
    server.closeAllConnections();
    server.close(() => process.exit(0));
  });
}
