import { spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { appEnv } from "./exec.js";

/** Waits between restarts of a dev server that exited: doubling from firstMs up to maxMs. */
export interface RestartDelay {
  firstMs: number;
  maxMs: number;
}

/** A dev server that ran this long before exiting is restarted after firstMs again. */
const STABLE_MS = 60_000;

/**
 * The app's dev server (npm run dev), with its recent output for the log
 * stream. When it exits on its own (a crash), it is started again after a
 * delay, so a later fix to the code brings the preview back.
 */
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
    private readonly restartDelay: RestartDelay = { firstMs: 1000, maxMs: 30_000 },
  ) {
    this.delay = restartDelay.firstMs;
  }

  private delay: number;
  private pending: NodeJS.Timeout | undefined;

  get pid(): number | undefined {
    return this.child?.pid;
  }

  private push(line: string): void {
    this.lines.push(line);
    if (this.lines.length > this.maxLines) this.lines.splice(0, this.lines.length - this.maxLines);
    for (const listener of this.listeners) listener(line);
  }

  start(): void {
    clearTimeout(this.pending);
    this.pending = undefined;
    if (this.stopped || this.child) return;
    const started = Date.now();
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
      // Not ended by kill() (which clears this.child first): it crashed.
      if (this.child !== child) return;
      this.child = undefined;
      if (this.stopped) return;
      if (Date.now() - started >= STABLE_MS) this.delay = this.restartDelay.firstMs;
      this.push(`[restarting the dev process in ${Math.round(this.delay / 1000)}s]`);
      this.pending = setTimeout(() => this.enqueue(async () => this.start()), this.delay);
      this.delay = Math.min(this.delay * 2, this.restartDelay.maxMs);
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
    clearTimeout(this.pending);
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
