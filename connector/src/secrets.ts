// Where the tokens live: the Beeper API token, the J-Inbox device token, one Google refresh
// token per Gmail account (`gmail:<address>`), and the keys that seal local files. Hosted, they are sealed in secrets.enc
// (hosted/sealed-secrets.ts). Never in config files or logs.
import { chmodSync, closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, writeSync } from "node:fs";
import { dirname } from "node:path";
import { normalizeGmailAddress } from "@j-inbox/protocol";

export type SecretName = "beeper-token" | "device-token" | "gmail-cache-key" | "inbox-key" | `gmail:${string}`;
/**
 * The fixed names; Gmail accounts add `gmail:<address>` (gmailSecretName). `gmail-cache-key`: seals the Gmail metadata cache file (made by the
 * service when it runs a Gmail account; random, never leaves this Mac). `inbox-key`: seals inbox.db, the
 * inbox kept for sync (made by the service the first time it runs; random, never leaves this Mac).
 */
export const SECRET_NAMES: readonly SecretName[] = ["beeper-token", "device-token", "gmail-cache-key", "inbox-key"];

/** Secret name for a Gmail account's refresh token. */
export function gmailSecretName(email: string): SecretName {
  const v = normalizeGmailAddress(email);
  if (!v || v !== email) throw new Error("invalid Gmail address");
  return `gmail:${v}`;
}

export interface SecretStore {
  get(name: SecretName): Promise<string | null>;
  set(name: SecretName, value: string): Promise<void>;
  delete(name: SecretName): Promise<void>;
}

/** Bearer-token alphabets only: no whitespace, quotes or backslashes. */
export function isStorableSecret(v: unknown): v is string {
  return typeof v === "string" && /^[A-Za-z0-9._~+/=:-]{8,4096}$/.test(v);
}

export function checkName(name: string): asserts name is SecretName {
  if (SECRET_NAMES.includes(name as SecretName)) return;
  // gmail:<address>: only plain lower-case addresses.
  if (typeof name === "string" && name.startsWith("gmail:") && normalizeGmailAddress(name.slice(6)) === name.slice(6)) return;
  throw new Error("unknown secret name");
}

export class MemorySecretStore implements SecretStore {
  private m = new Map<SecretName, string>();
  async get(name: SecretName) {
    checkName(name);
    return this.m.get(name) ?? null;
  }
  async set(name: SecretName, value: string) {
    checkName(name);
    if (!isStorableSecret(value)) throw new Error("invalid secret");
    this.m.set(name, value);
  }
  async delete(name: SecretName) {
    checkName(name);
    this.m.delete(name);
  }
}

/** Development and test backend only (J_INBOX_SECRETS=file with J_INBOX_CONFIG_DIR): a 0600 JSON file. */
export class FileSecretStore implements SecretStore {
  constructor(private readonly path: string) {}

  private read(): Record<string, string> {
    try {
      const j = JSON.parse(readFileSync(this.path, "utf8"));
      return j && typeof j === "object" && !Array.isArray(j) ? j : {};
    } catch {
      return {};
    }
  }

  private write(v: Record<string, string>) {
    mkdirSync(dirname(this.path), { recursive: true, mode: 0o700 });
    const tmp = `${this.path}.${process.pid}.tmp`;
    const fd = openSync(tmp, "w", 0o600);
    try {
      writeSync(fd, JSON.stringify(v));
      fsyncSync(fd);
    } finally {
      closeSync(fd);
    }
    renameSync(tmp, this.path);
    chmodSync(this.path, 0o600);
  }

  async get(name: SecretName) {
    checkName(name);
    const v = this.read()[name];
    return isStorableSecret(v) ? v : null;
  }
  async set(name: SecretName, value: string) {
    checkName(name);
    if (!isStorableSecret(value)) throw new Error("invalid secret");
    this.write({ ...this.read(), [name]: value });
  }
  async delete(name: SecretName) {
    checkName(name);
    const all = this.read();
    if (!(name in all)) return;
    delete all[name];
    this.write(all);
  }
}
