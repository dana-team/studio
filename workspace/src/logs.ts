import { spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";

/** The app's dev server (npm run dev), with its recent output for the log stream. */
export class DevProcess {
  readonly lines: string[] = [];
  private child: ChildProcess | undefined;
  private readonly listeners = new Set<(line: string) => void>();

  constructor(
    private readonly argv: string[],
    private readonly cwd: string,
    private readonly maxLines = 500,
  ) {}

  get pid(): number | undefined {
    return this.child?.pid;
  }

  private push(line: string): void {
    this.lines.push(line);
    if (this.lines.length > this.maxLines) this.lines.splice(0, this.lines.length - this.maxLines);
    for (const listener of this.listeners) listener(line);
  }

  start(): void {
    const [cmd, ...args] = this.argv;
    // Its own process group, so stop() also ends the servers npm starts.
    const child = spawn(cmd!, args, { cwd: this.cwd, env: process.env, detached: true, stdio: ["ignore", "pipe", "pipe"] });
    this.child = child;
    for (const stream of [child.stdout!, child.stderr!]) {
      createInterface({ input: stream, crlfDelay: Infinity }).on("line", (line) => this.push(line));
    }
    child.on("error", (err) => this.push(`[dev process failed to start: ${err.message}]`));
    child.on("exit", (code, signal) => {
      this.push(`[dev process exited: ${code ?? signal}]`);
      if (this.child === child) this.child = undefined;
    });
  }

  async stop(): Promise<void> {
    const child = this.child;
    this.child = undefined;
    if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return;
    const exited = once(child, "exit");
    const kill = (signal: NodeJS.Signals) => {
      try {
        process.kill(-child.pid!, signal);
      } catch {
        // already gone
      }
    };
    kill("SIGTERM");
    const timer = setTimeout(() => kill("SIGKILL"), 5000);
    await exited;
    clearTimeout(timer);
  }

  async restart(): Promise<void> {
    await this.stop();
    this.start();
  }

  /** Calls listener with every new line until the returned function is called. */
  subscribe(listener: (line: string) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }
}
