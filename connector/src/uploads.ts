// The upload store (directory uploads/): files the owner or an agent is sending through J-Inbox
// (protocol uploads.ts) stay on this computer, never in the cloud. The cloud mints an upl_ id and
// relays the bytes in order, one chunk per upload_store_chunk; the file is sent from here
// (send_message / compose_email attachmentId), kept with an agent's draft (draft_store_set_text) or with an agent's
// compose_email approval until the owner decides (upload_store_hold).
// One .bin file per upload and an index.json (name, type, size, owner tag, times), each 0600 in a
// 0700 directory; bounded in count and bytes. An upload is forgotten once an email took it, or it is discarded or
// handled with its draft, UPLOAD_TTL_MS (1 h) after it began unless it is on a draft, and with its
// draft at the latest DRAFT_KEEP_MS (7 days) after that was made. The owner can read a finished one
// back to preview it (upload_store_read, "upload-read.v1"): a read changes nothing, not even its time.
import { closeSync, existsSync, fstatSync, mkdirSync, openSync, readdirSync, readFileSync, readSync, rmSync, writeSync } from "node:fs";
import { join } from "node:path";
import {
  DRAFT_KEEP_MS,
  MAX_STORED_UPLOADS,
  MAX_UPLOAD_STORE_BYTES,
  UPLOAD_CHUNK_BYTES,
  UPLOAD_TTL_MS,
  decodeBase64,
  makeError,
  parse,
  uploadInfo,
  uploadOwner,
  type ErrorBody,
  type ErrorCode,
  type UploadInfo,
} from "@j-inbox/protocol";
import { writeAtomic } from "./config.ts";

type Entry = UploadInfo & { owner: string; received: number; next: number; ready: boolean; createdAt: number; expiresAt: number; draftId?: string; sent?: true };

const MAX_INDEX_BYTES = 1024 * 1024;

/**
 * An upload held for an agent's approval (upload_store_hold, an apr_ id) has no draft here: the cloud keeps the
 * approval and lets the file go (upload_store_delete) when it ends; else it goes when its time runs out (DRAFT_KEEP_MS).
 */
export const heldByApproval = (id: string): boolean => id.startsWith("apr_");

export class UploadError extends Error {
  constructor(readonly body: ErrorBody) {
    super(body.code);
  }
}
const refuse = (code: ErrorCode, message: string) => new UploadError(makeError(code, message));
const GONE = `That file is no longer on this computer (a file waits ${UPLOAD_TTL_MS / 3_600_000} hour to be sent). Attach it again.`;

export type UploadStoreOptions = {
  /** The directory (dataDir/uploads); without one everything stays in memory (tests). */
  dir?: string;
  now?: () => number;
  ttlMs?: number;
  max?: number;
  maxBytes?: number;
  /** Is this draft request still in the draft store? An upload whose draft is gone is forgotten. */
  draftAlive?: (requestId: string) => boolean;
};

export class UploadStore {
  private entries = new Map<string, Entry>();
  private blocked = new Set<string>();
  private memory = new Map<string, Uint8Array[]>();
  private readonly now: () => number;
  private readonly ttl: number;
  private readonly max: number;
  private readonly maxBytes: number;

  constructor(private readonly o: UploadStoreOptions = {}) {
    this.now = o.now ?? Date.now;
    this.ttl = o.ttlMs ?? UPLOAD_TTL_MS;
    this.max = o.max ?? MAX_STORED_UPLOADS;
    this.maxBytes = o.maxBytes ?? MAX_UPLOAD_STORE_BYTES;
    if (o.dir) this.load(o.dir);
    this.purge();
  }

  get size(): number {
    return this.entries.size;
  }

  /** Hide pending deletions from previews and from every send path. */
  block(ids: readonly string[]) {
    for (const id of ids) if (this.entries.has(id)) this.blocked.add(id);
  }

  isBlocked(id: string) {
    return this.blocked.has(id);
  }

  private available(id: string) {
    return this.blocked.has(id) ? undefined : this.entries.get(id);
  }

  private file(id: string): string {
    return join(this.o.dir!, `${id}.bin`);
  }

