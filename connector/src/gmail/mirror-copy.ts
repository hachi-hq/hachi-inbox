// What this computer put on an agent's draft in Gmail's Drafts (task #610; gmail/mirror.ts): so a rewrite or a Send takes
// the agent's earlier file off it, and nothing else, and a Send never writes over what a person changed there.
//
//   - Kept with the request (drafts.ts), as hashes only, and written down before each save: a save Gmail never answered may
//     be on the draft now, or later. One that was refused is taken off the list again.
//   - The draft is as a save from here left it (its version is that save's): every file on it is the agent's, but for those
//     written down as a person's (`kept`), whatever name or bytes Gmail gives one back with. Changed since: a file is the
//     agent's only by its name and its very bytes, and any other is a person's, and stays.
//   - A person who changed the words, the people or the subject in Gmail, or took the agent's file off, made that draft
//     theirs: a rewrite leaves it as it is, and Send in Hachi sends nothing. One who only added files did not: Send delivers
//     what was approved, with the files a person added.
//   - The request over: its draft goes from Gmail, unless a person changed it or put a file on it (task #652): then it is theirs.
//   - A Gmail window opened before a rewrite may save what it shows: the agent's earlier file is back. Every file the agent
//     ever had on that draft is remembered (`past`), and Send sends nothing while one of those is there.
//   - Gmail has no save that depends on the version it replaces, so the draft's version is read once more just before
//     (source.ts saveDraft); a change that lands in between is read first.
//   - A draft put there by a version before this one has no list: what it should have is known (the request's words and its
//     file), a file besides that may be the agent's earlier one or a person's. A rewrite leaves it on; Send refuses, and says so.
import { createHash } from "node:crypto";
import { COPY_EDITED_MESSAGE, COPY_FILE_UNKNOWN_MESSAGE, COPY_NOT_NOTED_MESSAGE, makeError, type ErrorBody } from "@j-inbox/protocol";
import { unsent } from "../actions.ts";
import { decodeEntities, emailHtmlDocument, emailHtmlToText, linkText, splitQuoted, withoutQuoteBlock, withoutSignatureBlock } from "./mime.ts";

const sha256 = (...parts: (string | Uint8Array)[]): string => {
  const h = createHash("sha256");
  for (const p of parts) h.update(p);
  return h.digest("hex");
};

/**
 * One save of such a draft: its words, its people and subject, the files put on it from here and those that stayed on it, all
 * as hashes; when it began, and the version (message id) Gmail made of it, once it said so. `sign` (:#32): the
 * signature under the words.
 */
export type CopyPut = { words: string; mail?: string; sign?: string; files: string[]; kept?: string[]; at?: number; version?: string };
/**
 * What may be on the draft from here: the last save Gmail confirmed, and those it never answered. `past`: the files the agent
 * had on it before, as they were put there and as Gmail gave them back. `old`: a version before this one had the draft first.
 */
export type CopyPuts = { puts: CopyPut[]; past?: string[]; old?: true };
/**
 * The draft as Gmail has it. `ours`: the very message a Hachi Bridge wrote (mime.ts madeHere); a person's change makes it another.
 * `sign`: all that is in its signature's block, and `signs`, the owner's signature as it is now.
 */
export type CopyNow = { version: string; words: string; mail: string; sign?: string; signs?: string; files: string[]; ours: boolean };

/** Saves kept for one draft at most: of those without an answer the newest. An older one is taken as never to come; its files are remembered (`past`). */
export const MAX_COPY_PUTS = 20;
/** ...and this long. */
export const COPY_PUT_KEPT_MS = 60 * 60_000;
/** Files of one save, and earlier files of one draft (the newest), at most. */
const MAX_PUT_FILES = 50;
const MAX_PAST_FILES = 100;

/** A file by its name and bytes. Of the name only the ASCII letters count: a version before:#630 sent the others as "_", and Gmail gives them back that way. */
export const filePrint = (f: { fileName: string; bytes: Uint8Array }): string => sha256(f.fileName.replace(/[^A-Za-z0-9.-]+/g, "_"), "\u0000", f.bytes);

