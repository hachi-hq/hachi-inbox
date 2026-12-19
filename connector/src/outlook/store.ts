// One encrypted partition per mailbox, including grants, delta cursors, draft versions and send receipts.
// A store handle never becomes valid again after its account was removed or replaced.
import { Database } from "bun:sqlite";
import { createCipheriv, createDecipheriv, createHmac, randomBytes } from "node:crypto";
import { chmodSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";

export interface MailboxStore {
  transaction<T>(fn: () => T): T;
  get<T>(table: string, key: string): T | null;
  values<T>(table: string, limit?: number): T[];
  put(table: string, key: string, value: unknown): void;
  delete(table: string, key: string): void;
  clear(table: string): void;
}

/**
 * Task #508 (HAC-231): the tables a chat list or unread count is read from (reader.ts list, unread, summary; the accounts'
 * records): a write to one may change what a list answers (agent-copy.ts). Not the poll's own bookkeeping, written every
 * poll whatever changed (directory, cursors, members, lookup, gone, draft, hydrated, minutes, days, ...): with it, an
 * account's every poll would end every copy. Folders are read for a custom folder's key only: one gone, not one written
 * (its last poll, every poll; a list for a folder not known yet is an error, and errors are never kept).
 */
const LIST_TABLES = new Set(["recent", "older", "kinds", "aliases", "mailboxes"]);
const listTable = (table: string, removal: boolean) =>
  LIST_TABLES.has(table) || table.startsWith("thread:") || table.startsWith("conversation:") || (removal && table === "folders");

export type OutlookDBOptions = {
  /** Task #508 (HAC-231): a write to a table a list is read from, an account's store replaced or purged. */
  listsChanged?: () => void;
};

export class OutlookDB {
  private db: Database;
  private encryption: Buffer;
  private index: Buffer;
  private handles = new Map<string, MailboxStore>();

  constructor(path: string, key: Uint8Array, private readonly o: OutlookDBOptions = {}) {
    if (key.length !== 32) throw new Error("Missing Outlook storage key");
    this.encryption = createHmac("sha256", key).update("outlook/mail/v1").digest();
    this.index = createHmac("sha256", key).update("outlook/index/v1").digest();
    if (path !== ":memory:") mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
    this.db = new Database(path, { create: true });
    if (path !== ":memory:") chmodSync(path, 0o600);
    this.db.exec("PRAGMA synchronous=FULL; PRAGMA secure_delete=ON; CREATE TABLE IF NOT EXISTS mail (box TEXT, bucket TEXT, id TEXT, sealed BLOB NOT NULL, PRIMARY KEY(box,bucket,id)) WITHOUT ROWID");
  }

  private changed(table: string | null, removal = false) {
    if (table !== null && !listTable(table, removal)) return;
    try {
      this.o.listsChanged?.();
    } catch {}
  }

  private hash(...values: string[]): string {
    return createHmac("sha256", this.index).update(JSON.stringify(values)).digest("base64url");
  }

  mailbox(account: string): MailboxStore {
    const existing = this.handles.get(account);
    if (existing) return existing;
    const db = this.db;
    const box = this.hash(account);
    const bucket = (table: string) => {
      if (this.handles.get(account) !== store) throw new Error("Outlook account changed");
      return this.hash(box, table);
    };
    const read = (b: string, id: string, row: Uint8Array) => {
      const cipher = createDecipheriv("aes-256-gcm", this.encryption, row.subarray(0, 12));
      cipher.setAAD(Buffer.from(box + b + id));
      cipher.setAuthTag(row.subarray(12, 28));
      return JSON.parse(Buffer.concat([cipher.update(row.subarray(28)), cipher.final()]).toString());
    };
    const store: MailboxStore = {
      transaction: (fn) => db.transaction(fn)(),
      get: (table, key) => {
        const b = bucket(table), id = this.hash(b, key);
        const row = db.query<{ sealed: Uint8Array }, string[]>("SELECT sealed FROM mail WHERE box=? AND bucket=? AND id=?").get(box, b, id);
        return row ? read(b, id, row.sealed) : null;
      },
      values: (table, limit = -1) => {
        const b = bucket(table);
        return db.query<{ id: string; sealed: Uint8Array }, [string, string, number]>("SELECT id,sealed FROM mail WHERE box=? AND bucket=? LIMIT ?")
          .all(box, b, limit).map((r) => read(b, r.id, r.sealed));
      },
      put: (table, key, value) => {
        const b = bucket(table), id = this.hash(b, key);
        const iv = randomBytes(12);
        const cipher = createCipheriv("aes-256-gcm", this.encryption, iv);
        cipher.setAAD(Buffer.from(box + b + id));
        const body = Buffer.concat([cipher.update(JSON.stringify(value)), cipher.final()]);
        db.query("INSERT OR REPLACE INTO mail VALUES (?,?,?,?)").run(box, b, id, Buffer.concat([iv, cipher.getAuthTag(), body]));
        this.changed(table);
      },
      delete: (table, key) => {
        const b = bucket(table);
        if (db.query("DELETE FROM mail WHERE box=? AND bucket=? AND id=?").run(box, b, this.hash(b, key)).changes) this.changed(table, true);
      },
      clear: (table) => {
        if (db.query("DELETE FROM mail WHERE box=? AND bucket=?").run(box, bucket(table)).changes) this.changed(table, true);
      },
    };
    this.handles.set(account, store);
    return store;
  }

  invalidate(account: string) {
    this.handles.delete(account);
    this.changed(null);
  }

  purge(account: string) {
    this.db.query("DELETE FROM mail WHERE box=?").run(this.hash(account));
    this.invalidate(account);
  }

  close() {
    this.handles.clear();
    this.db.close();
  }
}
