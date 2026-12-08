import { spawn } from "node:child_process";

export interface ExecResult {
  /** The exit code; -1 when the process was killed (timeout or signal). */
  exitCode: number;
  /** The last maxBytes of combined stdout and stderr. */
  output: string;
  timedOut: boolean;
}

/** Runs argv in cwd without a shell, killing its process group after timeoutMs. */
export function runCommand(argv: string[], cwd: string, timeoutMs = 300_000, maxBytes = 64 * 1024): Promise<ExecResult> {
  return new Promise((resolvePromise) => {
    const [cmd, ...args] = argv;
    const child = spawn(cmd!, args, { cwd, env: process.env, detached: true, stdio: ["ignore", "pipe", "pipe"] });
    let chunks: Buffer[] = [];
    let size = 0;
    const collect = (chunk: Buffer) => {
      chunks.push(chunk);
      size += chunk.length;
      if (size > maxBytes * 2) {
        const all = Buffer.concat(chunks).subarray(-maxBytes);
        chunks = [all];
        size = all.length;
      }
    };
    child.stdout.on("data", collect);
    child.stderr.on("data", collect);
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      try {
        process.kill(-child.pid!, "SIGKILL");
      } catch {
        // already gone
      }
    }, timeoutMs);
    const finish = (exitCode: number, extra = "") => {
      clearTimeout(timer);
      const output = (Buffer.concat(chunks).toString("utf8") + extra).slice(-maxBytes);
      resolvePromise({ exitCode, output, timedOut });
    };
    child.on("error", (err) => finish(-1, `\n${err.message}\n`));
    child.on("close", (code) => finish(code ?? -1, timedOut ? `\n[timed out after ${timeoutMs / 1000}s]\n` : ""));
  });
}