/** &nbsp; to &yuml;: U+00A0 to U+00FF, in order. */
const LATIN = "nbsp iexcl cent pound curren yen brvbar sect uml copy ordf laquo not shy reg macr deg plusmn sup2 sup3 acute micro para middot cedil sup1 ordm raquo frac14 frac12 frac34 iquest Agrave Aacute Acirc Atilde Auml Aring AElig Ccedil Egrave Eacute Ecirc Euml Igrave Iacute Icirc Iuml ETH Ntilde Ograve Oacute Ocirc Otilde Ouml times Oslash Ugrave Uacute Ucirc Uuml Yacute THORN szlig agrave aacute acirc atilde auml aring aelig ccedil egrave eacute ecirc euml igrave iacute icirc iuml eth ntilde ograve oacute ocirc otilde ouml divide oslash ugrave uacute ucirc uuml yacute thorn yuml";
const LETTERS = new Map<string, string>([
  ...LATIN.split(" ").map((n, i) => [n, String.fromCharCode(0xa0 + i)] as const),
  ...Object.entries({ ldquo: "\u201c", rdquo: "\u201d", bdquo: "\u201e", lsquo: "\u2018", rsquo: "\u2019", sbquo: "\u201a", ndash: "\u2013", mdash: "\u2014", hellip: "\u2026", bull: "\u2022", lsaquo: "\u2039", rsaquo: "\u203a", dagger: "\u2020", Dagger: "\u2021", permil: "\u2030", prime: "\u2032", Prime: "\u2033", euro: "\u20ac", trade: "\u2122", larr: "\u2190", uarr: "\u2191", rarr: "\u2192", darr: "\u2193", harr: "\u2194", minus: "\u2212", ne: "\u2260", le: "\u2264", ge: "\u2265", asymp: "\u2248", infin: "\u221e", hearts: "\u2665", OElig: "\u0152", oelig: "\u0153", Scaron: "\u0160", scaron: "\u0161", Yuml: "\u0178", ensp: "", emsp: "", thinsp: "", zwnj: "", zwj: "", lrm: "", rlm: "" }),
]);

/** A picture as what it stands for (Gmail makes one of an emoji), or as a picture: one a person put there is an edit. */
const withoutPictures = (html: string): string => html.replace(/<img\s[^<>]*>/gi, (tag) => /\salt\s*=\s*"([^"]+)"/i.exec(tag)?.[1] ?? "\ufffc");

/** An address the one way it can be written, with no slash at its end (Gmail puts one there). */
function wholeLink(url: string): string {
  try {
    return new URL(url).href.replace(/\/$/, "");
  } catch {
    return url;
  }
}
/** ...and with no "https://": what Gmail makes a link of by itself reads as its address without it. */
const bareLink = (url: string): string => wholeLink(`https://${url.trim().replace(/^(?:https?:\/\/|mailto:)/i, "")}`);
const linkWords = (label: string, url: string): string => (bareLink(decodeEntities(label)) === bareLink(url) ? label : linkText(label, wholeLink(url)));

/**
 * A draft's words as they read, from its HTML (or, with none, its text). Letters only: Gmail writes a draft anew its own way
 * when a file is added there, or a window with it open saves it: other line breaks and spaces, an emoji as a picture, a site's
 * name as a link, a link's address with a slash at its end. Not its signature (a Send that did not go through left it
 * there), nor the thread's history Gmail puts under it.
 */
export function wordsPrint(html: string | null, text = ""): string {
  let words: string;
  if (html === null) words = splitQuoted(text).main;
  else words = htmlWords(withoutQuoteBlock(withoutSignatureBlock(html) ?? html));
  return lettersPrint(words);
}
const htmlWords = (html: string): string => emailHtmlToText(withoutPictures(html).replace(/&([A-Za-z]+[0-9]*);/g, (m, name: string) => LETTERS.get(name) ?? m), linkWords);
const lettersPrint = (words: string): string => sha256(words.normalize("NFC").replace(/[\s\u00ad\u200b-\u200f\u2060\ufe0e\ufe0f\ufeff]+/g, ""));
/**
 *:#32: the same of a signature, or of all that is in a draft's signature block. What a person types under the
 * signature in Gmail is in that block: more than the signature there is an edit, though the words above it are the same.
 */
export const signPrint = (html: string): string => lettersPrint(htmlWords(html));
/** The same of the Markdown a draft is saved with. */
export const markdownPrint = (markdown: string): string => wordsPrint(emailHtmlDocument(markdown));
/** Whom it goes to, in any order, and its subject. */
export const mailPrint = (m: { to: string[]; cc: string[]; bcc: string[]; subject: string }): string => sha256(JSON.stringify([...[m.to, m.cc, m.bcc].map((list) => list.map((a) => a.toLowerCase()).sort()), m.subject]));

