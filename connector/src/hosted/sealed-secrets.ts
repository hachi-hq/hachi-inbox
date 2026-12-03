// Hosted mode's secret store (design/cloud-hosting.md §2): the same names and interface as the
// Keychain store (secrets.ts), kept in one file, `secrets.enc`, sealed with AES-256-GCM under the
// tenant's data key. hostd writes the key to the container's memory-only /run/hachi/data-key at every
// start; it is never on the tenant's disk, so the disk alone (a backup, a stolen volume) reveals nothing.
//
// Fails closed: no key, a key of the wrong shape, a file the key does not open (another tenant's key,
// a damaged or tampered file) are errors, never "no secrets" (that would let the next write replace
// every secret with one). Writes are atomic (a private temp file, fsync, rename), 0600, and serialized
// across processes with a lock file: `hosted provision` (docker exec) and the running connector both write.
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, statSync, unlinkSync, writeSync } from "node:fs";
import { dirname } from "node:path";
import { dataKey as dataKeySchema, is } from "@j-inbox/protocol";
import { pidAlive } from "../probe.ts";
import { checkName, isStorableSecret, type SecretName, type SecretStore } from "../secrets.ts";

/** Bound into every seal: a file made for something else does not open as secrets. */
const AAD = Buffer.from("j-inbox secrets.enc v1");
const IV_BYTES = 12;
const TAG_BYTES = 16;
const MAX_FILE_BYTES = 4 * 1024 * 1024;
const LOCK_WAIT_MS = 10_000;
/** A lock older than this whose holder cannot be seen is taken over (a crash between lock and unlock). */
const LOCK_STALE_MS = 30_000;

export class DataKeyError extends Error {}
export class SecretsUnreadableError extends Error {}

/** The data key from its file: 43 base64url characters (dataKey in protocol/src/hosting.ts), 32 bytes. Anything else throws. */
export function readDataKey(path: string): Uint8Array {
  let raw: string;
  try {
    raw = readFileSync(path, "utf8");
  } catch (e) {
    const code = (e as NodeJS.ErrnoException).code;
    throw new DataKeyError(`No data key at ${path} (${code ?? "unreadable"}). hostd writes it before the container starts; the connector will not run without it.`);
  }
  const v = raw.trim();
  if (!is(dataKeySchema, v)) throw new DataKeyError(`The data key at ${path} is not 43 base64url characters; refusing to start.`);
  const key = Buffer.from(v, "base64url");
  if (key.length !== 32) throw new DataKeyError(`The data key at ${path} is not 32 bytes; refusing to start.`);
  return key;
}

type Sealed = { v: 1; alg: "A256GCM"; iv: string; data: string };

export function seal(key: Uint8Array, plain: string): string {
  const iv = randomBytes(IV_BYTES);
  const c = createCipheriv("aes-256-gcm", key, iv);
  c.setAAD(AAD);
  const data = Buffer.concat([c.update(plain, "utf8"), c.final(), c.getAuthTag()]);
  const out: Sealed = { v: 1, alg: "A256GCM", iv: iv.toString("base64url"), data: data.toString("base64url") };
  return JSON.stringify(out) + "\n";
}

/** The plaintext, or throws SecretsUnreadableError (wrong key, damaged, tampered or not a sealed file). */
export function unseal(key: Uint8Array, text: string): string {
  const fail = () => new SecretsUnreadableError("secrets.enc does not open with this tenant's data key (a different key, or a damaged file). Refusing to read or replace it.");
  let j: Partial<Sealed>;
  try {
    j = JSON.parse(text);
  } catch {
    throw fail();
  }
  if (!j || j.v !== 1 || j.alg !== "A256GCM" || typeof j.iv !== "string" || typeof j.data !== "string") throw fail();
  const iv = Buffer.from(j.iv, "base64url");
  const data = Buffer.from(j.data, "base64url");
  if (iv.length !== IV_BYTES || data.length < TAG_BYTES) throw fail();
  try {
    const d = createDecipheriv("aes-256-gcm", key, iv);
    d.setAAD(AAD);
    d.setAuthTag(data.subarray(data.length - TAG_BYTES));
    return Buffer.concat([d.update(data.subarray(0, data.length - TAG_BYTES)), d.final()]).toString("utf8");
  } catch {
    throw fail();
  }
}

export class SealedFileSecretStore implements SecretStore {
  private key: Uint8Array | null = null;

