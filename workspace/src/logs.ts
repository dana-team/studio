import { spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { appEnv } from "./exec.js";

/** The app's dev server (npm run dev), with its recent output for the log stream. */
export class DevProcess {
  readonly lines: string[] = [];
  private child: ChildProcess | undefined;
  private readonly listeners = new Set<(line: string) => void>();
  /** Restarts and stop run one at a time, in order. */
  private queue: Promise<void> = Promise.resolve();
  private stopped = false;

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
    if (this.stopped || this.child) return;
    const [cmd, ...args] = this.argv;
    // Its own process group, so stop() also ends the servers npm starts.
    const child = spawn(cmd!, args, { cwd: this.cwd, env: appEnv(), detached: true, stdio: ["ignore", "pipe", "pipe"] });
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

  private enqueue(step: () => Promise<void>): Promise<void> {
    const next = this.queue.then(step, step);
    this.queue = next.catch(() => {});
    return next;
  }

  /**
   * Ends the dev process and every process in its group: SIGTERM, SIGKILL
   * after 5 s, and a final SIGKILL to the group for members (servers npm
   * started) that outlive the leader.
   */
  private async kill(): Promise<void> {
    const child = this.child;
    this.child = undefined;
    if (!child?.pid) return;
    const signal = (sig: NodeJS.Signals) => {
      try {
        process.kill(-child.pid!, sig);
      } catch {
        // the group is gone
      }
    };
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, "exit");
      signal("SIGTERM");
      const timer = setTimeout(() => signal("SIGKILL"), 5000);
      await exited;
      clearTimeout(timer);
    }
    signal("SIGKILL");
  }

  /** Stops the dev process for good: later starts and queued restarts do nothing. */
  stop(): Promise<void> {
    this.stopped = true;
    return this.enqueue(() => this.kill());
  }

  /** Stops the dev process and starts it again. Overlapping calls run in turn. */
  restart(): Promise<void> {
    return this.enqueue(async () => {
      await this.kill();
      this.start();
    });
  }

  /** Calls listener with every new line until the returned function is called. */
  subscribe(listener: (line: string) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }
}
