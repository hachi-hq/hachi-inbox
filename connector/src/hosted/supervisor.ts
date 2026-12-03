// `j-inbox hosted run`'s core (when it supervises itself; hachi-supervise does the same in Go): keeps a tenant
// container's two processes up, hachi-bridged and the connector (`j-inbox run`). Whichever exits is started again after a backoff (1 s doubling to
// `maxBackoffMs`, back to 1 s after a run that lasted `healthyMs`). A child may also exit "on purpose"
// (`waitsOn`): the connector exits 0 when it should stay down (not provisioned yet, no bridged token,
// revoked); it then waits until one of its files changes (`hosted provision` wrote
// them) or `idleRetryMs` passes. When every child keeps failing (`giveUpAfter` quick failures in a row
// each), it stops them and exits 1: hostd's restart policy and its alerts take it from there.
// SIGTERM/SIGINT stop the children (SIGTERM, then SIGKILL after `stopGraceMs`).
import { statSync } from "node:fs";

export type ChildSpec = {
  name: string;
  cmd: string[];
  env?: Record<string, string | undefined>;
  /** An exit with code 0 means "nothing to do yet": wait for one of these files to change instead of counting a failure. */
  waitsOn?: string[];
};

export type ChildProcess = { pid: number; exited: Promise<number>; kill(signal?: NodeJS.Signals | number): void };
export type Spawn = (spec: ChildSpec) => ChildProcess;

export type SupervisorOptions = {
  children: ChildSpec[];
  spawn: Spawn;
  log: (line: string) => void;
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>;
  now?: () => number;
  minBackoffMs?: number;
  maxBackoffMs?: number;
  /** A run at least this long resets its child's backoff and failure count. */
  healthyMs?: number;
  /** Quick failures in a row, of every child, before giving up. */
  giveUpAfter?: number;
  /** How often a waiting child's files are looked at, and how long it waits at most. */
  watchEveryMs?: number;
  idleRetryMs?: number;
  stopGraceMs?: number;
  /** Fingerprint of a file (tests); default its size and mtime. */
  fileStamp?: (path: string) => string;
};

type Slot = { spec: ChildSpec; proc: ChildProcess | null; failures: number; backoff: number; starts: number };

const defaultStamp = (p: string) => {
  try {
    const s = statSync(p);
    return `${s.size}:${s.mtimeMs}`;
  } catch {
    return "missing";
  }
};

function abortableSleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal?.aborted) return resolve();
    const t = setTimeout(done, ms);
    function done() {
      clearTimeout(t);
      signal?.removeEventListener("abort", done);
      resolve();
    }
    signal?.addEventListener("abort", done, { once: true });
  });
}

export class Supervisor {
  private readonly slots: Slot[];
  private readonly ctl = new AbortController();
  private readonly sleep: (ms: number, signal?: AbortSignal) => Promise<void>;
  private readonly now: () => number;
  private readonly o: Required<Omit<SupervisorOptions, "sleep" | "now" | "fileStamp">> & { fileStamp: (p: string) => string };
  private gaveUp = false;

  constructor(opts: SupervisorOptions) {
    this.o = {
      minBackoffMs: 1000,
      maxBackoffMs: 30_000,
      healthyMs: 60_000,
      giveUpAfter: 5,
      watchEveryMs: 1000,
      idleRetryMs: 5 * 60_000,
      stopGraceMs: 10_000,
      fileStamp: defaultStamp,
      ...opts,
    } as Supervisor["o"];
    this.sleep = opts.sleep ?? abortableSleep;
    this.now = opts.now ?? Date.now;
    this.slots = opts.children.map((spec) => ({ spec, proc: null, failures: 0, backoff: this.o.minBackoffMs, starts: 0 }));
  }

  /** Children started so far, by name (tests and logs). */
  starts(name: string): number {
    return this.slots.find((s) => s.spec.name === name)?.starts ?? 0;
  }

  /** Runs until stop() (exit code `onStop`) or every child keeps failing (1). */
  async run(): Promise<number> {
    await Promise.all(this.slots.map((s) => this.keep(s)));
    return this.gaveUp ? 1 : 0;
  }

  /** Stop the children (SIGTERM, then SIGKILL after the grace) and end run(). */
  async stop(): Promise<void> {
    if (this.ctl.signal.aborted) return;
    this.ctl.abort();
    await Promise.all(
      this.slots.map(async (s) => {
        const p = s.proc;
        if (!p) return;
        try {
          p.kill("SIGTERM");
        } catch {}
        const timer = setTimeout(() => {
          try {
            p.kill("SIGKILL");
          } catch {}
        }, this.o.stopGraceMs);
        await p.exited.catch(() => {});
        clearTimeout(timer);
      }),
    );
  }