const isHash = (x: unknown): x is string => typeof x === "string" && /^[0-9a-f]{64}$/.test(x);
const isHashes = (x: unknown, max: number): x is string[] => Array.isArray(x) && x.length <= max && x.every(isHash);

/** A record read back from disk, or null. */
export function parseCopyPuts(x: unknown): CopyPuts | null {
  const { puts, past, old } = (x ?? {}) as Record<string, unknown>;
  if (!Array.isArray(puts) || puts.length > MAX_COPY_PUTS || (past !== undefined && !isHashes(past, MAX_PAST_FILES)) || (old !== undefined && old !== true)) return null;
  const out: CopyPut[] = [];
  for (const p of puts as Record<string, unknown>[]) {
    const { words, mail, sign, files, kept, at, version } = p ?? {};
    if (!isHash(words) || (mail !== undefined && !isHash(mail)) || (sign !== undefined && !isHash(sign)) || !isHashes(files, MAX_PUT_FILES) || (kept !== undefined && !isHashes(kept, MAX_PUT_FILES)) || (at !== undefined && !Number.isSafeInteger(at)) || (version !== undefined && typeof version !== "string")) return null;
    out.push({ words, ...(mail ? { mail } : {}), ...(sign ? { sign } : {}), files, ...(kept?.length ? { kept } : {}), ...(at !== undefined ? { at: at as number } : {}), ...(version ? { version } : {}) });
  }
  return { puts: out, ...(past?.length ? { past } : {}), ...(old ? { old } : {}) };
}

/** Which of `files` (by place) are `these`, each for one of them; `all`: every one of `these` is among them. */
function among(files: readonly string[], these: readonly string[]): { are: boolean[]; all: boolean } {
  const left = [...these];
  const are = files.map((f) => {
    const i = left.indexOf(f);
    if (i >= 0) left.splice(i, 1);
    return i >= 0;
  });
  return { are, all: !left.length };
}

/** A save Gmail never answered. (One of a version before this one has no time, and no version.) */
const unanswered = (p: CopyPut): boolean => p.version === undefined && p.at !== undefined;

export type CopyRefusal = { ok: false; error: ErrorBody };
const refuse = (message: string): CopyRefusal => unsent({ ok: false as const, error: makeError("CONFLICT", message) });
/** A rewrite not saved over it: for the log. */
const CHANGED = "A person changed this draft in Gmail.";

/** One save (or the save in a Send) of an agent's draft in Gmail: source.ts asks it what may be written, and tells it how that went. */
export class CopySave {
  /** What is on the draft from here, without this save... */
  private before: CopyPuts;
  /** ...and once it is over (end). */
  list: CopyPuts;
  private put: CopyPut | null = null;
  /** The draft as it was read: a save of the list too, known by its version from now on. */
  private seen: CopyPut | null = null;
  /** Whom the draft is for, when a person saved it in Gmail and no list says whom it was for: unchanged only if this save is for the same. */
  private unproven: string | null = null;

  /** `known`: what is on the draft (null: a new one). `keep` writes it down, and throws when it can't. */
  constructor(private readonly o: { known: CopyPuts | null; send: boolean; keep?: (puts: CopyPuts) => void; now?: () => number }) {
    this.before = this.list = o.known ?? { puts: [] };
  }