  private load(dir: string) {
    let raw: string;
    try {
      raw = readFileSync(join(dir, "index.json"), "utf8");
    } catch {
      return;
    }
    if (raw.length > MAX_INDEX_BYTES) return;
    try {
      const j = JSON.parse(raw);
      if (!j || j.v !== 1 || !Array.isArray(j.entries)) return;
      for (const e of j.entries.slice(-this.max)) {
        if (!e || typeof e !== "object") continue;
        const { owner, received, next, ready, createdAt, expiresAt, draftId, sent, ...info } = e as Record<string, unknown>;
        const i = parse(uploadInfo, info);
        const nums = [received, next, createdAt, expiresAt].every((t) => Number.isSafeInteger(t) && (t as number) >= 0);
        if (!i.ok || !nums || !parse(uploadOwner, owner).ok || typeof ready !== "boolean" || (draftId !== undefined && typeof draftId !== "string")) continue;
        this.entries.set(i.value.uploadId, { ...i.value, owner: owner as string, received: received as number, next: next as number, ready, createdAt: createdAt as number, expiresAt: expiresAt as number, ...(draftId ? { draftId: draftId as string } : {}), ...(sent === true ? { sent } : {}) });
      }
    } catch {
      // An unreadable index is ignored (and replaced on the next write); purge() removes the orphaned files.
    }
  }

  private save() {
    if (!this.o.dir) return;
    writeAtomic(join(this.o.dir, "index.json"), JSON.stringify({ v: 1, entries: [...this.entries.values()] }));
  }

  private saveQuietly() {
    try {
      this.save();
    } catch {}
  }

  private removeFile(id: string) {
    this.memory.delete(id);
    if (this.o.dir) rmSync(this.file(id), { force: true });
  }

  /** One that cannot be removed now names no entry any more: a later purge() tries again. Nothing else waits or fails for it. */
  private tryRemoveFile(id: string) {
    try {
      this.removeFile(id);
    } catch {}
  }

  /** Forget what expired, what lost its draft, and files no entry names. True when something went. */
  purge(): boolean {
    const now = this.now();
    let changed = false;
    for (const [id, e] of this.entries) {
      const orphan = e.draftId !== undefined && !heldByApproval(e.draftId) && this.o.draftAlive !== undefined && !this.o.draftAlive(e.draftId);
      if (now >= e.expiresAt || orphan) {
        this.entries.delete(id);
        this.tryRemoveFile(id);
        changed = true;
      }
    }
    if (this.o.dir && existsSync(this.o.dir)) {
      for (const name of readdirSync(this.o.dir)) {
        const m = /^(upl_[A-Za-z0-9_-]+)\.bin$/.exec(name);
        if (m && !this.entries.has(m[1]!)) this.tryRemoveFile(m[1]!);
      }
    }
    if (changed) this.saveQuietly();
    return changed;
  }

  private held(): number {
    return [...this.entries.values()].reduce((n, e) => n + e.size, 0);
  }

  /** A chat message took it. It stays until its time runs out: the same send, asked again after a lost answer, names it again. */
  sent(id: string) {
    const e = this.entries.get(id);
    if (e) e.sent = true;
    this.saveQuietly();
  }

  /** upload_store_begin: a new, empty upload. */
  begin(p: { uploadId: string; owner: string; fileName: string; mimeType: string; size: number }): void {
    this.purge();
    if (this.entries.has(p.uploadId) || this.blocked.has(p.uploadId)) throw refuse("CONFLICT", "This upload exists already.");
    // One a chat message has taken stays only for the same send asked again: it gives way first, the oldest before the others.
    const full = () => this.entries.size >= this.max || this.held() + p.size > this.maxBytes;
    const sent = [...this.entries.values()].filter((e) => e.sent);
    while (full() && sent.length) this.delete([sent.shift()!.uploadId]);
    if (this.entries.size >= this.max) throw refuse("TOO_LARGE", "Too many files are waiting to be sent from this computer. Send or discard some first.");
    if (this.held() + p.size > this.maxBytes) throw refuse("TOO_LARGE", "The files waiting to be sent from this computer are too large together. Send or discard some first.");
    const now = this.now();
    const e: Entry = { uploadId: p.uploadId, fileName: p.fileName, mimeType: p.mimeType, size: p.size, owner: p.owner, received: 0, next: 0, ready: false, createdAt: now, expiresAt: now + this.ttl };
    if (this.o.dir) {
      mkdirSync(this.o.dir, { recursive: true, mode: 0o700 });
      closeSync(openSync(this.file(p.uploadId), "w", 0o600));
    } else this.memory.set(p.uploadId, []);
    this.entries.set(p.uploadId, e);
    try {
      this.save();
    } catch (err) {
      this.entries.delete(p.uploadId);
      this.removeFile(p.uploadId);
      throw err;
    }
  }

