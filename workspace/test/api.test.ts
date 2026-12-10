import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { create, WriteEntry } from "tar";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createAgent } from "../src/api.js";

const TOKEN = "ws-token";
const auth = { authorization: `Bearer ${TOKEN}` };
// Prints a start marker with its pid, then a tick every 50 ms.
const DEV = [process.execPath, "-e", "console.log('start ' + process.pid); let i = 0; setInterval(() => console.log('tick ' + i++), 50)"];

let projectDir: string;
let agent: ReturnType<typeof createAgent>;
let base: string;

async function tgz(entries: WriteEntry[]): Promise<Uint8Array> {
  return new Uint8Array(await new Response(create({ gzip: true, preservePaths: true }, entries)).arrayBuffer());
}

function file(path: string, body: string) {
  return new WriteEntry({ path, mode: 0o644 }, body);
}

async function until(check: () => boolean, ms = 5000) {
  const end = Date.now() + ms;
  while (!check()) {
    if (Date.now() > end) throw new Error("condition not met in time");
    await new Promise((r) => setTimeout(r, 20));
  }
}

function snapshot(dir: string): string[] {
  return readdirSync(dir, { recursive: true, encoding: "utf8" }).sort();
}

beforeEach(async () => {
  projectDir = mkdtempSync(join(tmpdir(), "rcs-ws-"));
  agent = createAgent({
    projectDir,
    token: TOKEN,
    commands: {
      typecheck: [process.execPath, "-e", "console.log('checking'); console.error('oops'); process.exit(3)"],
      test: [process.execPath, "-e", "process.stdout.write('x'.repeat(100000))"],
    },
    devCommand: DEV,
  });
  await new Promise<void>((r) => agent.server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${(agent.server.address() as AddressInfo).port}`;
});

afterEach(async () => {
  await agent.close();
  rmSync(projectDir, { recursive: true, force: true });
});

describe("workspace agent", () => {
  it("GET /_ws/info reports the preview identity", async () => {
    await agent.close();
    agent = createAgent({ projectDir, token: TOKEN, commands: {}, devCommand: DEV, identity: { user: "bob", groups: ["team-a", "team-b"] } });
    await new Promise<void>((r) => agent.server.listen(0, "127.0.0.1", r));
    base = `http://127.0.0.1:${(agent.server.address() as AddressInfo).port}`;
    expect((await fetch(`${base}/_ws/info`)).status).toBe(401);
    const res = await fetch(`${base}/_ws/info`, { headers: auth });
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ previewUser: "bob", previewGroups: ["team-a", "team-b"] });
  });

  it("401 without token", async () => {
    expect((await fetch(`${base}/_ws/files`)).status).toBe(401);
    expect((await fetch(`${base}/_ws/files`, { headers: { authorization: "Bearer nope" } })).status).toBe(401);
  });

  it("tree upload replaces files, keeps node_modules, restarts dev", async () => {
    writeFileSync(join(projectDir, "old.txt"), "old");
    mkdirSync(join(projectDir, "node_modules", "pkg"), { recursive: true });
    writeFileSync(join(projectDir, "node_modules", "pkg", "index.js"), "kept");
    await until(() => agent.dev.pid !== undefined);
    const before = agent.dev.pid;

    const body = await tgz([file("package.json", "{}"), new WriteEntry({ path: "src/", type: "Directory", mode: 0o755 }), file("src/a.ts", "export {}")]);
    const res = await fetch(`${base}/_ws/tree`, { method: "PUT", headers: auth, body });
    expect(res.status).toBe(204);

    expect(existsSync(join(projectDir, "old.txt"))).toBe(false);
    expect(readFileSync(join(projectDir, "src", "a.ts"), "utf8")).toBe("export {}");
    expect(readFileSync(join(projectDir, "node_modules", "pkg", "index.js"), "utf8")).toBe("kept");
    await until(() => agent.dev.pid !== undefined && agent.dev.pid !== before);
  });

  it("accepts the ./-prefixed archives that tar -C dir . writes", async () => {
    const body = await tgz([
      new WriteEntry({ path: "./", type: "Directory", mode: 0o755 }),
      file("./package.json", "{}"),
      new WriteEntry({ path: "./src/", type: "Directory", mode: 0o755 }),
      file("./src/a.ts", "export {}"),
    ]);
    expect((await fetch(`${base}/_ws/tree`, { method: "PUT", headers: auth, body })).status).toBe(204);
    expect(readFileSync(join(projectDir, "src", "a.ts"), "utf8")).toBe("export {}");
  });

  it.each([
    ["../evil", [file("ok.txt", "ok"), file("../evil", "x")]],
    ["/abs", [file("ok.txt", "ok"), file("/abs", "x")]],
    ["a/../../evil", [file("a/../../evil", "x")]],
    ["a symlink", [file("ok.txt", "ok"), new WriteEntry({ path: "ln", type: "SymbolicLink", linkpath: "/etc/passwd", mode: 0o777 })]],
    ["a hard link", [file("ok.txt", "ok"), new WriteEntry({ path: "hl", type: "Link", linkpath: "ok.txt", mode: 0o644 })]],
  ])("tree upload with %s → 400 and projectDir unchanged", async (_what, entries) => {
    writeFileSync(join(projectDir, "keep.txt"), "keep");
    const before = snapshot(projectDir);
    const res = await fetch(`${base}/_ws/tree`, { method: "PUT", headers: auth, body: await tgz(entries as WriteEntry[]) });
    expect(res.status).toBe(400);
    expect(snapshot(projectDir)).toEqual(before);
    expect(existsSync(join(projectDir, "..", "evil"))).toBe(false);
  });

  it("tree upload that is not a tar.gz → 400", async () => {
    expect((await fetch(`${base}/_ws/tree`, { method: "PUT", headers: auth, body: "not a tarball" })).status).toBe(400);
  });

  it("file PUT/GET/DELETE round-trip; PUT ../x → 400", async () => {
    expect((await fetch(`${base}/_ws/files/src/deep/b.ts`, { method: "PUT", headers: auth, body: "const b = 1;" })).status).toBe(204);
    const got = await fetch(`${base}/_ws/files/src/deep/b.ts`, { headers: auth });
    expect(await got.text()).toBe("const b = 1;");

    mkdirSync(join(projectDir, "node_modules", "x"), { recursive: true });
    writeFileSync(join(projectDir, "node_modules", "x", "i.js"), "");
    mkdirSync(join(projectDir, "dist"), { recursive: true });
    writeFileSync(join(projectDir, "dist", "server.js"), "");
    mkdirSync(join(projectDir, "functions", "f", "dist"), { recursive: true });
    writeFileSync(join(projectDir, "functions", "f", "dist", "index.js"), "");
    const list = (await (await fetch(`${base}/_ws/files`, { headers: auth })).json()) as { files: string[] };
    expect(list.files.sort()).toEqual(["functions/f/dist/index.js", "src/deep/b.ts"]);

    expect((await fetch(`${base}/_ws/files/src/deep/b.ts`, { method: "DELETE", headers: auth })).status).toBe(204);
    expect((await fetch(`${base}/_ws/files/src/deep/b.ts`, { headers: auth })).status).toBe(404);
    expect((await fetch(`${base}/_ws/files/src/deep/b.ts`, { method: "DELETE", headers: auth })).status).toBe(404);

    expect((await fetch(`${base}/_ws/files/..%2Fx`, { method: "PUT", headers: auth, body: "x" })).status).toBe(400);
    expect((await fetch(`${base}/_ws/files/a%2F..%2F..%2Fx`, { method: "PUT", headers: auth, body: "x" })).status).toBe(400);
    expect(existsSync(join(projectDir, "..", "x"))).toBe(false);
  });

  it("refuses a file path that leaves the project through an existing symlink", async () => {
    const outside = mkdtempSync(join(tmpdir(), "rcs-outside-"));
    mkdirSync(join(projectDir, "node_modules"), { recursive: true });
    symlinkSync(outside, join(projectDir, "node_modules", "linked"));
    const res = await fetch(`${base}/_ws/files/node_modules/linked/pwned.txt`, { method: "PUT", headers: auth, body: "x" });
    expect(res.status).toBe(400);
    expect(existsSync(join(outside, "pwned.txt"))).toBe(false);
    rmSync(outside, { recursive: true, force: true });
  });

  it("refuses a write through a dangling symlink that points outside the project", async () => {
    const outside = mkdtempSync(join(tmpdir(), "rcs-outside-"));
    symlinkSync(join(outside, "pwned.txt"), join(projectDir, "link"));
    const res = await fetch(`${base}/_ws/files/link`, { method: "PUT", headers: auth, body: "x" });
    expect(res.status).toBe(400);
    expect(existsSync(join(outside, "pwned.txt"))).toBe(false);
    rmSync(outside, { recursive: true, force: true });
  });

  it("concurrent tree uploads leave exactly one complete tree", async () => {
    const one = await tgz([file("one.txt", "1"), file("src/one.ts", "1")]);
    const two = await tgz([file("two.txt", "2"), file("src/two.ts", "2")]);
    const results = await Promise.all([one, two, one, two].map((body) => fetch(`${base}/_ws/tree`, { method: "PUT", headers: auth, body })));
    expect(results.map((r) => r.status)).toEqual([204, 204, 204, 204]);
    const files = snapshot(projectDir).filter((f) => !f.startsWith("node_modules"));
    expect([["one.txt", "src", "src/one.ts"], ["src", "src/two.ts", "two.txt"]]).toContainEqual(files);
  });

  it("overlapping restarts leave exactly one live dev process", async () => {
    await until(() => agent.dev.pid !== undefined);
    const results = await Promise.all([1, 2, 3].map(() => fetch(`${base}/_ws/restart`, { method: "POST", headers: auth })));
    expect(results.map((r) => r.status)).toEqual([204, 204, 204]);
    await new Promise((r) => setTimeout(r, 300));
    const started = agent.dev.lines.flatMap((l) => /^start (\d+)$/.exec(l)?.[1] ?? []).map(Number);
    const alive = started.filter((pid) => {
      try {
        process.kill(pid, 0);
        return true;
      } catch {
        return false;
      }
    });
    expect(alive).toEqual([agent.dev.pid]);
  });

  it("exec unknown command → 400; exec typecheck returns exitCode and output", async () => {
    const unknown = await fetch(`${base}/_ws/exec`, { method: "POST", headers: auth, body: JSON.stringify({ command: "rm" }) });
    expect(unknown.status).toBe(400);
    const res = await fetch(`${base}/_ws/exec`, { method: "POST", headers: auth, body: JSON.stringify({ command: "typecheck" }) });
    const out = (await res.json()) as { exitCode: number; output: string };
    expect(out.exitCode).toBe(3);
    expect(out.output).toContain("checking");
    expect(out.output).toContain("oops");
  });

  it("exec keeps only the last 64 KiB of output", async () => {
    const res = await fetch(`${base}/_ws/exec`, { method: "POST", headers: auth, body: JSON.stringify({ command: "test" }) });
    const out = (await res.json()) as { exitCode: number; output: string };
    expect(out.exitCode).toBe(0);
    expect(out.output.length).toBe(64 * 1024);
  });

  it("logs SSE replays recent lines", async () => {
    await until(() => agent.dev.lines.length >= 3);
    const ctrl = new AbortController();
    const res = await fetch(`${base}/_ws/logs`, { headers: auth, signal: ctrl.signal });
    expect(res.headers.get("content-type")).toMatch(/text\/event-stream/);
    const reader = res.body!.getReader();
    let text = "";
    while (!/data: start \d+/.test(text) || !/data: tick \d+/.test(text)) {
      const { value, done } = await reader.read();
      if (done) break;
      text += new TextDecoder().decode(value);
    }
    ctrl.abort();
    expect(text).toMatch(/data: start \d+\n\n/);
    expect(text).toMatch(/data: tick \d+\n\n/);
  });

  it("restart restarts the dev process", async () => {
    await until(() => agent.dev.pid !== undefined);
    const before = agent.dev.pid;
    expect((await fetch(`${base}/_ws/restart`, { method: "POST", headers: auth })).status).toBe(204);
    await until(() => agent.dev.pid !== undefined && agent.dev.pid !== before);
  });
});
