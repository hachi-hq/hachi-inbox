// What every command gets: injected dependencies (so tests never touch the real Keychain,
// launchd, Beeper CLI or home directory), resolved paths, the secret store and parsed flags.
import { AuditLog } from "../audit.ts";
import type { Paths } from "../config.ts";
import type { Prompt } from "../prompt.ts";
import type { Runner } from "../runner.ts";
import { FileSecretStore, KeychainStore, type SecretStore } from "../secrets.ts";
import { SealedFileSecretStore, readDataKey } from "../hosted/sealed-secrets.ts";
import { dataKeyFileOf } from "../hosted/self-hosted.ts";

export type CliDeps = {
  env: Record<string, string | undefined>;
  out: (line: string) => void;
  err: (line: string) => void;
  run: Runner;
  fetchImpl: typeof fetch;
  prompt: Prompt;
  readStdin: () => Promise<string>;
  uid: number;
  sleep: (ms: number) => Promise<void>;
  isTTY: boolean;
  /** process.execPath and Bun.main, to build the launchd command line. */
  execPath: string;
  mainPath: string;
  hostname: () => string;
  /** Call cb on SIGINT/SIGTERM; returns an unsubscribe function. */
  /** cb gets the signal name (SIGINT / SIGTERM). */
  onSignal: (cb: (signal?: string) => void) => () => void;
};

export type Flags = Record<string, string | boolean | undefined>;

export type Ctx = { deps: CliDeps; paths: Paths; secrets: SecretStore; flags: Flags; json: boolean; audit: AuditLog };

export class UsageError extends Error {}

export function secretStore(deps: CliDeps, paths: Paths): SecretStore {
  const kind = deps.env.J_INBOX_SECRETS;
  // Hosted: sealed with the tenant's data key (hostd's; a self-hosted container's own, task #293), read when first needed
  // (a missing key is an error there).
  if (paths.hosted) {
    if (kind !== undefined) throw new Error("J_INBOX_SECRETS is not used in hosted mode: secrets are sealed in secrets.enc with the data key.");
    return new SealedFileSecretStore({ path: paths.secretsFile, key: () => readDataKey(dataKeyFileOf(paths)) });
  }
  if (kind === "file") {
    if (!paths.testMode) throw new Error("J_INBOX_SECRETS=file is for tests only and needs J_INBOX_CONFIG_DIR. Tokens belong in the macOS Keychain.");
    return new FileSecretStore(paths.secretsFile);
  }
  if (kind !== undefined && kind !== "keychain") throw new Error("J_INBOX_SECRETS must be keychain (default) or file (tests).");
  return new KeychainStore({ run: deps.run });
}

/** The command launchd should run: the compiled binary, or bun + this script during development. */
export function serviceProgram(deps: CliDeps): string[] {
  return deps.mainPath.startsWith("/$bunfs/") || deps.mainPath === deps.execPath ? [deps.execPath, "run"] : [deps.execPath, deps.mainPath, "run"];
}

/** A computer's name as a device name (protocol pairing.ts: 1 to 64): letters, digits and a few signs, no ".local". "" when nothing is left. */
export function cleanDeviceName(name: string): string {
  const base = name.replace(/\.local\.?$/i, "").replace(/[^\p{L}\p{N} ._'-]/gu, " ").replace(/\s+/g, " ").trim();
  // Never half of a character that takes two places (the cut at 64 can fall inside one).
  return base.slice(0, 64).replace(/[\uD800-\uDBFF]$/, "").trim();
}

export function defaultDeviceName(hostname: string): string {
  return cleanDeviceName(hostname) || "Mac";
}
