// Task #612: what this computer knows of each Gmail draft it saves and sends, so that a save Gmail applies late changes nothing
// in the email that goes.
//
//   - Gmail may apply a save long after nobody waits for it any more (its answer lost, this computer restarted): neither time
//     nor a later save says that it will not. A save and a send carry the whole email but the files the draft has already, so
//     those are what such a save can still change: the files it had then are back on the draft.
//   - Kept for each draft: the version a page was told about last (by a save's answer, or a read), which is what a page's
//     changes and its Send are about, and the saves Gmail never answered, each by the files it puts on the draft. Written down
//     before a save goes, crossed out by a definite answer; the draft's end (sent, deleted) ends them all.
//   - Its saves and its send go one at a time (turn). Whoever waited too long, or was cancelled, never goes.
//
// On disk: hashes (of the account and the draft's id, of each file's name, type and size, of its bytes) and Gmail's own message
// ids. Never an address, a name, a word or a file.
import { readFileSync } from "node:fs";
import { MAIL_DRAFT_TURN_WAIT_MS } from "@j-inbox/protocol";
import { writeAtomic } from "../config.ts";
import { hashKey } from "../idempotency.ts";

/** A version of a draft: its message's id in Gmail, and its files in order, each `<its ref>:<sha256 of its bytes>` (`<its ref>:`: its bytes were not read). */
export type DraftCopy = { id: string; files: string[] };

type Kept = {
  told?: DraftCopy;
  /** The files of each save never answered (or on its way): from before the version told, and since. */
  before: string[][];
  since: string[][];
  /** A send was never answered: it may have gone. */
  sent?: true;
  /** A version a page read that is an old save's, landed late: that page shows it, another may still show the one told. */
  doubt?: string;
};

/** Drafts kept at most (the oldest go first, those with nothing unanswered before the others), and file lists of one draft's unanswered saves. */
const DRAFTS_KEPT = 500;
const LISTS_KEPT = 20;

export const refOf = (print: string) => print.slice(0, print.indexOf(":"));
const bytesOf = (print: string) => print.slice(print.indexOf(":") + 1);
const same = (a: readonly string[], b: readonly string[]) => a.join("\n") === b.join("\n");
const sameRefs = (a: readonly string[], b: readonly string[]) => same(a.map(refOf), b.map(refOf));
const isFiles = (v: unknown): v is string[] => Array.isArray(v) && v.length <= 200 && v.every((f) => typeof f === "string" && /^mf_[A-Za-z0-9_-]{20}:(?:[0-9a-f]{64})?$/.test(f));
const isID = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9]{1,64}$/.test(v);

export class DraftCopies {
  private readonly drafts = new Map<string, Kept>();
  private readonly lines = new Map<string, Promise<void>>();

  constructor(private readonly o: { path?: string; waitMs?: number } = {}) {
    if (o.path) this.load(o.path);
  }

  static key(email: string, draftId: string): string {
    return hashKey(`${email.toLowerCase()}\u0000${draftId}`);
  }

  /** `run` once every earlier turn of this draft is over; null: that took too long, or `signal` was aborted, and `run` never runs. */
  async turn<T>(key: string, signal: AbortSignal | undefined, run: () => Promise<T>): Promise<T | null> {
    const before = this.lines.get(key);
    let over!: () => void;
    const mine = new Promise<void>((r) => (over = r));
    const line = (before ?? Promise.resolve()).then(() => mine);
    this.lines.set(key, line);
    void line.then(() => {
      if (this.lines.get(key) === line) this.lines.delete(key);
    });
    try {
      return !before || (await this.within(before, signal)) ? await run() : null;
    } finally {
      over();
    }
  }

  private within(p: Promise<void>, signal: AbortSignal | undefined): Promise<boolean> {
    return new Promise((resolve) => {
      const end = (came: boolean) => {
        clearTimeout(timer);
        signal?.removeEventListener("abort", gaveUp);
        resolve(came);
      };
      const gaveUp = () => end(false);
      const timer = setTimeout(gaveUp, this.o.waitMs ?? MAIL_DRAFT_TURN_WAIT_MS);
      if (signal?.aborted) return gaveUp();
      signal?.addEventListener("abort", gaveUp, { once: true });
      void p.then(() => end(true));
    });
  }

  /** The version last told; null: none known here. */
  told(key: string): DraftCopy | null {
    return this.drafts.get(key)?.told ?? null;
  }

  /** A save or a send of it is on its way. */
  busy(key: string): boolean {
    return this.lines.has(key);
  }

  maybeSent(key: string): boolean {
    return this.drafts.get(key)?.sent === true;
  }

  /** Version `id` may be an unanswered save's, not the one a page's changes are about: only its files can say (basis). `unsettled`: the cloud says that one was never answered (this computer may not know of it). */
  late(key: string, id: string, unsettled: boolean): boolean {
    const k = this.drafts.get(key);
    return (unsettled || !!k?.before.length || !!k?.since.length) && k?.told?.id !== id;
  }

  /**
   * What a save or a send builds on when the draft is `late` now: `now` (its files are the ones told, or those and more that
   * no unanswered save had: added in Gmail), "told" (an unanswered save put them there: the files are the ones told, by it),
   * or null: this computer cannot say, and nothing may go.
   */
  basis(key: string, now: DraftCopy, unsettled: boolean): "now" | "told" | null {
    const k = this.drafts.get(key);
    if (!k?.told || k.doubt === now.id) return null;
    const { told } = k;
    if (same(told.files, now.files)) return "now";
    const open = [...k.before, ...k.since];
    if (open.some((w) => same(w, now.files))) return "told";
    // Unsettled: there may be an unanswered save that this computer never knew of.
    const added = now.files.filter((f) => !told.files.includes(f));
    return !unsettled && told.files.every((f) => now.files.includes(f)) && !added.some((f) => open.some((w) => w.some((x) => bytesOf(x) === bytesOf(f)))) ? "now" : null;
  }

