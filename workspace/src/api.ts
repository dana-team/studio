// The workspace agent's HTTP API under /_ws. Studio's core is its only client.
import { timingSafeEqual } from "node:crypto";
import { mkdirSync, realpathSync } from "node:fs";
import { mkdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import { dirname } from "node:path";
import { runCommand } from "./exec.js";
import { InvalidInputError, listFiles, replaceTree, resolveInside } from "./files.js";
import { DevProcess } from "./logs.js";
import { LOGIN_PATH, Preview, type PreviewOptions } from "./preview.js";

export interface AgentOptions {
  projectDir: string;
  /** WORKSPACE_TOKEN: every /_ws request must carry it as a bearer token. */
  token: string;
  /** The commands POST /_ws/exec may run, by name. */
  commands: Record<string, string[]>;
  devCommand: string[];
  preview?: PreviewOptions;
  /**
   * Who the preview runs as (RCS_PREVIEW_USER and RCS_PREVIEW_GROUPS, which
   * the app's dev server inherits). GET /_ws/info reports it, so studio can
   * tell when a workspace updated for a new owner is serving. Default: the env.
   */
  identity?: { user: string; groups: string[] };
}

export interface Agent {
  server: Server;
  dev: DevProcess;
  preview: Preview;
  close(): Promise<void>;
}

const MAX_TREE_BYTES = 100 * 1024 * 1024;
const MAX_FILE_BYTES = 10 * 1024 * 1024;
const MAX_JSON_BYTES = 64 * 1024;

class TooLargeError extends Error {}

async function readBody(req: IncomingMessage, limit: number): Promise<Buffer> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req as AsyncIterable<Buffer>) {
    size += chunk.length;
    if (size > limit) throw new TooLargeError(`body is over ${limit} bytes`);
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

function send(res: ServerResponse, status: number, body?: unknown): void {
  if (body === undefined) {
    res.writeHead(status).end();
    return;
  }
  res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(body));
}

function authorized(req: IncomingMessage, token: string): boolean {
  const header = req.headers.authorization ?? "";
  const given = Buffer.from(header.startsWith("Bearer ") ? header.slice(7) : "");
  const want = Buffer.from(token);
  return given.length === want.length && timingSafeEqual(given, want);
}

/** Runs tasks one at a time, in call order. */
function serial(): <T>(task: () => Promise<T>) => Promise<T> {
  let tail: Promise<unknown> = Promise.resolve();
  return (task) => {
    const run = tail.then(task, task);
    tail = run.catch(() => {});
    return run;
  };
}

function isAgentPath(path: string): boolean {
  return path === "/_ws" || path.startsWith("/_ws/");
}

export function createAgent(opts: AgentOptions): Agent {
  if (!opts.token) throw new Error("workspace agent: WORKSPACE_TOKEN must be set");
  mkdirSync(opts.projectDir, { recursive: true });
  const root = realpathSync(opts.projectDir);
  const identity = opts.identity ?? {
    user: process.env.RCS_PREVIEW_USER ?? "",
    groups: (process.env.RCS_PREVIEW_GROUPS ?? "").split(",").filter(Boolean),
  };
  const dev = new DevProcess(opts.devCommand, root);
  dev.start();
  const preview = new Preview(opts.preview);
  // Tree uploads, restarts and file writes change the project one at a time.
  const exclusive = serial();

  async function files(req: IncomingMessage, res: ServerResponse, rel: string): Promise<void> {
    const abs = resolveInside(root, decodeURIComponent(rel));
    switch (req.method) {
      case "GET": {
        const info = await stat(abs).catch(() => undefined);
        if (!info?.isFile()) return send(res, 404, { error: "not found" });
        res.writeHead(200, { "content-type": "application/octet-stream" }).end(await readFile(abs));
        return;
      }
      case "PUT": {
        const body = await readBody(req, MAX_FILE_BYTES);
        await exclusive(async () => {
          await mkdir(dirname(abs), { recursive: true });
          await writeFile(abs, body);
        });
        return send(res, 204);
      }
      case "DELETE": {
        const deleted = await exclusive(async () => {
          const info = await stat(abs).catch(() => undefined);
          if (!info?.isFile()) return false;
          await rm(abs);
          return true;
        });
        return deleted ? send(res, 204) : send(res, 404, { error: "not found" });
      }
      default:
        return send(res, 405, { error: "method not allowed" });
    }
  }

  function logs(req: IncomingMessage, res: ServerResponse): void {
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", connection: "keep-alive" });
    const write = (line: string) => res.write(`data: ${line.replace(/\r/g, "")}\n\n`);
    for (const line of dev.lines) write(line);
    const unsubscribe = dev.subscribe(write);
    req.on("close", unsubscribe);
  }

  async function route(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const path = new URL(req.url ?? "/", "http://workspace").pathname;
    if (path === LOGIN_PATH) return preview.login(req, res);
    // Everything outside /_ws belongs to the app; /_ws is never proxied.
    if (!isAgentPath(path)) return preview.web(req, res);
    if (!authorized(req, opts.token)) return send(res, 401, { error: "unauthorized" });

    if (path.startsWith("/_ws/files/")) return files(req, res, path.slice("/_ws/files/".length));
    const key = `${req.method} ${path}`;
    switch (key) {
      case "PUT /_ws/tree": {
        const archive = await readBody(req, MAX_TREE_BYTES);
        await exclusive(async () => {
          await replaceTree(root, archive);
          await dev.restart();
        });
        return send(res, 204);
      }
      case "GET /_ws/files":
        return send(res, 200, { files: await listFiles(root) });
      case "GET /_ws/info":
        return send(res, 200, { previewUser: identity.user, previewGroups: identity.groups });
      case "POST /_ws/exec": {
        let command: unknown;
        try {
          command = (JSON.parse((await readBody(req, MAX_JSON_BYTES)).toString("utf8")) as { command?: unknown }).command;
        } catch {
          throw new InvalidInputError("body: expected JSON");
        }
        const argv = typeof command === "string" && Object.hasOwn(opts.commands, command) ? opts.commands[command] : undefined;
        if (!argv) throw new InvalidInputError(`command must be one of: ${Object.keys(opts.commands).join(", ")}`);
        return send(res, 200, await runCommand(argv, root));
      }
      case "GET /_ws/logs":
        return logs(req, res);
      case "POST /_ws/preview-link":
        return send(res, 200, preview.createLink());
      case "POST /_ws/restart":
        await exclusive(() => dev.restart());
        return send(res, 204);
      default:
        return send(res, 404, { error: "not found" });
    }
  }

  const server = createServer((req, res) => {
    route(req, res).catch((err: unknown) => {
      if (res.headersSent) return res.destroy();
      if (err instanceof InvalidInputError) return send(res, 400, { error: err.message });
      if (err instanceof TooLargeError) return send(res, 413, { error: err.message });
      if (err instanceof URIError) return send(res, 400, { error: "malformed path" });
      console.error("workspace agent:", err);
      send(res, 500, { error: "internal error" });
    });
  });

  server.on("upgrade", (req, socket, head) => {
    const path = new URL(req.url ?? "/", "http://workspace").pathname;
    if (isAgentPath(path)) return socket.destroy();
    preview.upgrade(req, socket, head);
  });

  return {
    server,
    dev,
    preview,
    async close() {
      preview.close();
      await dev.stop();
      server.closeAllConnections();
      await new Promise<void>((r) => server.close(() => r()));
    },
  };
}
