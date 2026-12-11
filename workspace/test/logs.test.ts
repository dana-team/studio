import { afterEach, describe, expect, it } from "vitest";
import { DevProcess } from "../src/logs.js";

// The leader starts a grandchild in its group that ignores SIGTERM, like a
// server npm leaves behind, and prints the grandchild's pid.
const LEADER = `
const { spawn } = require("node:child_process");
const g = spawn(process.execPath, ["-e", "process.on('SIGTERM', () => {}); setInterval(() => {}, 1000)"], { stdio: "ignore" });
console.log("grandchild " + g.pid);
setInterval(() => {}, 1000);
`;

let dev: DevProcess | undefined;
afterEach(async () => dev?.stop());

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

async function until(check: () => boolean, ms = 5000) {
  const end = Date.now() + ms;
  while (!check()) {
    if (Date.now() > end) throw new Error("condition not met in time");
    await new Promise((r) => setTimeout(r, 20));
  }
}

describe("DevProcess", () => {
  it("restart also kills group members that ignore SIGTERM", async () => {
    dev = new DevProcess([process.execPath, "-e", LEADER], process.cwd());
    dev.start();
    await until(() => dev!.lines.some((l) => l.startsWith("grandchild ")));
    const grandchild = Number(dev.lines.find((l) => l.startsWith("grandchild "))!.split(" ")[1]);
    expect(alive(grandchild)).toBe(true);
    await dev.restart();
    await until(() => !alive(grandchild), 2000);
  });

  it("does not start again after stop, even with a restart queued", async () => {
    dev = new DevProcess([process.execPath, "-e", "setInterval(() => {}, 1000)"], process.cwd());
    dev.start();
    const restarting = dev.restart();
    await dev.stop();
    await restarting;
    expect(dev.pid).toBeUndefined();
  });
});

describe("DevProcess after a crash", () => {
  it("starts the dev server again by itself, until stopped", async () => {
    dev = new DevProcess([process.execPath, "-e", "console.log('up'); process.exit(1)"], process.cwd(), 500, { firstMs: 10, maxMs: 40 });
    dev.start();
    await until(() => dev!.lines.filter((l) => l === "up").length >= 3);
    await dev.stop();
    const n = dev.lines.filter((l) => l === "up").length;
    await new Promise((r) => setTimeout(r, 150));
    expect(dev.lines.filter((l) => l === "up").length).toBe(n);
  });

  it("does not restart a process that restart() or stop() ended", async () => {
    dev = new DevProcess([process.execPath, "-e", "console.log('up'); setInterval(() => {}, 1000)"], process.cwd(), 500, { firstMs: 10, maxMs: 40 });
    dev.start();
    await until(() => dev!.lines.includes("up"));
    await dev.restart();
    await until(() => dev!.lines.filter((l) => l === "up").length === 2);
    await new Promise((r) => setTimeout(r, 150));
    expect(dev.lines.filter((l) => l === "up").length).toBe(2);
  });
});
