// Tasks #605 and #633: a file on a Gmail draft is that file for as long as it is there, whatever its name.
//
//   - A page takes a file off by its ref. Refs were made from a file's name, type and size: two alike files changed places, and
//     a file put on in Gmail in another's place was taken off in its stead.
//   - A ref is now made from the version of the draft (Gmail's message id) the file was first seen in and its place there, and
//     says nothing about the file. The computer writes the whole email with every save, so it knows which file went where and
//     the ref goes along. On a version somebody else made a file is the same one only with the same name, type, size and bytes.
//   - What cannot be told is said so (settle: `unsure`), and nothing comes off for it.
//   - gmail-drafts.json (draft-copies.ts) keeps the refs of before, so a Hachi Bridge put back to an earlier version reads it.
//
// On disk (gmail-draft-files.json): hashes (of the account and the draft's id, of each file's name, type and size, of its bytes),
// Gmail's own message ids, and the id of the agent's request a file came with. Never an address, a name, a word or a file; and
// nothing of it leaves this computer but the refs and those request ids. A disk that cannot be written costs only this: after a
// restart files count as not known, until the page has read the draft again.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { MAIL_FILE_REF_2 } from "@j-inbox/protocol";
import { writeAtomic } from "../config.ts";
import { hashKey } from "../idempotency.ts";

/** A file: its ref, its name, type and size as a hash (`kind`: protocol mailFileRefOf), the SHA-256 of its bytes once they were read, and the agent's request it came with. */
export type FileMark = { ref: string; kind: string; sha?: string; source?: string };
/** A file as a version of a draft has it. */
export type FileSeen = { kind?: string; sha?: string; source?: string };

type Kept = {
  account: string;
  /** The version whose files `files` are, by place. */
  version: string;
  files: FileMark[];
  /** Files that were on the draft before (the newest last): another window may still show them. */
  past: FileMark[];
};

const DRAFTS_KEPT = 500;
const PAST_KEPT = 20;
const FILES_KEPT = 200;

const isHash = (v: unknown): v is string => typeof v === "string" && /^[0-9a-f]{64}$/.test(v);
const isSource = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(v);
const isMark = (v: any): v is FileMark =>
  !!v && typeof v === "object" && typeof v.ref === "string" && MAIL_FILE_REF_2.test(v.ref) && typeof v.kind === "string" && /^mf_[A-Za-z0-9_-]{20}$/.test(v.kind) && (v.sha === undefined || isHash(v.sha)) && (v.source === undefined || isSource(v.source));
const marksOf = (v: unknown, most: number): FileMark[] | null =>
  Array.isArray(v) && v.length <= most && v.every(isMark) ? v.map(({ ref, kind, sha, source }) => ({ ref, kind, ...(sha ? { sha } : {}), ...(source ? { source } : {}) })) : null;

export class DraftFiles {
  private readonly drafts = new Map<string, Kept>();

  /** `path`: gmail-draft-files.json (omit in tests for memory only). Drafts by their key in draft-copies.ts (DraftCopies.key). */
  constructor(private readonly o: { path?: string } = {}) {
    if (o.path) this.load(o.path);
  }

  /** The ref of the file at `place` of a version nobody knew it from before. */
  private static ref(key: string, version: string, place: number): string {
    return `mf_2_${createHash("sha256").update(`${key}\u0000${version}\u0000${place}`).digest("base64url").slice(0, 27)}`;
  }

  /** The version last known here. */
  version(key: string): string | null {
    return this.drafts.get(key)?.version ?? null;
  }

  /**
   * The places in a version of the files `refs` name, where the version itself says so, and the refs it does not (`settle`).
   * `old`: the version's refs of the form of before, when it is the one last told to a page: only of that one do they say
   * which file they are.
   */
  places(key: string, version: string, count: number, refs: readonly string[], old: readonly string[] | null): { off: Set<number>; left: string[] } {
    const here = this.at(key, version, count);
    const off = new Set<number>();
    const left: string[] = [];
    for (const ref of new Set(refs)) {
      let at = -1;
      if (!MAIL_FILE_REF_2.test(ref)) at = old?.indexOf(ref) ?? -1;
      else {
        at = here?.findIndex((m) => m.ref === ref) ?? -1;
        for (let i = 0; at < 0 && i < count; i++) if (DraftFiles.ref(key, version, i) === ref) at = i;
      }
      if (at >= 0) off.add(at);
      else left.push(ref);
    }
    return { off, left };
  }

