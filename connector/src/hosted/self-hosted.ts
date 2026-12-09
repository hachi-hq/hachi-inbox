// Task #293: the cloud inbox's container run by its owner on their own machine (hosting/image/SELF-HOST.md), with no
// hostd: nothing mounts /run/hachi, writes a data key or provisions a device token. So the container does both itself:
//
//   data key  `hosted run` makes one at the first start (32 random bytes, base64url, 0600) beside the connector's
//             directory (/data/data-key: in the owner's volume, backed up with it) and uses it exactly as hostd's.
//             hostd's mount, when there is one, always wins: our hosting is unchanged.
//   pairing   `j-inbox run` with no device token pairs by device code (pairing-client.ts, kind "self-hosted") with
//             HACHI_CLOUD_URL (default production's), saying one line in its log: the page to open and the code to
//             type there. It asks again with a new code until the owner confirms, then runs as usual. Where the owner
//             sees that line depends on how the inbox was installed (HACHI_INSTALL_KIND, below):
//               mac     the Hachi Inbox app reads the line and shows the code in its window (hosting/mac LogLine.swift);
//               linux   the installer prints the code when it finishes (hosting/install/install.sh wait_for_code);
//                       later codes are in the service's log (journalctl, or the log file without systemd);
//               mac-cli the same installer on a Mac: it prints the code; later codes are in its log file;
//               docker  the container's log: `docker logs hachi-inbox`.
//             Keep the line's words as they are: the Mac app and the installer both look for exactly this line.
//   its name  the name the owner sees on the pair page beside the code ("is this the computer I mean?"): the
//             computer's own, when whoever starts the inbox says it (HACHI_DEVICE_NAME: the installer's start script
//             does, on Linux and on a Mac; `docker run -e HACHI_DEVICE_NAME=...` can). Otherwise "Self-hosted inbox":
//             a container's own hostname is a random id, which would tell the owner nothing.
//   unlinked  removed, replaced (another inbox paired, or the cloud inbox started) or an unknown token: it forgets
//             its token and exits 0; its files changed, so the supervisor starts it again, and it asks for a new code.
//
// The code is never put in the link (protocol pairing.ts: a link that carries it would let whoever sends the owner a
// link skip the one step only the owner can do, typing the code from their own inbox's log).
import { closeSync, existsSync, mkdirSync, openSync, writeSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { dirname, isAbsolute } from "node:path";
import { CLOUD_URL_ENV, SELF_HOSTED_DEVICE_NAME } from "@j-inbox/protocol";
import { DEFAULT_CLOUD_URL, bridgedURL, hostedEngine, loadConfig, saveConfig, validateCloudURL, type Paths } from "../config.ts";
import { pairDevice } from "../pairing-client.ts";
import type { ExitReason } from "../service.ts";
import { CONNECTOR_VERSION } from "../version.ts";
import { cleanDeviceName, type Ctx } from "../commands/context.ts";
import { DataKeyError, readDataKey } from "./sealed-secrets.ts";

/**
 * How this self-hosted inbox was installed, so that what it says (how to update) fits: set by hosting/image/Dockerfile
 * ("docker"), the installer (hosting/install/install.sh: "linux", and "mac-cli" on a Mac) and the Mac app (hosting/mac
 * ChildEnvironment.swift: "mac"). Not set, or set to something else: unknown, and the words cover all of them.
 */
export const INSTALL_KIND_ENV = "HACHI_INSTALL_KIND";
export type InstallKind = "docker" | "linux" | "mac" | "mac-cli";

export function installKindOf(env: Record<string, string | undefined>): InstallKind | null {
  const v = env[INSTALL_KIND_ENV]?.trim().toLowerCase();
  return v === "docker" || v === "linux" || v === "mac" || v === "mac-cli" ? v : null;
}

/**
 * The name this inbox pairs with, which the owner sees where they type its code: the computer's, as HACHI_DEVICE_NAME
 * says it (cleaned and cut to what the cloud takes), or the fixed name when it is not set or nothing of it is left.
 */
export const DEVICE_NAME_ENV = "HACHI_DEVICE_NAME";
export function selfHostedDeviceName(env: Record<string, string | undefined>): string {
  return cleanDeviceName(env[DEVICE_NAME_ENV] ?? "") || SELF_HOSTED_DEVICE_NAME;
}

/** The installer's command, on Linux and on a Mac (hosting/install/install.sh): run again, it updates in place and keeps the data. */
const LINUX_INSTALL_COMMAND = "curl -fsSL https://hachi.im/install.sh | sh";

/** What a self-hosted inbox says in its log when Hachi refuses it as too old (exit "version"): how to update it, for how it was installed. */
export function updateLine(kind: InstallKind | null): string {
  const kept = "Your chats and sign-ins are kept, and there is nothing to link again.";
  switch (kind) {
    case "mac":
      return `j-inbox: this inbox is too old for Hachi. The Hachi Inbox app updates itself; to update now, choose Check for Updates in its menu bar menu. ${kept}`;
    case "linux":
    case "mac-cli":
      return `j-inbox: this inbox is too old for Hachi. Update it: run the install command again (${LINUX_INSTALL_COMMAND}). ${kept}`;
    case "docker":
      return `j-inbox: this inbox is too old for Hachi. Update it: pull the new image and run the container again on the same volume (hosting/image/SELF-HOST.md). ${kept}`;
    default:
      return `j-inbox: this inbox is too old for Hachi. Update it: the Mac app updates itself (or choose Check for Updates in its menu); installed with the install command (Linux, or a Mac without the app), run it again (${LINUX_INSTALL_COMMAND}); with Docker, pull the new image and run the container again. ${kept}`;
  }
}

/**
 * Task #414: the sign-in window the Mac app brings (hosting/mac ChildEnvironment.swift): the executable of the sign-in helper
 * (signin-helper/, built into Hachi Inbox.app). The connector shows a website's sign-in (X's x.com) in it, on that Mac.
 */
export const SIGNIN_WINDOW_ENV = "HACHI_SIGNIN_WINDOW";

/**
 * Task #414: the sign-in window's executable for a hosted inbox, or null: only for the Mac app's self-hosted inbox (macOS,
 * HACHI_INSTALL_KIND=mac, no hostd mount) that names one, as an absolute path. Never in Hachi's cloud (hostd's mount, Linux),
 * on Linux or in Docker: they have no screen. Whether the file is there is the window's own check (signin-window.ts available).
 */
export function hostedSigninWindow(env: Record<string, string | undefined>, p: Paths, platform: string = process.platform): string | null {
  if (platform !== "darwin" || installKindOf(env) !== "mac" || !isSelfHosted(p)) return null;
  const exe = env[SIGNIN_WINDOW_ENV];
  return exe && isAbsolute(exe) ? exe : null;
}

/** After a failed try (the cloud away, refusing): the next one this long after, doubling up to RETRY_MAX_MS. */
export const RETRY_MIN_MS = 30_000;
export const RETRY_MAX_MS = 5 * 60_000;
/** The owner said no to a code: a new one this long after (they may have pressed the wrong button). */
export const DENIED_WAIT_MS = 60_000;

/** Self-hosted: hosted mode with no hostd's mount (CONTAINER.runDir, the data key's directory). */
export function isSelfHosted(p: Paths): boolean {
  return p.hosted && !existsSync(dirname(p.dataKeyFile));
}

/** Where the data key is: hostd's (memory only), or a self-hosted container's own. */
export function dataKeyFileOf(p: Paths): string {
  return isSelfHosted(p) ? p.ownDataKeyFile : p.dataKeyFile;
}

/**
 * The self-hosted container's own data key: read, or made when there is none (true: made now). One missing while
 * secrets.enc is there is never made again (a new key would not open it): an error that says what to do.
 */
export function ensureOwnDataKey(p: Paths): boolean {
  if (existsSync(p.ownDataKeyFile)) {
    readDataKey(p.ownDataKeyFile);
    return false;
  }
  if (existsSync(p.secretsFile))
    throw new DataKeyError(
      `The data key at ${p.ownDataKeyFile} is missing, but ${p.secretsFile} was sealed with it. Put the key back from your backup of the volume, or delete ${p.secretsFile} to link this inbox again from the start.`,
    );
  mkdirSync(dirname(p.ownDataKeyFile), { recursive: true, mode: 0o700 });
  // wx: never over one made at the same moment.
  const fd = openSync(p.ownDataKeyFile, "wx", 0o600);
  try {
    writeSync(fd, randomBytes(32).toString("base64url"));
  } finally {
    closeSync(fd);
  }
  return true;
}

/**
 * Pair by device code until the owner confirms, then keep the token (sealed) and the device in the config, as
 * `hosted provision` does for hostd. false: stopped by a signal first. An unusable HACHI_CLOUD_URL throws.
 */
export async function pairSelfHosted(ctx: Ctx, log: (line: string) => void): Promise<boolean> {
  const { deps } = ctx;
  const cloudURL = validateCloudURL(deps.env[CLOUD_URL_ENV] || DEFAULT_CLOUD_URL);
  const engine = hostedEngine(deps.env);
  const deviceName = selfHostedDeviceName(deps.env);
  const ctl = new AbortController();
  const off = deps.onSignal(() => ctl.abort());
  // A wait that a signal ends at once.
  const wait = (ms: number) =>
    new Promise<void>((resolve) => {
      if (ctl.signal.aborted) return resolve();
      ctl.signal.addEventListener("abort", () => resolve(), { once: true });
      void deps.sleep(ms).then(resolve);
    });
  try {
    let retry = RETRY_MIN_MS;
    for (;;) {
      if (ctl.signal.aborted) return false;
      const r = await pairDevice({
        cloudURL,
        deviceName,
        connectorVersion: CONNECTOR_VERSION,
        platform: { os: process.platform, arch: process.arch },
        kind: "self-hosted",
        fetchImpl: deps.fetchImpl,
        sleep: deps.sleep,
        signal: ctl.signal,
        onCode: (c) => log(`Open ${c.verificationURL} and enter the code ${c.userCode} to link this inbox to your Hachi account (the code works for ${Math.round(c.expiresIn / 60)} minutes).`),
      });
      if (r.ok) {
        await ctx.secrets.set("device-token", r.deviceToken);
        saveConfig(ctx.paths, { ...loadConfig(ctx.paths), cloudURL, deviceID: r.deviceID, deviceName, beeperURL: bridgedURL(deps.env), engine });
        ctx.audit.lifecycle("paired");
        log(`j-inbox: this inbox is linked to your Hachi account at ${new URL(cloudURL).host}.`);
        return true;
      }
      if (r.reason === "cancelled") return false;
      if (r.reason === "expired") {
        log("j-inbox: the code expired; here is a new one.");
        retry = RETRY_MIN_MS;
        continue;
      }
      if (r.reason === "denied") {
        log(`j-inbox: the code was declined in Hachi. A new one in ${Math.round(DENIED_WAIT_MS / 1000)} s.`);
        await wait(DENIED_WAIT_MS);
        continue;
      }
      log(`j-inbox: could not link this inbox: ${r.message} Trying again in ${Math.round(retry / 1000)} s.`);
      await wait(retry);
      retry = Math.min(retry * 2, RETRY_MAX_MS);
    }
  } finally {
    off();
  }
}

const UNLINKED_WORDS: Partial<Record<ExitReason, string>> = {
  revoked: "it was removed in Hachi",
  replaced: "another inbox was linked in its place",
  unauthenticated: "Hachi no longer knows its key",
};

/** Unlinked (service.ts UNLINKED): forget the device token and the device, so that the next start asks for a code. */
export async function unlinkSelfHosted(ctx: Ctx, reason: ExitReason, log: (line: string) => void): Promise<void> {
  await ctx.secrets.delete("device-token");
  const { deviceID: _gone, ...rest } = loadConfig(ctx.paths);
  saveConfig(ctx.paths, rest);
  ctx.audit.lifecycle("unpaired");
  log(`j-inbox: this inbox is no longer linked to your Hachi account (${UNLINKED_WORDS[reason] ?? reason}). It asks for a new code now.`);
}