  /** `key`: the data key, or a function that reads it (called on first use, so a missing key is an error there). */
  constructor(private readonly o: { path: string; key: Uint8Array | (() => Uint8Array); sleep?: (ms: number) => Promise<void> }) {}

  private dataKey(): Uint8Array {
    if (!this.key) this.key = typeof this.o.key === "function" ? this.o.key() : this.o.key;
    if (this.key.length !== 32) throw new DataKeyError("The data key is not 32 bytes.");
    return this.key;
  }

  private read(): Record<string, string> {
    const key = this.dataKey();
    let text: string;
    try {
      if (statSync(this.o.path).size > MAX_FILE_BYTES) throw new SecretsUnreadableError("secrets.enc is too large.");
      text = readFileSync(this.o.path, "utf8");
    } catch (e) {
      if (e instanceof SecretsUnreadableError) throw e;
      if ((e as NodeJS.ErrnoException).code === "ENOENT") return {};
      throw new SecretsUnreadableError(`secrets.enc cannot be read (${(e as NodeJS.ErrnoException).code ?? "error"}).`);
    }
    let j: unknown;
    try {
      j = JSON.parse(unseal(key, text));
    } catch (e) {
      if (e instanceof SecretsUnreadableError) throw e;
      throw new SecretsUnreadableError("secrets.enc opened but is not a secrets object.");
    }
    if (!j || typeof j !== "object" || Array.isArray(j)) throw new SecretsUnreadableError("secrets.enc opened but is not a secrets object.");
    return j as Record<string, string>;
  }

  private write(v: Record<string, string>) {
    const key = this.dataKey();
    mkdirSync(dirname(this.o.path), { recursive: true, mode: 0o700 });
    const tmp = `${this.o.path}.${process.pid}.${randomBytes(6).toString("hex")}.tmp`;
    const fd = openSync(tmp, "wx", 0o600);
    try {
      writeSync(fd, seal(key, JSON.stringify(v)));
      fsyncSync(fd);
    } catch (e) {
      closeSync(fd);
      try {
        unlinkSync(tmp);
      } catch {}
      throw e;
    }
    closeSync(fd);
    renameSync(tmp, this.o.path);
  }

  /** One writer at a time across processes: a lock file made with O_EXCL; a dead or very old holder's is taken over. */
  private async locked<T>(fn: () => T): Promise<T> {
    const lock = `${this.o.path}.lock`;
    mkdirSync(dirname(lock), { recursive: true, mode: 0o700 });
    const sleep = this.o.sleep ?? ((ms: number) => Bun.sleep(ms));
    const until = Date.now() + LOCK_WAIT_MS;
    for (;;) {
      try {
        const fd = openSync(lock, "wx", 0o600);
        try {
          writeSync(fd, JSON.stringify({ pid: process.pid, at: Date.now() }));
        } finally {
          closeSync(fd);
        }
        break;
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code !== "EEXIST") throw e;
        if (lockIsStale(lock)) {
          try {
            unlinkSync(lock);
          } catch {}
          continue;
        }
        if (Date.now() > until) throw new Error("secrets.enc is locked by another process for too long.");
        await sleep(15);
      }
    }
    try {
      return fn();
    } finally {
      try {
        unlinkSync(lock);
      } catch {}
    }
  }

  async get(name: SecretName): Promise<string | null> {
    checkName(name);
    const v = this.read()[name];
    return isStorableSecret(v) ? v : null;
  }

  async set(name: SecretName, value: string): Promise<void> {
    checkName(name);
    if (!isStorableSecret(value)) throw new Error("invalid secret");
    await this.locked(() => this.write({ ...this.read(), [name]: value }));
  }

  async delete(name: SecretName): Promise<void> {
    checkName(name);
    await this.locked(() => {
      const all = this.read();
      if (!(name in all)) return;
      delete all[name];
      this.write(all);
    });
  }
}

function lockIsStale(path: string): boolean {
  try {
    const j = JSON.parse(readFileSync(path, "utf8"));
    if (typeof j?.at === "number" && Date.now() - j.at > LOCK_STALE_MS) return true;
    return typeof j?.pid === "number" && j.pid !== process.pid && !pidAlive(j.pid);
  } catch {
    // Half-written (its holder is between open and write) or gone: stale only once it is old.
    try {
      return Date.now() - statSync(path).mtimeMs > LOCK_STALE_MS;
    } catch {
      return false;
    }
  }
}
