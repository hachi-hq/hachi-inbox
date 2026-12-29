// The request store (file drafts.json) (protocol drafts.ts, delegations.ts). For "ask an agent to
// draft a reply" it keeps a copy of the instruction and the agent's draft (drq_ ids), which the cloud
// keeps sealed too and reads from its own copy; this one makes the Gmail Drafts mirror and holds the
// draft's file. For "delegate to an agent as a Raft task" it keeps the instruction, which stays on this
// computer only (dlg_ ids): the cloud keeps that request's metadata and asks
// for it with the cloud-only draft_store_* actions when the owner's page or the agent needs it. One JSON file, mode 0600 in a 0700 directory, written
// atomically on every change; bounded in count and size; a request is forgotten when the cloud says
// it was handled, or DRAFT_KEEP_MS (7 days) after it was made, whatever happened.
import { readFileSync } from "node:fs";
import { DRAFT_KEEP_MS, parse, storedDraft, uploadID, type StoredDraft } from "@j-inbox/protocol";
import { writeAtomic } from "./config.ts";
import { parseCopyPuts, type CopyPuts } from "./gmail/mirror-copy.ts";

/**
 * attachmentId: the upload (uploads.ts) the agent attached to its draft; its name and size live in the upload store.
 * Task #356: a Gmail thread's draft's mirror in Gmail's Drafts (gmail/mirror.ts): its id (mailDraftId) and when it was made
 * or last brought up to date (mailMirroredAt), or where it went (mailDraft: sent, gone).
 * mailPuts (task #610): what was put on that Gmail draft from here, as hashes (gmail/mirror-copy.ts). In the file it is under
 * `mirrors`, beside the entries: a version before it reads the entries as they were, and drops it.
 */
type Entry = Omit<StoredDraft, "attachment"> & { createdAt: number; deadline: number; updatedAt: number; attachmentId?: string; mailMirroredAt?: number; mailPuts?: CopyPuts };

/** Task #356: a draft's mirror in Gmail's Drafts, as the store keeps it. */
export type MirrorInfo = { requestId: string; chatID: string; text?: string; attachmentId?: string; mailDraftId?: string; mailMirroredAt?: number; mailPuts?: CopyPuts; mailDraft?: "kept" | "sent" | "gone" };

/** The cloud keeps at most MAX_ACTIVE_DRAFTS (50) drafts and MAX_ACTIVE_DELEGATIONS (50) delegations open; room for those and some that were not purged yet. */
const MAX_ENTRIES = 200;
const MAX_FILE_BYTES = 8 * 1024 * 1024;

export class DraftStoreError extends Error {}

export class DraftStore {
  private entries = new Map<string, Entry>();
  private readonly now: () => number;
  private readonly max: number;
  private readonly keepMs: number;

  constructor(private readonly o: { path?: string; now?: () => number; max?: number; keepMs?: number } = {}) {
    this.now = o.now ?? Date.now;
    this.max = o.max ?? MAX_ENTRIES;
    this.keepMs = o.keepMs ?? DRAFT_KEEP_MS;
    if (o.path) this.load(o.path);
    if (this.purge()) this.saveQuietly();
  }

  get size(): number {
    return this.entries.size;
  }

  private load(path: string) {
    let raw: string;
    try {
      raw = readFileSync(path, "utf8");
    } catch {
      return;
    }
    if (raw.length > MAX_FILE_BYTES) return;
    try {
      const j = JSON.parse(raw);
      if (!j || j.v !== 1 || !Array.isArray(j.entries)) return;
      const mirrors = (j.mirrors ?? {}) as Record<string, unknown>;
      for (const e of j.entries.slice(-this.max)) {
        if (!e || typeof e !== "object") continue;
        const { createdAt, deadline, updatedAt, attachmentId, mailMirroredAt, ...rest } = e as Record<string, unknown>;
        const d = parse(storedDraft, rest);
        if (!d.ok || d.value.attachment || ![createdAt, deadline, updatedAt].every((t) => Number.isSafeInteger(t) && (t as number) >= 0)) continue;
        if (attachmentId !== undefined && !parse(uploadID, attachmentId).ok) continue;
        const mailPuts = parseCopyPuts(mirrors[d.value.requestId]);
        this.entries.set(d.value.requestId, { ...d.value, ...(mailPuts ? { mailPuts } : {}), createdAt: createdAt as number, deadline: deadline as number, updatedAt: updatedAt as number, ...(attachmentId ? { attachmentId: attachmentId as string } : {}), ...(Number.isSafeInteger(mailMirroredAt) ? { mailMirroredAt: mailMirroredAt as number } : {}) });
      }
    } catch {
      // An unreadable file is ignored (and replaced on the next write): the cloud then sees the requests as gone.
    }
  }