  /** upload_store_chunk: the next piece, in order, never past the declared size. */
  chunk(p: { uploadId: string; owner: string; index: number; data: string }): { received: number } {
    const e = this.available(p.uploadId);
    if (!e || e.owner !== p.owner || this.now() >= e.expiresAt) throw refuse("NOT_FOUND", "No such upload in progress on this computer.");
    if (e.ready) throw refuse("CONFLICT", "This upload is finished already.");
    if (p.index !== e.next) throw refuse("BAD_PARAMS", `Send the chunks in order: chunk ${e.next} is next.`);
    const bytes = decodeBase64(p.data);
    if (e.received + bytes.length > e.size) throw refuse("TOO_LARGE", "More bytes than the size given at upload_begin.");
    if (this.o.dir) {
      const fd = openSync(this.file(p.uploadId), "a", 0o600);
      try {
        writeSync(fd, bytes);
      } finally {
        closeSync(fd);
      }
    } else this.memory.get(p.uploadId)!.push(bytes);
    e.received += bytes.length;
    e.next++;
    this.saveQuietly();
    return { received: e.received };
  }

  /** upload_store_commit: every byte is here; the upload may be sent or put on a draft. */
  commit(p: { uploadId: string; owner: string }): UploadInfo {
    const e = this.available(p.uploadId);
    if (!e || e.owner !== p.owner || this.now() >= e.expiresAt) throw refuse("NOT_FOUND", "No such upload on this computer.");
    if (e.received !== e.size) throw refuse("BAD_PARAMS", `Bytes are missing: ${e.received} of ${e.size} arrived.`);
    if (!e.ready) {
      e.ready = true;
      this.save();
    }
    return infoOf(e);
  }

  /** A finished upload's name, type and size (null when it is not here). */
  info(id: string): UploadInfo | null {
    const e = this.available(id);
    return e && e.ready && this.now() < e.expiresAt ? infoOf(e) : null;
  }

  /** The agent's request (or approval) whose file this is; undefined: the owner's own, or not here. */
  requestOf(id: string): string | undefined {
    return this.available(id)?.draftId;
  }

  /** A finished upload with its bytes, to send it. Throws NOT_FOUND when it is gone. */
  read(id: string): UploadInfo & { bytes: Uint8Array } {
    const e = this.available(id);
    if (!e || !e.ready || this.now() >= e.expiresAt) throw refuse("NOT_FOUND", GONE);
    let bytes: Uint8Array;
    if (this.o.dir) {
      try {
        bytes = new Uint8Array(readFileSync(this.file(id)));
      } catch {
        throw refuse("NOT_FOUND", GONE);
      }
    } else {
      const parts = this.memory.get(id) ?? [];
      bytes = new Uint8Array(e.received);
      let off = 0;
      for (const b of parts) bytes.set(b, off), (off += b.length);
    }
    if (bytes.length !== e.size) throw refuse("NOT_FOUND", GONE);
    return { ...infoOf(e), bytes };
  }

