// `j-inbox run`: the background service in the foreground (launchd runs this). Exits 0 only when it
// should stay down (not paired, revoked, replaced); a stop by a signal exits 128 + signal, so
// launchd's KeepAlive (SuccessfulExit=false) restarts it after `kill` or Activity Monitor's Quit.
// Only one run per config dir: a second one exits 3 (non-zero, so a launchd copy that lost the
// race is restarted later by KeepAlive and takes over once the other one is gone).
// Self-hosted (task #293, hosted/self-hosted.ts): not paired, it pairs first (a code in the log); unlinked, it forgets its
// token and exits 0, and the supervisor's next start asks for a new code.
import { loadConfig } from "../config.ts";
import { acquireInstanceLock } from "../instance-lock.ts";
import { LAUNCHD_LABEL } from "../launchd.ts";
import { UNLINKED, exitCodeFor, startService } from "../service.ts";
import { installKindOf, isSelfHosted, pairSelfHosted, unlinkSelfHosted, updateLine } from "../hosted/self-hosted.ts";
import { CONNECTOR_VERSION } from "../version.ts";
import type { Ctx } from "./context.ts";

export const EXIT_ALREADY_RUNNING = 3;

export async function runCommand(ctx: Ctx): Promise<number> {
  const { deps } = ctx;
  // Hosted: the container's log is stdout (hostd keeps the last 10 MB); on a Mac, launchd's stderr file.
  const logLine = ctx.paths.hosted ? deps.out : deps.err;
  const lock = acquireInstanceLock(ctx.paths.configDir);
  if (!lock.ok) {
    logLine(
      `${new Date().toISOString()} j-inbox: already running${lock.pid ? ` (pid ${lock.pid})` : ""} for this computer. ` +
        `Use \`j-inbox status\`, or stop the other one first (the background service: \`launchctl bootout gui/${deps.uid}/${LAUNCHD_LABEL}\`). Lock: ${lock.path}`,
    );
    return EXIT_ALREADY_RUNNING;
  }
  try {
    const selfHosted = isSelfHosted(ctx.paths);
    const log = (line: string) => logLine(`${new Date().toISOString()} ${line}`);
    // Not paired yet: a code in the log, until the owner confirms it (false: docker stop's SIGTERM came first).
    if (selfHosted && !((await ctx.secrets.get("device-token")) && loadConfig(ctx.paths).deviceID) && !(await pairSelfHosted(ctx, log))) return 143;
    const svc = await startService({
      paths: ctx.paths,
      secrets: ctx.secrets,
      version: CONNECTOR_VERSION,
      env: deps.env,
      fetchImpl: deps.fetchImpl,
      log,
      hosted: ctx.paths.hosted,
      selfHosted,
    });
    let signal: string | null = null;
    const off = deps.onSignal((sig) => {
      signal ??= typeof sig === "string" ? sig : "SIGTERM";
      logLine(`${new Date().toISOString()} j-inbox: stopping (${signal})`);
      void svc.stop(5000);
    });
    try {
      const exit = await svc.done;
      if (selfHosted && !signal && UNLINKED.has(exit.reason)) await unlinkSelfHosted(ctx, exit.reason, log);
      // Too old: how to update, for how it was installed (HACHI_INSTALL_KIND: the Docker image, the Linux installer, the Mac app).
      if (selfHosted && exit.reason === "version") log(updateLine(installKindOf(deps.env)));
      return signal ? exitCodeFor(exit.reason, signal) : exit.exitCode;
    } finally {
      off();
    }
  } finally {
    lock.release();
  }
}
