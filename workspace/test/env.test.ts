import { afterEach, describe, expect, it } from "vitest";
import { runCommand } from "../src/exec.js";
import { DevProcess } from "../src/logs.js";

// The app's code runs as the agent's children. WORKSPACE_TOKEN opens the
// agent's API (/_ws), which is reachable on the workspace's public URL, so
// the app's code must not see it; the rest of the environment (RCS_*) it needs.
const PRINT = [process.execPath, "-e", "console.log('token=' + (process.env.WORKSPACE_TOKEN ?? 'none') + ' app=' + process.env.RCS_APP_ID)"];

let dev: DevProcess | undefined;
const saved = { ...process.env };
afterEach(async () => {
  await dev?.stop();
  process.env = { ...saved };
});

describe("the app's environment", () => {
  it("allow-listed commands do not get WORKSPACE_TOKEN", async () => {
    process.env.WORKSPACE_TOKEN = "secret-token";
    process.env.RCS_APP_ID = "c1/ns1/shop";
    const r = await runCommand(PRINT, process.cwd());
    expect(r.output.trim()).toBe("token=none app=c1/ns1/shop");
  });

  it("the dev server does not get WORKSPACE_TOKEN", async () => {
    process.env.WORKSPACE_TOKEN = "secret-token";
    process.env.RCS_APP_ID = "c1/ns1/shop";
    dev = new DevProcess(PRINT, process.cwd());
    dev.start();
    const end = Date.now() + 5000;
    while (!dev.lines.some((l) => l.startsWith("token=")) && Date.now() < end) await new Promise((r) => setTimeout(r, 20));
    expect(dev.lines).toContain("token=none app=c1/ns1/shop");
  });
});