  /** Task #356: told of the mirrors of requests the store forgets by itself (too old, over the cap), so their Gmail drafts go too. */
  onForget?: (gone: MirrorInfo[]) => void;

  /** Forget what is too old, then the oldest beyond the cap. True when something went. */
  private purge(): boolean {
    const now = this.now();
    let changed = false;
    const mirrored: MirrorInfo[] = [];
    const drop = (id: string) => {
      const e = this.entries.get(id);
      if (e?.mailDraftId) mirrored.push(this.mirrorInfo(e));
      this.entries.delete(id);
      changed = true;
    };
    for (const [id, e] of this.entries) if (now - e.createdAt >= this.keepMs) drop(id);
    for (const id of this.entries.keys()) {
      if (this.entries.size <= this.max) break;
      drop(id);
    }
    if (mirrored.length) this.onForget?.(mirrored);
    return changed;
  }

  private mirrorInfo(e: Entry): MirrorInfo {
    return { requestId: e.requestId, chatID: e.chatID, ...(e.text !== undefined ? { text: e.text } : {}), ...(e.attachmentId ? { attachmentId: e.attachmentId } : {}), ...(e.mailDraftId ? { mailDraftId: e.mailDraftId } : {}), ...(e.mailMirroredAt !== undefined ? { mailMirroredAt: e.mailMirroredAt } : {}), ...(e.mailPuts ? { mailPuts: e.mailPuts } : {}), ...(e.mailDraft ? { mailDraft: e.mailDraft } : {}) };
  }

  /** Task #356: a request's draft and its mirror in Gmail's Drafts (null: not here). */
  mirrorOf(requestId: string): MirrorInfo | null {
    const e = this.entries.get(requestId);
    return e && this.has(requestId) ? this.mirrorInfo(e) : null;
  }

  /** Task #356 review: the request whose mirror in Gmail's Drafts this draft is (null: none here, so the owner's own). */
  requestOfMirror(draftId: string): string | null {
    for (const e of this.entries.values()) if (e.mailDraftId === draftId && this.has(e.requestId)) return e.requestId;
    return null;
  }

  /** Task #356: the mirrors of these requests (those that have one). */
  mirrorsOf(ids: readonly string[]): MirrorInfo[] {
    return [...new Set(ids)].map((id) => this.entries.get(id)).filter((e): e is Entry => !!e?.mailDraftId).map((e) => this.mirrorInfo(e));
  }

  /** Task #356: where a request's mirror is now (its id and time, or where it went). false: no such request here. Saved quietly: a lost write only asks Gmail again. */
  setMirror(requestId: string, m: { mailDraftId: string; mailMirroredAt: number; mailPuts: CopyPuts } | { mailDraft: "sent" | "gone" }): boolean {
    const e = this.entries.get(requestId);
    if (!e) return false;
    if ("mailDraftId" in m) {
      e.mailDraftId = m.mailDraftId;
      e.mailMirroredAt = m.mailMirroredAt;
      e.mailPuts = m.mailPuts;
      delete e.mailDraft;
    } else {
      delete e.mailDraftId;
      delete e.mailPuts;
      e.mailDraft = m.mailDraft;
    }
    this.saveQuietly();
    return true;
  }

  /** Task #610: what may be on this draft in Gmail from here. Throws if it cannot be written (then it is as it was). */
  setMailPuts(requestId: string, draftId: string, puts: CopyPuts): void {
    const e = this.entries.get(requestId);
    if (e?.mailDraftId !== draftId) return;
    const before = e.mailPuts;
    e.mailPuts = puts;
    try {
      this.save();
    } catch (err) {
      if (before) e.mailPuts = before;
      else delete e.mailPuts;
      throw err;
    }
  }

  private save() {
    if (!this.o.path) return;
    const mirrors: Record<string, CopyPuts> = {};
    const entries = [...this.entries.values()].map(({ mailPuts, ...e }) => {
      if (mailPuts) mirrors[e.requestId] = mailPuts;
      return e;
    });
    const text = JSON.stringify({ v: 1, entries, ...(Object.keys(mirrors).length ? { mirrors } : {}) });
    if (text.length > MAX_FILE_BYTES) throw new DraftStoreError("draft store too large");
    writeAtomic(this.o.path, text);
  }

