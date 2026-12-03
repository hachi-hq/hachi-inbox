// `j-inbox setup`: Beeper Desktop -> Beeper token into the Keychain -> pair -> launchd agent -> checks.
// Safe to run again (install.sh does, to upgrade): a working Beeper token is kept, a paired computer
// stays paired, and the service is restarted on this binary. J-Inbox installs nothing of Beeper's.
// (The Beeper Server engine, installed through the beeper CLI, was removed on 2026-11-15: a config
// that still says engine "server" is switched to Beeper Desktop here, keeping the pairing.)
import { DEFAULT_BEEPER_URL, ServerEngineRemovedError, loadConfig, saveConfig, validateBeeperURL, validateCloudURL, type Config } from "../config.ts";
import { generatePlist, installAgent, isAgentInstalled } from "../launchd.ts";
import { probeBeeper } from "../probe.ts";
import { isStorableSecret } from "../secrets.ts";
import { runChecks, sleepMinutes } from "./doctor.ts";
import { pairCommand } from "./pair.ts";
import { CONNECTOR_VERSION } from "../version.ts";
import { UsageError, serviceProgram, type Ctx } from "./context.ts";

export const BEEPER_DOWNLOAD_URL = "https://www.beeper.com/download";

/** --engine is optional and only takes desktop (older scripts pass it). */
function checkEngineFlag(ctx: Ctx): void {
  const f = ctx.flags.engine;
  if (f === undefined || f === "desktop") return;
  if (f === "server") throw new UsageError("Beeper Server is no longer supported (removed 2026-11-15). J-Inbox uses Beeper Desktop: leave out --engine.");
  throw new UsageError("--engine must be desktop.");
}

/**
 * Beeper must answer before anyone is asked for a token: say how to get Beeper Desktop running and, in a
 * terminal, check again on Enter.
 */
async function waitForBeeper(ctx: Ctx, beeperURL: string): Promise<boolean> {
  const { deps } = ctx;
  const up = async () => (await probeBeeper(beeperURL, null, deps.fetchImpl, 5000)).reachable;
  if (await up()) return true;
  deps.out(`Beeper Desktop does not answer at ${beeperURL}. J-Inbox reads your chats through Beeper Desktop on this Mac:`);
  deps.out(`  1. Install Beeper Desktop from ${BEEPER_DOWNLOAD_URL} and open it.`);
  deps.out("  2. Sign in, and connect the chat networks you want in J-Inbox.");
  deps.out("  3. In Beeper Desktop, turn on Settings > Developers > Beeper Desktop API.");
  if (!deps.isTTY || ctx.flags.yes) {
    deps.err("Then run `j-inbox setup` again.");
    return false;
  }
  for (;;) {
    const a = (await deps.prompt.line("Press Enter to check again (q: quit) "))?.trim().toLowerCase();
    if (a === undefined || a === "q" || a === "quit") {
      deps.out("Run `j-inbox setup` again once Beeper Desktop is running.");
      return false;
    }
    if (await up()) {
      deps.out("Beeper Desktop answers.");
      return true;
    }
    deps.out(`Still no answer at ${beeperURL}. Is Beeper Desktop open, with Settings > Developers > Beeper Desktop API on?`);
  }
}

async function obtainToken(ctx: Ctx, beeperURL: string): Promise<{ token: string; kept: boolean } | null> {
  const { deps } = ctx;
  const check = async (token: string) => {
    if (!isStorableSecret(token)) return "That does not look like a Beeper access token.";
    const p = await probeBeeper(beeperURL, token, deps.fetchImpl, 5000);
    if (!p.reachable) return `Beeper is not reachable at ${beeperURL}.`;
    if (p.tokenValid !== true) return "Beeper rejected this token.";
    return null;
  };
  if (ctx.flags["beeper-token-stdin"]) {
    const token = (await deps.readStdin()).split(/\r?\n/)[0]!.trim();
    const problem = await check(token);
    if (problem) {
      deps.err(problem);
      return null;
    }
    return { token, kept: false };
  }
  // Setup run again (an upgrade): keep the stored token while Beeper still accepts it.
  const stored = await ctx.secrets.get("beeper-token").catch(() => null);
  if (stored && (await check(stored)) === null) {
    deps.out("Kept the Beeper token already in the Keychain (Beeper still accepts it).");
    return { token: stored, kept: true };
  }
  if (!deps.isTTY) {
    deps.err("No terminal to ask for the Beeper token. Pipe it in with --beeper-token-stdin.");
    return null;
  }
  if (stored) deps.out("Beeper no longer accepts the stored token; create a new one.");
  deps.out("In Beeper Desktop, open Settings > Developers. Make sure Beeper Desktop API is on, then create an access token (+ next to Approved connections) and paste it here.");
  for (let i = 0; i < 3; i++) {
    const token = (await deps.prompt.secret("Beeper access token: "))?.trim();
    if (!token) return null;
    const problem = await check(token);
    if (!problem) return { token, kept: false };
    deps.out(`${problem} Try again.`);
  }
  deps.err("Giving up after 3 attempts.");
  return null;
}