  /**
   * A save (the files it leaves on the draft) or a send goes to Gmail now, over `base`. Written down first: throws when it
   * cannot be, and then nothing may go. Returns what to call with a definite answer, which crosses it out: with the draft as
   * it is now for a save that went through (throws when that cannot be written down: then it is as good as unanswered),
   * without for a refusal.
   */
  begin(key: string, base: DraftCopy, write: string[] | "send"): (copy?: DraftCopy) => void {
    const had = this.drafts.get(key);
    const k = this.toldNow(had, base);
    // The same files as one that is open already: that one stays, whatever comes of this.
    const one = write !== "send" && !k.since.some((w) => same(w, write)) ? write : null;
    if (one) k.since = [...k.since, one].slice(-LISTS_KEPT);
    if (write === "send") k.sent = true;
    this.set(key, k, had);
    return (copy) => {
      const at = this.drafts.get(key);
      if (!at) return;
      const left = { ...at, before: at.before.filter((w) => w !== one), since: at.since.filter((w) => w !== one) };
      if (write === "send" && !had?.sent) delete left.sent;
      // Not written down, a refused one is only one unanswered save too many after a restart.
      this.set(key, copy ? this.toldNow(left, copy) : left, at, !copy);
    };
  }

  /** A page was told this version (a first save's answer, a read). Throws when that cannot be written down while a save is unanswered. */
  tell(key: string, copy: DraftCopy): void {
    const had = this.drafts.get(key);
    const k = this.toldNow(had, copy);
    this.set(key, k, had, !k.before.length);
  }

  /**
   * A page read the draft (its files by their refs alone: no bytes are fetched for that). `was`: the version told when the
   * read was asked for; a save that came between says it better. Throws as `tell` does.
   */
  read(key: string, was: DraftCopy | null, id: string, fileRefs: readonly string[]): void {
    const k = this.drafts.get(key);
    if (this.told(key) !== was || k?.told?.id === id || this.lines.has(key)) return;
    const files = fileRefs.map((r) => `${r}:`);
    if (k?.told && k.before.length + k.since.length) {
      if (sameRefs(k.told.files, files)) return;
      // Its files are an older save's than the version told: which of the two the page's form shows is not known here.
      if (k.before.some((w) => sameRefs(w, files)) && !k.since.some((w) => sameRefs(w, files))) return this.set(key, { ...k, doubt: id }, k);
    }
    this.tell(key, { id, files });
  }

  /** The draft is no longer in Gmail: nothing on its way finds it. A send with no answer may be why, and that stays known. */
  gone(key: string): void {
    if (!this.maybeSent(key)) this.end(key);
  }

  /** Sent, or deleted; or their account was removed from this computer. */
  end(...keys: string[]): void {
    if (keys.filter((key) => this.drafts.delete(key)).length) this.saveQuietly();
  }

  /** `k` with `copy` as the version told: every unanswered save is from before it. */
  private toldNow(k: Kept | undefined, copy: DraftCopy): Kept {
    if (k?.told?.id === copy.id) return { ...k, told: copy };
    const before = [...(k?.before ?? []), ...(k?.since ?? [])];
    return { told: copy, before: before.filter((w, i) => !before.slice(i + 1).some((x) => same(x, w))).slice(-LISTS_KEPT), since: [], ...(k?.sent ? { sent: true as const } : {}) };
  }

  private set(key: string, k: Kept, had: Kept | undefined, quietly = false): void {
    this.drafts.delete(key);
    const out = this.drafts.size < DRAFTS_KEPT ? undefined : this.oldest();
    if (out) this.drafts.delete(out[0]);
    this.drafts.set(key, k);
    try {
      this.save();
    } catch (e) {
      if (quietly) return;
      this.drafts.delete(key);
      if (had) this.drafts.set(key, had);
      if (out) this.drafts.set(...out);
      throw e;
    }
  }

  /** The draft to forget first: the one longest untouched, of those with nothing unanswered while there are any. */
  private oldest(): [string, Kept] | undefined {
    const all = [...this.drafts];
    return all.find(([, k]) => !k.before.length && !k.since.length && !k.sent) ?? all[0];
  }

  private load(path: string): void {
    try {
      const j = JSON.parse(readFileSync(path, "utf8"));
      if (j?.v !== 1 || !Array.isArray(j.drafts)) return;
      for (const e of j.drafts.slice(-DRAFTS_KEPT)) {
        const { key, told, before, since, sent, doubt } = (e ?? {}) as Record<string, any>;
        if (typeof key !== "string" || !/^[0-9a-f]{64}$/.test(key) || ![before, since].every((l) => Array.isArray(l) && l.length <= LISTS_KEPT && l.every(isFiles))) continue;
        this.drafts.set(key, { before, since, ...(isID(told?.id) && isFiles(told.files) ? { told: { id: told.id, files: told.files } } : {}), ...(sent === true ? { sent } : {}), ...(isID(doubt) ? { doubt } : {}) });
      }
    } catch {
      // None yet, or unreadable: as a computer that knows none of its drafts (the cloud still says which have an unanswered save).
    }
  }

  private save(): void {
    if (this.o.path) writeAtomic(this.o.path, JSON.stringify({ v: 1, drafts: [...this.drafts].map(([key, k]) => ({ key, ...k })) }));
  }

  /** Where the disk may lag behind: after a restart it then knows of more unanswered writes than there are, never of fewer. */
  private saveQuietly(): void {
    try {
      this.save();
    } catch {
      // Kept in memory.
    }
  }
}