  /**
   * The draft as it is, before anything is written over it: which of its files (by place) are the agent's and go, or why
   * nothing is written. `own`: the files this save is to have from here.
   */
  look(now: CopyNow, own: readonly string[]): boolean[] | CopyRefusal {
    const { puts, past = [], old } = this.before;
    const { send } = this.o;
    const last = puts.find((p) => p.version === now.version);
    /** The agent's, and not of this save: it had them before. */
    const earlier = (files: readonly string[]) => files.some((f) => !own.includes(f) && (past.includes(f) || puts.some((p) => p.files.includes(f))));
    // Whether a file that stays may be the agent's all the same.
    let unsure = !!old;
    let goes = now.files.map(() => false);
    if (last) {
      const theirs = among(now.files, last.kept ?? []);
      unsure ||= !theirs.all;
      goes = theirs.all ? theirs.are.map((x) => !x) : among(now.files, last.files).are;
    } else {
      // One a version before this one saved, and nobody since: as it wrote it, whatever that was.
      const untouched = !!old && now.ours;
      const signed = (p: CopyPut) => now.sign === undefined || now.sign === now.signs || now.sign === p.sign;
      const those = untouched ? puts : puts.filter((p) => p.words === now.words && (p.mail ?? now.mail) === now.mail && signed(p) && among(now.files, p.files).all);
      if (!those.length && !untouched) {
        const had = puts.filter((p) => !unanswered(p)).flatMap((p) => p.files);
        return refuse(!send ? CHANGED : earlier(now.files.filter((f) => !had.includes(f))) ? COPY_FILE_UNKNOWN_MESSAGE : COPY_EDITED_MESSAGE);
      }
      for (const p of those) among(now.files, p.files).are.forEach((is, i) => (goes[i] ||= is));
      this.unproven = old && !untouched ? now.mail : null;
    }
    const kept = now.files.filter((_, i) => !goes[i]);
    if (send && kept.length && (unsure || earlier(kept))) return refuse(COPY_FILE_UNKNOWN_MESSAGE);
    this.seen = { words: now.words, mail: now.mail, ...(now.sign ? { sign: now.sign } : {}), files: now.files.filter((_, i) => goes[i]), ...(kept.length ? { kept } : {}), version: now.version };
    return goes;
  }

  /**
   * Task #652: whether anything on the draft is a person's: its words, people or subject changed, a file put on it or taken
   * off. One that can't be told from the agent's counts as theirs.
   */
  static hasTheirs(known: CopyPuts, now: CopyNow): boolean {
    const copy = new CopySave({ known, send: false });
    const goes = copy.look(now, []);
    return !Array.isArray(goes) || goes.includes(false) || copy.unproven !== null;
  }

  /** `put` is about to be written, over the draft as look() saw it (or as a new one), with the files that stay on it. Why not, or null. */
  begin(put: { words: string; mail: string; sign?: string; files: string[] }): CopyRefusal | null {
    if (this.unproven !== null && this.unproven !== put.mail) return refuse(this.o.send ? COPY_EDITED_MESSAGE : CHANGED);
    const at = this.o.now?.() ?? Date.now();
    const { seen } = this;
    this.put = { ...put, ...(seen?.kept ? { kept: seen.kept } : {}) };
    if (!seen) return null;
    // The same save again (a Send tried once more) is on the list once.
    const is = (p: CopyPut) => JSON.stringify([p.words, p.mail, p.sign ?? "", p.files, p.kept ?? []]);
    const { puts } = this.before;
    const waiting = puts.filter((p) => unanswered(p) && at - p.at! <= COPY_PUT_KEPT_MS && is(p) !== is(this.put!)).slice(-(MAX_COPY_PUTS - 2));
    const before = withPast({ ...this.before, puts: [seen, ...waiting] }, puts.filter((p) => !waiting.includes(p)).flatMap((p) => p.files));
    try {
      this.o.keep?.({ ...before, puts: [...before.puts, { ...this.put, at }] });
    } catch {
      return refuse(COPY_NOT_NOTED_MESSAGE);
    }
    this.before = before;
    return null;
  }

  /** How it went: the version Gmail made of it; null: refused. Not called: not known. */
  end(version: string | null): void {
    this.list = this.before;
    if (version !== null) {
      const { old, puts, ...rest } = this.before;
      // Now that Gmail has this one, only the saves it never answered may still take its place.
      const waiting = puts.filter(unanswered);
      this.list = withPast({ ...rest, puts: [...waiting, { ...this.put!, version }], ...(old && this.put!.kept ? { old } : {}) }, this.seen?.files ?? []);
    }
    try {
      this.o.keep?.(this.list);
    } catch {
      // The list on disk has this save already, as one that may be there.
    }
  }
}

/** `known`, and these files of the agent's on that draft before; one of its saves is no earlier one. */
function withPast({ past: was = [], ...known }: CopyPuts, files: readonly string[]): CopyPuts {
  const has = known.puts.flatMap((p) => p.files);
  const past = [...new Set([...was, ...files])].filter((f) => !has.includes(f)).slice(-MAX_PAST_FILES);
  return { ...known, ...(past.length ? { past } : {}) };
}