  private allFailing(): boolean {
    return this.slots.every((s) => s.failures >= this.o.giveUpAfter);
  }

  private async keep(s: Slot): Promise<void> {
    const signal = this.ctl.signal;
    while (!signal.aborted) {
      const stamps = (s.spec.waitsOn ?? []).map((f) => this.o.fileStamp(f));
      const startedAt = this.now();
      let code: number;
      try {
        s.proc = this.o.spawn(s.spec);
        s.starts++;
        this.o.log(`supervisor: started ${s.spec.name} (pid ${s.proc.pid})`);
        code = await s.proc.exited;
      } catch (e) {
        code = 127;
        this.o.log(`supervisor: ${s.spec.name} could not start (${(e as Error).name})`);
      }
      s.proc = null;
      if (signal.aborted) return;
      const ran = this.now() - startedAt;
      if (code === 0 && s.spec.waitsOn?.length) {
        // On purpose: nothing to do until its files change. Not a failure.
        s.failures = 0;
        s.backoff = this.o.minBackoffMs;
        this.o.log(`supervisor: ${s.spec.name} has nothing to do yet; waiting for its files to change`);
        await this.waitForChange(s.spec.waitsOn, stamps);
        continue;
      }
      if (ran >= this.o.healthyMs) {
        s.failures = 0;
        s.backoff = this.o.minBackoffMs;
      }
      s.failures++;
      this.o.log(`supervisor: ${s.spec.name} exited (code ${code}) after ${Math.round(ran / 1000)} s; restarting in ${Math.round(s.backoff / 1000)} s`);
      if (this.allFailing()) {
        this.gaveUp = true;
        this.o.log(`supervisor: every process keeps failing (${this.o.giveUpAfter} times in a row each); stopping`);
        await this.stop();
        return;
      }
      await this.sleep(s.backoff, signal);
      s.backoff = Math.min(s.backoff * 2, this.o.maxBackoffMs);
    }
  }

  private async waitForChange(files: string[], before: string[]): Promise<void> {
    const until = this.now() + this.o.idleRetryMs;
    const signal = this.ctl.signal;
    while (!signal.aborted && this.now() < until) {
      if (files.some((f, i) => this.o.fileStamp(f) !== before[i])) return;
      await this.sleep(this.o.watchEveryMs, signal);
    }
  }
}

/** Removes what could be a credential from a child's log line before it reaches the container's log. */
export function redactLine(line: string): string {
  return line
    .replace(/(bearer\s+)[^\s"',;]+/gi, "$1[redacted]")
    .replace(/\b(syt|syd|mat|jid|hst)_[A-Za-z0-9_-]{8,}/g, "$1_[redacted]")
    .replace(/("?(?:access_?token|accessToken|recovery_?key|recoveryKey|password|code)"?\s*[:=]\s*)"[^"]*"/gi, '$1"[redacted]"')
    .replace(/\b[A-Za-z0-9]{4}(?:[ -][A-Za-z0-9]{4}){11}\b/g, "[redacted]");
}

/** The real children: Bun.spawn, their output line by line to `out`, prefixed with the child's name and redacted. */
export function realSpawn(out: (line: string) => void): Spawn {
  return (spec) => {
    const p = Bun.spawn(spec.cmd, { env: spec.env ?? process.env, stdin: "ignore", stdout: "pipe", stderr: "pipe" });
    const pump = async (stream: ReadableStream<Uint8Array>) => {
      const dec = new TextDecoder();
      let buf = "";
      const reader = stream.getReader();
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let i: number;
        while ((i = buf.indexOf("\n")) >= 0) {
          out(`[${spec.name}] ${redactLine(buf.slice(0, i).slice(0, 4000))}`);
          buf = buf.slice(i + 1);
        }
        if (buf.length > 16_000) (out(`[${spec.name}] ${redactLine(buf.slice(0, 4000))}`), (buf = ""));
      }
      if (buf) out(`[${spec.name}] ${redactLine(buf.slice(0, 4000))}`);
    };
    const pumped = Promise.all([pump(p.stdout), pump(p.stderr)]).catch(() => {});
    return { pid: p.pid, exited: p.exited.then(async (c) => (await pumped, c)), kill: (sig) => p.kill(sig as any) };
  };
}