  /**
   * upload_store_read: a finished upload's bytes as a stream, for the owner's preview. The caller's own
   * upload or one on a draft (an agent's file the owner was given): never an agent's file not yet on one,
   * and the same answer for all that is not here. Read from disk as asked, one piece at a time; a file
   * deleted meanwhile still reads to its end, as it was when asked for.
   */
  open(id: string, owner: string): { info: UploadInfo; body: ReadableStream<Uint8Array>; cancel(): void } {
    this.purge();
    const e = this.available(id);
    if (!e || !e.ready || this.now() >= e.expiresAt || (e.owner !== owner && e.draftId === undefined)) throw refuse("NOT_FOUND", GONE);
    if (!this.o.dir) {
      const parts = [...(this.memory.get(id) ?? [])];
      if (parts.reduce((n, b) => n + b.length, 0) !== e.size) throw refuse("NOT_FOUND", GONE);
      const body = new ReadableStream<Uint8Array>({
        pull(c) {
          const b = parts.shift();
          if (b) c.enqueue(b);
          else c.close();
        },
      });
      return { info: infoOf(e), body, cancel: () => void body.cancel().catch(() => {}) };
    }
    let fd: number | null;
    try {
      fd = openSync(this.file(id), "r");
      if (fstatSync(fd).size !== e.size) {
        closeSync(fd);
        throw new Error("size");
      }
    } catch {
      throw refuse("NOT_FOUND", GONE);
    }
    const shut = () => {
      if (fd !== null) closeSync(fd);
      fd = null;
    };
    const body = new ReadableStream<Uint8Array>({
      pull(c) {
        if (fd === null) return c.close();
        const buf = new Uint8Array(UPLOAD_CHUNK_BYTES);
        let n: number;
        try {
          n = readSync(fd, buf, 0, buf.length, null);
        } catch (err) {
          shut();
          throw err;
        }
        if (n > 0) c.enqueue(buf.subarray(0, n));
        else (shut(), c.close());
      },
      cancel: shut,
    });
    return { info: infoOf(e), body, cancel: () => void body.cancel().catch(shut) };
  }

  /**
   * Put a finished upload on a draft (or an agent's approval, an apr_ id): only its owner's (an agent attaches only what
   * it uploaded), not on another draft or approval. It then lives as long as that (DRAFT_KEEP_MS after `draftCreatedAt`).
   */
  claim(id: string, owner: string, requestId: string, draftCreatedAt: number): boolean {
    const e = this.available(id);
    if (!e || !e.ready || e.owner !== owner || this.now() >= e.expiresAt || (e.draftId !== undefined && e.draftId !== requestId)) return false;
    e.draftId = requestId;
    e.expiresAt = Math.max(e.expiresAt, draftCreatedAt + DRAFT_KEEP_MS);
    this.save();
    return true;
  }

  /** A delayed release applies only to the approval that still holds this file. */
  releaseApproval(id: string, approvalId: string): number {
    const entry = this.entries.get(id);
    if (!entry || !heldByApproval(approvalId) || entry.draftId !== approvalId) return 0;
    this.block([id]);
    try {
      return this.delete([id]);
    } catch (error) {
      // The bytes may be gone but the index write failed. Keep the blocked
      // claim so the matching retry can finish, even if another release arrives.
      this.entries.set(id, entry);
      throw error;
    }
  }

  /** Forget uploads (sent, or their draft was handled); how many were here. */
  delete(ids: readonly string[]): number {
    const blocked = new Set(ids.filter((id) => this.blocked.has(id)));
    // Keep the index entries until every blocked file has been unlinked. Other
    // writes and restarts must not lose track of files that failed to unlink.
    for (const id of blocked) if (this.entries.has(id)) this.removeFile(id);
    let n = 0;
    for (const id of new Set(ids)) {
      if (!this.entries.delete(id)) continue;
      // An email that went must not answer as failed because its file cannot be removed.
      if (!blocked.has(id)) this.tryRemoveFile(id);
      n++;
    }
    if (blocked.size) {
      // Retry a failed index write even when the bytes have already been removed.
      this.save();
      for (const id of blocked) this.blocked.delete(id);
    } else if (n) this.saveQuietly();
    return n;
  }

  /** discard_upload: the owner removed a file from the composer. One on a draft stays with the draft. */
  discard(id: string): boolean {
    const e = this.available(id);
    if (!e || e.draftId !== undefined) return false;
    return this.delete([id]) === 1;
  }
}

function infoOf(e: Entry): UploadInfo {
  return { uploadId: e.uploadId, fileName: e.fileName, mimeType: e.mimeType, size: e.size };
}