  /**
   * ...and for the refs left, by what the files are (`marks`): the same name, type, size and bytes is the same file, which joins
   * `off`. `unsure`: the refs that cannot be told: one not known here, one whose bytes were never read, or one whose bytes are
   * on the draft under another name. A file that is known and not there any more is none of them: it is off already.
   */
  settle(key: string, version: string, left: readonly string[], files: readonly FileSeen[], off: Set<number>): { marks: FileMark[]; unsure: string[] } {
    const marks = this.marks(key, version, files);
    const unsure = left.filter((ref) => {
      const at = marks.findIndex((m, i) => m.ref === ref && !off.has(i));
      if (at >= 0) return void off.add(at);
      const was = this.known(key).find((m) => m.ref === ref);
      if (was && this.at(key, version, files.length)) return false;
      return !was?.sha || files.some((f, i) => f.sha === was.sha && f.kind !== was.kind && !off.has(i));
    });
    return { marks, unsure };
  }

  /** The places in a version not known here whose bytes would say whether the file is one known before. */
  toCompare(key: string, version: string, files: readonly FileSeen[]): number[] {
    if (this.at(key, version, files.length)) return [];
    const known = new Set(this.known(key).flatMap((m) => (m.sha ? [m.kind] : [])));
    return files.flatMap((f, i) => (f.kind !== undefined && !f.sha && known.has(f.kind) ? [i] : []));
  }

  /** The files of a version, by place: each as it was known before, or new (its ref from here on). */
  marks(key: string, version: string, files: readonly FileSeen[]): FileMark[] {
    const here = this.at(key, version, files.length);
    const before = here ? [] : this.known(key);
    return files.map((f, i) => {
      const n = here ? -1 : before.findIndex((m) => m.sha !== undefined && m.sha === f.sha && m.kind === f.kind);
      const was = here ? here[i]! : n >= 0 ? before.splice(n, 1)[0]! : null;
      const sha = f.sha ?? was?.sha;
      const source = was ? was.source : f.source;
      return { ref: was?.ref ?? DraftFiles.ref(key, version, i), kind: was?.kind ?? f.kind ?? "", ...(sha ? { sha } : {}), ...(source && isSource(source) ? { source } : {}) };
    });
  }

  /** The draft is this version now, with these files. */
  put(email: string, key: string, version: string, files: FileMark[]): void {
    const had = this.drafts.get(key);
    const past = [...(had?.past ?? []), ...(had?.files ?? [])].filter((m) => !files.some((f) => f.ref === m.ref));
    const k: Kept = { account: hashKey(email.toLowerCase()), version, files, past: past.slice(-PAST_KEPT) };
    if (had && JSON.stringify(had) === JSON.stringify(k)) return;
    this.drafts.delete(key);
    this.drafts.set(key, k);
    while (this.drafts.size > DRAFTS_KEPT) this.drafts.delete(this.drafts.keys().next().value!);
    this.save();
  }

  /** Sent, deleted, or no longer in Gmail. */
  end(key: string): void {
    if (this.drafts.delete(key)) this.save();
  }

  /** An account was removed from this computer: its drafts' keys, all forgotten here. */
  forget(email: string): string[] {
    const account = hashKey(email.toLowerCase());
    const keys = [...this.drafts].flatMap(([key, k]) => (k.account === account ? [key] : []));
    for (const key of keys) this.drafts.delete(key);
    if (keys.length) this.save();
    return keys;
  }

  /** Every file known of a draft, the likeliest to be there first. */
  private known(key: string): FileMark[] {
    const k = this.drafts.get(key);
    return k ? [...k.files, ...k.past.slice().reverse()] : [];
  }

  /** The files of `version`, when that is the one known. */
  private at(key: string, version: string, count: number): FileMark[] | null {
    const k = this.drafts.get(key);
    return k?.version === version && k.files.length === count ? k.files : null;
  }

  private load(path: string): void {
    try {
      const j = JSON.parse(readFileSync(path, "utf8"));
      if (j?.v !== 1 || !Array.isArray(j.drafts)) return;
      for (const e of j.drafts.slice(-DRAFTS_KEPT)) {
        const { key, account, version, files, past } = (e ?? {}) as Record<string, unknown>;
        const on = marksOf(files, FILES_KEPT);
        const off = marksOf(past, PAST_KEPT);
        if (isHash(key) && isHash(account) && typeof version === "string" && /^[A-Za-z0-9]{1,64}$/.test(version) && on && off) this.drafts.set(key, { account, version, files: on, past: off });
      }
    } catch {
      // None yet, or unreadable: no file is known, so none comes off by a ref from before.
    }
  }

  private save(): void {
    if (!this.o.path) return;
    try {
      writeAtomic(this.o.path, JSON.stringify({ v: 1, drafts: [...this.drafts].map(([key, k]) => ({ key, ...k })) }));
    } catch {
      // Kept in memory.
    }
  }
}
