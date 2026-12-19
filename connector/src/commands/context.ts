// What every command gets: injected dependencies (so tests never touch the real home directory),
// resolved paths, the secret store and parsed flags.
import { MAX_DEVICE_NAME_LENGTH } from "@j-inbox/protocol";
import { AuditLog } from "../audit.ts";
import type { Paths } from "../config.ts";
import { FileSecretStore, type SecretStore } from "../secrets.ts";
import { SealedFileSecretStore, readDataKey } from "../hosted/sealed-secrets.ts";
import { dataKeyFileOf } from "../hosted/self-hosted.ts";

export type CliDeps = {
  env: Record<string, string | undefined>;
  out: (line: string) => void;
  err: (line: string) => void;
  fetchImpl: typeof fetch;
  readStdin: () => Promise<string>;
  sleep: (ms: number) => Promise<void>;
  /** process.execPath and Bun.main, to build the connector's command line. */
  execPath: string;
  mainPath: string;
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
  if (kind !== "file") throw new Error("The connector runs in hosted mode (J_INBOX_HOSTED=1); J_INBOX_SECRETS=file is for tests only and needs J_INBOX_CONFIG_DIR.");
  if (!paths.testMode) throw new Error("J_INBOX_SECRETS=file is for tests only and needs J_INBOX_CONFIG_DIR.");
  return new FileSecretStore(paths.secretsFile);
}

/** The command that runs the connector: the compiled binary, or bun + this script during development. */
export function serviceProgram(deps: CliDeps): string[] {
  return deps.mainPath.startsWith("/$bunfs/") || deps.mainPath === deps.execPath ? [deps.execPath, "run"] : [deps.execPath, deps.mainPath, "run"];
}

/** A computer's name as a device name (protocol pairing.ts: 1 to MAX_DEVICE_NAME_LENGTH): letters, digits and a few signs, no ".local". "" when nothing is left. */
export function cleanDeviceName(name: string): string {
  const base = name.replace(/\.local\.?$/i, "").replace(/[^\p{L}\p{N} ._'-]/gu, " ").replace(/\s+/g, " ").trim();
  // Never half of a character that takes two places (the cut can fall inside one).
  return base.slice(0, MAX_DEVICE_NAME_LENGTH).replace(/[\uD800-\uDBFF]$/, "").trim();
}