export async function setupCommand(ctx: Ctx): Promise<number> {
  const { deps, flags } = ctx;
  checkEngineFlag(ctx);
  let config: Config;
  let fromServer = false;
  try {
    try {
      config = loadConfig(ctx.paths);
    } catch (e) {
      if (!(e instanceof ServerEngineRemovedError)) throw e;
      config = loadConfig(ctx.paths, { dropServerEngine: true });
      fromServer = true;
    }
  } catch (e) {
    deps.err((e as Error).message);
    return 1;
  }
  if (typeof flags["cloud-url"] === "string") config.cloudURL = validateCloudURL(flags["cloud-url"]);
  deps.out("J-Inbox setup");
  deps.out("Step 1 of 4: Beeper");
  if (fromServer) deps.out("This Mac was set up with Beeper Server, which J-Inbox no longer supports (removed 2026-11-15). Switching to Beeper Desktop; the pairing is kept.");
  else if (config.engine === "desktop") deps.out("Using Beeper Desktop, as set up before.");
  let beeperURL: string;
  if (typeof flags["beeper-url"] === "string") {
    try {
      beeperURL = validateBeeperURL(flags["beeper-url"]);
    } catch (e) {
      deps.err((e as Error).message);
      return 1;
    }
  } else if (config.engine === "desktop") beeperURL = config.beeperURL; // set up before: same place
  else beeperURL = DEFAULT_BEEPER_URL; // bridged (hachi-bridged) has no Beeper to set up: Desktop in its place
  if (!(await waitForBeeper(ctx, beeperURL))) return 1;

  deps.out("Step 2 of 4: Beeper access token");
  const got = await obtainToken(ctx, beeperURL);
  if (!got) return 1;
  if (!got.kept) await ctx.secrets.set("beeper-token", got.token);
  config = { ...config, beeperURL, engine: "desktop" };
  saveConfig(ctx.paths, config);
  if (!got.kept) deps.out("Beeper token saved to the Keychain.");

  deps.out("Step 3 of 4: pair with J-Inbox");
  if (flags["skip-pair"]) deps.out("Skipped (--skip-pair). Run `j-inbox pair` later.");
  else {
    const code = await pairCommand({ ...ctx, flags: { ...flags, force: false } }, { quietIfPaired: true });
    if (code !== 0) return code;
  }

  deps.out("Step 4 of 4: background service");
  if (flags["no-service"]) deps.out("Skipped (--no-service). Run `j-inbox run` yourself.");
  else {
    const env: Record<string, string> = {};
    if (ctx.paths.testMode) {
      env.J_INBOX_CONFIG_DIR = ctx.paths.configDir;
      if (deps.env.J_INBOX_SECRETS) env.J_INBOX_SECRETS = deps.env.J_INBOX_SECRETS;
    }
    const plist = generatePlist({ program: serviceProgram(deps), logDir: ctx.paths.logDir, env });
    try {
      const before = await isAgentInstalled(ctx.paths.launchAgentsDir);
      // installAgent boots out a running copy and starts the job again: an upgrade's new binary runs.
      const r = await installAgent({ launchAgentsDir: ctx.paths.launchAgentsDir, plist, uid: deps.uid, run: deps.run });
      if (before) deps.out(`Restarted the background service with this version (${CONNECTOR_VERSION}).`);
      else deps.out(`Installed ${r.path}; the connector starts at login and restarts if it crashes.`);
    } catch (e) {
      deps.err((e as Error).message);
      return 1;
    }
  }

  ctx.audit.lifecycle("setup.completed");
  const sleep = await sleepMinutes(ctx);
  if (sleep !== null && sleep > 0) deps.out(`Note: this Mac goes to sleep after ${sleep} minutes, and J-Inbox is offline while it sleeps. Turn automatic sleep off in System Settings > Energy.`);
  if (!flags["no-service"] && !flags["skip-pair"]) {
    const failed = (await runChecks(ctx)).filter((c) => c.level === "fail" && c.id !== "service");
    for (const c of failed) deps.out(`[fail] ${c.message}${c.fix ? ` (fix: ${c.fix})` : ""}`);
  }
  deps.out("Done. Check anytime with `j-inbox status`.");
  return 0;
}