  private saveQuietly() {
    try {
      this.save();
    } catch {}
  }

  /** Keep a request's instruction (a draft's or a delegation's; a request asked again replaces it). Throws if it cannot be written. */
  put(p: { requestId: string; chatID: string; instruction: string; deadline: string }): void {
    const now = this.now();
    const before = this.entries.get(p.requestId);
    this.entries.delete(p.requestId);
    // Task #356: a request asked again keeps its mirror in Gmail's Drafts (its next draft brings it up to date).
    const mirror = before?.mailDraftId && before.chatID === p.chatID ? { mailDraftId: before.mailDraftId, ...(before.mailMirroredAt !== undefined ? { mailMirroredAt: before.mailMirroredAt } : {}), ...(before.mailPuts ? { mailPuts: before.mailPuts } : {}) } : {};
    this.entries.set(p.requestId, { requestId: p.requestId, chatID: p.chatID, instruction: p.instruction, createdAt: before?.createdAt ?? now, deadline: Date.parse(p.deadline) || now, updatedAt: now, ...mirror });
    this.purge();
    try {
      this.save();
    } catch (e) {
      if (before) this.entries.set(p.requestId, before);
      else this.entries.delete(p.requestId);
      throw e;
    }
  }

  /** The requests that are here, in the order asked. */
  get(ids: readonly string[]): StoredDraft[] {
    if (this.purge()) this.saveQuietly();
    const out: StoredDraft[] = [];
    for (const id of new Set(ids)) {
      const e = this.entries.get(id);
      if (e) out.push(e.text === undefined ? { requestId: e.requestId, chatID: e.chatID, instruction: e.instruction } : { requestId: e.requestId, chatID: e.chatID, instruction: e.instruction, text: e.text });
    }
    return out;
  }

  requestsWhere(matches: (chatID: string) => boolean): string[] {
    return [...this.entries.values()].filter((e) => matches(e.chatID)).map((e) => e.requestId);
  }

  /** The uploads these requests carry (to forget them with the requests). */
  attachmentsOf(ids: readonly string[]): string[] {
    const out: string[] = [];
    for (const id of new Set(ids)) {
      const a = this.entries.get(id)?.attachmentId;
      if (a) out.push(a);
    }
    return out;
  }

  /** Is this request here (and not too old)? */
  has(requestId: string): boolean {
    const e = this.entries.get(requestId);
    return !!e && this.now() - e.createdAt < this.keepMs;
  }

  /** When the request was made (the upload store keeps a draft's file as long as the draft). */
  createdAt(requestId: string): number | null {
    return this.entries.get(requestId)?.createdAt ?? null;
  }

  /** The upload a draft carries, if any. */
  attachmentOf(requestId: string): string | undefined {
    return this.entries.get(requestId)?.attachmentId;
  }

  /** Keep the agent's draft (and the upload it attached, or none). false: no such draft request here (a delegation has no draft). Throws if it cannot be written. */
  setText(requestId: string, text: string, attachmentId?: string): boolean {
    this.purge();
    const e = this.entries.get(requestId);
    if (!e || !requestId.startsWith("drq_")) return false;
    const before = { ...e };
    e.text = text;
    if (attachmentId) e.attachmentId = attachmentId;
    else delete e.attachmentId;
    e.updatedAt = this.now();
    try {
      this.save();
    } catch (err) {
      this.entries.set(requestId, before);
      throw err;
    }
    return true;
  }

  /** Forget requests; how many were here. */
  delete(ids: readonly string[], retainOnFailure?: (chatID: string) => boolean): number {
    const retry: Entry[] = [];
    let n = 0;
    for (const id of new Set(ids)) {
      const entry = this.entries.get(id);
      if (!entry) continue;
      if (retainOnFailure?.(entry.chatID)) retry.push(entry);
      this.entries.delete(id);
      n++;
    }
    if (n || this.purge()) {
      try {
        this.save();
      } catch (e) {
        // A pending mailbox purge needs the same request IDs to retry its disk write.
        for (const entry of retry) this.entries.set(entry.requestId, entry);
        throw e;
      }
    }
    return n;
  }
}
