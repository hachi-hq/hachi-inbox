// Email text in and out. In: Gmail's base64url bodies in their declared charset, RFC 2047 encoded
// headers, address lists, HTML entities in snippets. Out: RFC 5322 messages (UTF-8, base64 bodies,
// RFC 2047 encoded Subject and names, CRLF) as base64url for users.messages.send, with reply-all
// recipients and threading headers. Since HAC-83 a new email and a reply are written in Markdown
// (protocol email-markdown.ts) and go as multipart/alternative: the words as plain text, and the
// same words as HTML (bold, italic, lists, links); a forward stays plain text. Every header value
// that goes out is rebuilt from validated parts, so nothing a sender wrote can add a header line
// (no CR/LF injection).
import { MAX_EMAIL_PEOPLE, sanitizeLine, type EmailPerson } from "@j-inbox/protocol";
import { emailMarkdownToHtml, emailMarkdownToText } from "@j-inbox/protocol/email-markdown";

// ---- base64url ----

export function b64urlToBytes(s: string): Uint8Array | null {
  if (typeof s !== "string" || !/^[A-Za-z0-9_\-+/]*={0,2}$/.test(s)) return null;
  const clean = s.replace(/=+$/, "");
  if (clean.length % 4 === 1) return null;
  try {
    const bin = atob(clean.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((clean.length + 3) % 4));
    return Uint8Array.from(bin, (c) => c.charCodeAt(0));
  } catch {
    return null;
  }
}

function bytesToBinary(b: Uint8Array): string {
  let s = "";
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return s;
}

export function bytesToB64url(b: Uint8Array): string {
  return btoa(bytesToBinary(b)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// ---- charsets ----

/** Text in a declared charset; unknown charsets fall back to UTF-8 (with replacement characters). */
export function decodeCharset(bytes: Uint8Array, charset: string | null | undefined): string {
  const cs = (charset ?? "utf-8").trim().toLowerCase().replace(/^"|"$/g, "");
  const label = cs === "us-ascii" || cs === "ascii" || cs === "" ? "utf-8" : cs;
  try {
    return new TextDecoder(label).decode(bytes);
  } catch {
    return new TextDecoder("utf-8").decode(bytes);
  }
}

export function charsetOf(contentType: string | null | undefined): string | null {
  return /charset\s*=\s*"?([^";\s]+)"?/i.exec(contentType ?? "")?.[1] ?? null;
}

// ---- RFC 2047 ----

function decodeQ(s: string): Uint8Array {
  const out: number[] = [];
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!;
    if (c === "_") out.push(0x20);
    else if (c === "=" && /^[0-9A-Fa-f]{2}$/.test(s.slice(i + 1, i + 3))) {
      out.push(parseInt(s.slice(i + 1, i + 3), 16));
      i += 2;
    } else out.push(c.charCodeAt(0) & 0xff);
  }
  return Uint8Array.from(out);
}

/** Decodes encoded-words (=?charset?B|Q?...?=); whitespace between adjacent ones is dropped (RFC 2047 6.2). */
export function decodeEncodedWords(v: string): string {
  if (typeof v !== "string" || !v.includes("=?")) return v ?? "";
  return v.slice(0, 20_000).replace(/=\?([^?\s]{1,40})\?([BbQq])\?([^?\s]*)\?=(?:[ \t\r\n]+(?==\?[^?\s]{1,40}\?[BbQq]\?))?/g, (m, cs: string, enc: string, text: string) => {
    const bytes = enc.toUpperCase() === "B" ? b64urlToBytes(text) : decodeQ(text);
    if (!bytes) return m;
    return decodeCharset(bytes, cs.split("*")[0]);
  });
}

/** A header value for display: encoded-words decoded, one clean line. */
export function headerText(v: string | null | undefined, max: number): string {
  return sanitizeLine(decodeEncodedWords(v ?? ""), max);
}

// ---- addresses ----

const ADDRESS_RE = /^[^\s@<>",;:()[\]\\]{1,64}@[^\s@<>",;:()[\]\\.]{1,63}(?:\.[^\s@<>",;:()[\]\\.]{1,63})+$/;

export function isAddress(v: unknown): v is string {
  return typeof v === "string" && v.length <= 254 && ADDRESS_RE.test(v);
}

/** Splits an address-list header at top-level commas (not inside quotes, <> or comments). */
function splitList(v: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quote = false;
  let angle = 0;
  let paren = 0;
  for (let i = 0; i < v.length; i++) {
    const c = v[i]!;
    if (c === "\\" && quote) {
      cur += c + (v[i + 1] ?? "");
      i++;
      continue;
    }
    if (c === '"') quote = !quote;
    else if (!quote && c === "<") angle++;
    else if (!quote && c === ">") angle = Math.max(0, angle - 1);
    else if (!quote && c === "(") paren++;
    else if (!quote && c === ")") paren = Math.max(0, paren - 1);
    if ((c === "," || c === ";") && !quote && !angle && !paren) {
      out.push(cur);
      cur = "";
    } else cur += c;
  }
  out.push(cur);
  return out.map((s) => s.trim()).filter(Boolean);
}

/**
 * People in an address-list header (From, To, Cc, Reply-To). Invalid entries ("undisclosed-
 * recipients:;", garbage) are dropped; addresses are lower-cased; names are decoded and cleaned.
 */
export function parseAddressList(v: string | null | undefined, max = MAX_EMAIL_PEOPLE): EmailPerson[] {
  const out: EmailPerson[] = [];
  if (!v) return out;
  // Group syntax "name: a, b;" -> just the members.
  const flat = v.slice(0, 50_000).replace(/^[^"<>@,]*:(?=[^:]*@)/, "");
  for (const item of splitList(flat)) {
    if (out.length >= max) break;
    const angle = /^([\s\S]*?)<\s*([^<>\s]+)\s*>\s*(?:\([\s\S]*\))?$/.exec(item);
    let name = "";
    let address = "";
    if (angle) {
      name = angle[1]!.trim();
      address = angle[2]!;
    } else {
      const m = /^([^\s()]+)\s*(?:\(([\s\S]*)\))?$/.exec(item);
      if (!m) continue;
      address = m[1]!;
      name = m[2] ?? "";
    }
    address = address.toLowerCase();
    if (!isAddress(address)) continue;
    if (name.startsWith('"') && name.endsWith('"') && name.length >= 2) name = name.slice(1, -1).replace(/\\(.)/g, "$1");
    const clean = headerText(name, 200);
    out.push(clean && clean.toLowerCase() !== address ? { name: clean, address } : { address });
  }
  return out;
}

// ---- snippets and bodies ----

const NAMED: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " ", "#39": "'" };

/** Gmail snippets are HTML-escaped ("&#39;", "&amp;"): plain text. */
export function decodeEntities(s: string): string {
  return s.replace(/&(#x[0-9a-f]{1,6}|#[0-9]{1,7}|[a-z]+);/gi, (m, e: string) => {
    const k = e.toLowerCase();
    if (k in NAMED) return NAMED[k]!;
    const code = k.startsWith("#x") ? parseInt(k.slice(2), 16) : k.startsWith("#") ? parseInt(k.slice(1), 10) : NaN;
    return Number.isInteger(code) && code > 0 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff) ? String.fromCodePoint(code) : m;
  });
}

/** What shows on a page when text is drawn: anything but white space, control and format characters, lone combining marks and default-ignorable code points (and the Braille blank, which draws nothing). */
const SHOWS = /[^\p{Cc}\p{Cf}\p{Z}\p{M}\p{Default_Ignorable_Code_Point}\u2800]/u;

/**
 * Whether a text/plain part says anything once HTML tags and invisible characters are gone. Some senders
 * (a real A bank email) put `<body></body>` and thousands of U+034F in it, with the mail in the HTML part.
 * Only tags count as tags: "<3" and "a < b" are words; CJK and emoji are visible like any letter.
 */
export function hasVisibleText(s: string): boolean {
  // Linear, as a plain part can be 2 MB of "<!--" with an HTML part beside it, on the connector's main loop.
  const bare = withoutRawBlocks(s.slice(0, 2_000_000))
    .replace(/<\/?[a-z!][^<>]*>/gi, "")
    .replace(/&(zwnj|zwj|shy|ensp|emsp|thinsp);/gi, "");
  return SHOWS.test(decodeEntities(bare));
}

/** HTML with its A to Z in small letters, every place where it was: toLowerCase makes two characters of the Turkish İ, and what is then cut by place loses letters. */
const lowerTags = (html: string): string => html.replace(/[A-Z]+/g, (s) => s.toLowerCase());

const RAW_BLOCKS = ["head", "style", "script", "title", "template", "noscript"];

/** The HTML without its comments and the elements whose text is no text. Each search goes forward only: one that finds no end is not made again. */
function withoutRawBlocks(html: string): string {
  const lower = lowerTags(html);
  const noEnd = new Set<string>();
  let out = "";
  let at = 0;
  for (let i = lower.indexOf("<"); i >= 0; i = lower.indexOf("<", i)) {
    let skipTo = -1;
    if (lower.startsWith("<!--", i)) {
      const end = noEnd.has("!--") ? -1 : lower.indexOf("-->", i + 4);
      if (end < 0) noEnd.add("!--");
      else skipTo = end + 3;
    } else {
      const tag = RAW_BLOCKS.find((t) => lower.startsWith(t, i + 1) && !/[a-z0-9]/.test(lower[i + 1 + t.length] ?? " "));
      if (tag && !noEnd.has(tag)) {
        const close = lower.indexOf(`</${tag}`, i);
        const end = close < 0 ? -1 : lower.indexOf(">", close);
        if (end < 0) noEnd.add(tag);
        else skipTo = end + 1;
      }
    }
    if (skipTo < 0) {
      i++;
      continue;
    }
    out += html.slice(at, i);
    at = i = skipTo;
  }
  return out + html.slice(at);
}

const HREF = /\shref\s*=\s*"([^"]*)"/i;
/** One tag's text is looked at, at most this much of it. */
const MAX_TAG_LENGTH = 8192;

/** A link as text: its words, and its address when that is another. */
export const linkText = (label: string, url: string): string => (!label || decodeEntities(label) === url ? url : `${label} (${url})`);

/** Links as `say` writes them (http(s) and mailto only; any other as its words). */
function linksAsText(s: string, say = linkText): string {
  const lower = lowerTags(s);
  let out = "";
  let at = 0;
  for (let i = lower.indexOf("<a", at); i >= 0; i = lower.indexOf("<a", i + 2)) {
    if (i < at || !/\s/.test(lower[i + 2] ?? "")) continue;
    const tagEnd = lower.indexOf(">", i);
    if (tagEnd < 0) break;
    const close = lower.indexOf("</a>", tagEnd);
    if (close < 0) break;
    const href = tagEnd - i <= MAX_TAG_LENGTH && !s.slice(i + 1, tagEnd).includes("<") ? HREF.exec(s.slice(i, tagEnd))?.[1] : undefined;
    if (href === undefined) continue;
    const label = s.slice(tagEnd + 1, close).replace(/<[^<>]*>/g, "").trim();
    const url = decodeEntities(href).trim();
    out += s.slice(at, i) + (!/^(https?:|mailto:)/i.test(url) ? label : say(label, url));
    at = close + 4;
  }
  return out + s.slice(at);
}

/**
 * Email HTML as plain text (for HTML-only mail): drops <head>, <style>, <script> and comments with
 * their contents, keeps link targets, turns blocks into line breaks. The result is plain text. This runs on the
 * connector's main loop for every email read, so it is linear in its input, whatever that input is.
 */
export function emailHtmlToText(html: string, link = linkText): string {
  const joined = withoutRawBlocks(html.slice(0, 2_000_000))
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map(trimBlanks)
    .join(" ");
  const s = linksAsText(joined, link)
    .replace(/<br\s*\/?>/gi, "\n")
    .replace(/<li(?:\s[^<>]*)?>/gi, "\n• ")
    .replace(/<\/?(?:p|div|tr|table|ul|ol|blockquote|h[1-6]|section|article|header|footer)(?:\s[^<>]*)?>/gi, "\n")
    .replace(/<\/?[a-z][a-z0-9]*(?:\s[^<>]*)?\/?>/gi, "")
    .replace(/<[^<>]*>/g, "");
  return decodeEntities(s)
    .replace(/[ \t\u00a0]+/g, " ")
    .replace(/ *\n */g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

function trimBlanks(line: string): string {
  let a = 0;
  let b = line.length;
  while (a < b && (line[a] === " " || line[a] === "\t")) a++;
  while (b > a && (line[b - 1] === " " || line[b - 1] === "\t")) b--;
  return line.slice(a, b);
}

/**
 * A reply's quoted history, like Gmail's "•••": the body splits at the first attribution line
 * ("On <date>, <name> wrote:", also split over two lines, and the Chinese 写道 form), an
 * "Original Message" separator, or a block of ">" lines that runs to the end (blank lines and a
 * short signature between are allowed). Forwarded messages are content, not history: kept.
 * When nothing would be left above the quote, the whole body is `main`.
 */
export function splitQuoted(text: string): { main: string; quoted: string } {
  const lines = text.split("\n");
  const attribution = (i: number): boolean => {
    const a = lines[i]!.trim();
    if (/^-{2,}\s*Original Message\s*-{2,}$/i.test(a)) return true;
    if (/^(?:On|Le|Am|El)\s.{3,300}(?:wrote|a écrit|schrieb|escribió)\s*:$/i.test(a)) return true;
    if (/^在.{2,200}写道[:：]$/.test(a) || /^.{2,200}于.{2,100}写道[:：]$/.test(a)) return true;
    // Attribution wrapped over two lines.
    const b = (lines[i + 1] ?? "").trim();
    return /^On\s/i.test(a) && a.length < 200 && /(?:wrote|写道)\s*[:：]$/i.test(b) && !/[:：]$/.test(a);
  };
  const quoteRunsToEnd = (i: number): boolean => {
    let nonQuote = 0;
    for (let j = i; j < lines.length; j++) {
      const l = lines[j]!.trim();
      if (!l || l.startsWith(">")) continue;
      if (++nonQuote > 3) return false;
    }
    return true;
  };
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i]!.trim();
    if (attribution(i) || (l.startsWith(">") && quoteRunsToEnd(i))) {
      const main = lines.slice(0, i).join("\n").replace(/\s+$/, "");
      if (!main.trim()) return { main: text, quoted: "" };
      return { main, quoted: lines.slice(i).join("\n").trim() };
    }
  }
  return { main: text, quoted: "" };
}

/**
 * Undo hard wrapping in plain-text mail (most clients wrap at 72-78 columns): a line of 55-80
 * characters is joined with the next when the next goes on with the same paragraph. Quoted (">"),
 * list, indented and short lines keep their breaks, so tables, lists and signatures stay as written.
 */
export function reflowPlain(text: string): string {
  const LIST = /^\s*(?:[-*•+]|\d{1,3}[.)])\s/;
  const indent = (l: string) => /^[ \t]*/.exec(l)![0].length;
  const canJoin = (prev: string, next: string): boolean => {
    const p = prev.replace(/\s+$/, "");
    const len = [...p.trim()].length;
    if (len < 55 || len > 80 || /^\s*>/.test(p) || /[:：]$/.test(p)) return false;
    if (!next.trim() || /^\s*>/.test(next) || LIST.test(next)) return false;
    // An indented line goes on only a list item or an indented line (a wrapped bullet), never plain prose.
    if (indent(next) >= 2) return LIST.test(p) || indent(p) >= 2;
    return true;
  };
  const out: string[] = [];
  let para: string | null = null;
  let prev = "";
  for (const line of text.split("\n")) {
    if (para !== null && canJoin(prev, line)) para = para.replace(/\s+$/, "") + " " + line.trim();
    else {
      if (para !== null) out.push(para);
      para = line;
    }
    prev = line;
  }
  if (para !== null) out.push(para);
  return out.join("\n");
}

// ---- writing ----

/** RFC 2047 B-encoded words for non-ASCII text, split so each word stays under 75 characters. */
export function encodeHeaderValue(v: string): string {
  if (/^[\x20-\x7e]*$/.test(v)) return v;
  const words: string[] = [];
  let chunk = "";
  const flush = () => {
    if (chunk) words.push(`=?UTF-8?B?${btoa(bytesToBinary(new TextEncoder().encode(chunk)))}?=`);
    chunk = "";
  };
  for (const ch of v) {
    // 45 UTF-8 bytes -> 60 base64 characters + 12 of framing = 72.
    if (new TextEncoder().encode(chunk + ch).length > 45) flush();
    chunk += ch;
  }
  flush();
  return words.join("\r\n ");
}

function quoteName(name: string): string {
  const clean = sanitizeLine(name, 200);
  if (!clean) return "";
  if (!/^[\x20-\x7e]*$/.test(clean)) return encodeHeaderValue(clean);
  return /^[A-Za-z0-9!#$%&'*+\-/=?^_`{|}~ ]+$/.test(clean) ? clean : `"${clean.replace(/["\\]/g, "\\$&")}"`;
}

/** One mailbox for a header: validated address, cleaned and encoded name. */
export function formatPerson(p: EmailPerson): string {
  if (!isAddress(p.address)) throw new Error("invalid address");
  const name = p.name ? quoteName(p.name) : "";
  return name ? `${name} <${p.address}>` : p.address;
}

const sameAddress = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

function uniq(list: EmailPerson[], minus: string[]): EmailPerson[] {
  const seen = new Set(minus.map((m) => m.toLowerCase()));
  const out: EmailPerson[] = [];
  for (const p of list) {
    const k = p.address.toLowerCase();
    if (seen.has(k) || !isAddress(k)) continue;
    seen.add(k);
    out.push(p);
  }
  return out;
}

export type ReplyBase = {
  from: EmailPerson[];
  replyTo: EmailPerson[];
  to: EmailPerson[];
  cc: EmailPerson[];
  subject: string;
  /** The Message-ID header of the message replied to (with <>), or "". */
  messageId: string;
  /** Its References header, or "". */
  references: string;
};

/**
 * Reply-all recipients: To = the sender (Reply-To when set) + the original To; Cc = the original
 * Cc; the owner's own address and duplicates removed. Replying to the owner's own message goes to
 * that message's recipients again. Nobody left (a note to self): To = the owner.
 * `aliases`: the account's other own addresses ("send mail as"), the owner as much as `self` is.
 */
export function replyAllRecipients(m: Pick<ReplyBase, "from" | "replyTo" | "to" | "cc">, self: string, aliases: readonly string[] = []): { to: EmailPerson[]; cc: EmailPerson[] } {
  const mine = [self, ...aliases];
  const fromSelf = m.from.some((p) => mine.some((a) => sameAddress(p.address, a)));
  const head = fromSelf ? [] : m.replyTo.length ? m.replyTo : m.from;
  const to = uniq([...head, ...m.to], mine);
  const cc = uniq(m.cc, [...mine, ...to.map((p) => p.address)]);
  if (!to.length && !cc.length) return { to: [{ address: self.toLowerCase() }], cc: [] };
  if (!to.length) return { to: cc, cc: [] };
  return { to, cc };
}

/**
 * Task #181: plain Reply (send_message replyAll false): the sender alone (its Reply-To when set), no Cc. Replying to
 * the owner's own message goes to that message's To again. Nobody left: the owner. `aliases` as replyAllRecipients.
 */
export function replySenderRecipients(m: Pick<ReplyBase, "from" | "replyTo" | "to" | "cc">, self: string, aliases: readonly string[] = []): { to: EmailPerson[]; cc: EmailPerson[] } {
  const mine = [self, ...aliases];
  const fromSelf = m.from.some((p) => mine.some((a) => sameAddress(p.address, a)));
  const to = uniq(fromSelf ? m.to : m.replyTo.length ? m.replyTo : m.from, mine);
  return { to: to.length ? to : [{ address: self.toLowerCase() }], cc: [] };
}

/** Task #181: a forward's subject, "Fwd: <subject>" (not twice). */
export function forwardSubject(subject: string): string {
  const s = sanitizeLine(subject, 900);
  return /^(fwd?|fw)\s*:/i.test(s) ? s : `Fwd: ${s}`.trimEnd();
}

/** Task #181: the forwarded message under the owner's note, as Gmail writes it. */
export function forwardText(note: string, m: { from: string; date: string; subject: string; to: string; cc: string; body: string }): string {
  const head = [
    "---------- Forwarded message ---------",
    `From: ${m.from}`,
    ...(m.date ? [`Date: ${m.date}`] : []),
    `Subject: ${m.subject}`,
    ...(m.to ? [`To: ${m.to}`] : []),
    ...(m.cc ? [`Cc: ${m.cc}`] : []),
  ].map((l) => sanitizeLine(l, 2000));
  return `${note.trim() ? `${note.trim()}\n\n` : ""}${head.join("\n")}\n\n${m.body}`;
}

export function replySubject(subject: string): string {
  const s = sanitizeLine(subject, 900);
  return /^re\s*:/i.test(s) ? s : `Re: ${s}`.trimEnd();
}

const MSGID_RE = /<[^<>\s]{1,250}>/g;

/** References for a reply: the parent's References (or In-Reply-To) plus the parent's Message-ID (RFC 5322 3.6.4), bounded. */
export function replyReferences(m: Pick<ReplyBase, "messageId" | "references">): { inReplyTo: string; references: string } {
  const parent = (m.messageId.match(MSGID_RE) ?? [])[0] ?? "";
  const refs = [...(m.references.match(MSGID_RE) ?? []), ...(parent ? [parent] : [])];
  const unique = [...new Set(refs)];
  // Keep the first (thread root) and the newest ones; very long chains are trimmed in the middle.
  const kept = unique.length > 20 ? [unique[0]!, ...unique.slice(-19)] : unique;
  return { inReplyTo: parent, references: kept.join(" ") };
}

function foldBase64(b: Uint8Array): string {
  const s = btoa(bytesToBinary(b));
  return s.replace(/.{1,76}/g, "$&\r\n");
}

export type OutgoingEmail = {
  /** The owner: the account's address and the name it sends under ("" for none). */
  from: EmailPerson;
  to: EmailPerson[];
  cc: EmailPerson[];
  /** Task #356: Bcc (Gmail sends to them and keeps the header on the owner's own copy). */
  bcc?: EmailPerson[];
  /** Task #356: a Gmail draft: it may have no recipient yet. */
  draft?: boolean;
  subject: string;
  /** HAC-83: Markdown (protocol email-markdown.ts), sent as text and HTML; with `plain`, the text as it is, one text/plain part. */
  text: string;
  /** A forward (task #181): the owner's note and the forwarded message are plain text, and go as they are. */
  plain?: boolean;
  /**
   * Task #507: the owner's Gmail signature (its HTML, gmail/own.ts ownSignature), put under the words as Gmail's own
   * compose box does: in the HTML part as it is, in the text part as text under "-- ". Not read with `plain` (a
   * forward carries it in its text: signedNote).
   */
  signature?: string;
  inReplyTo?: string;
  references?: string;
  date?: Date;
  /** One file: the message becomes multipart/mixed (the text, then the file as an attachment). */
  attachment?: OutgoingFile;
  /** Task #181 (a forward): several files, after `attachment` if both are given. */
  attachments?: OutgoingFile[];
  /** The multipart boundary (tests); random otherwise. The text and HTML parts' own is made from it (alternativeBoundary). */
  boundary?: string;
};

/**
 * A file to attach: a cleaned name (protocol fileName) and a validated MIME type (MIME_RE: no quotes, spaces or ;).
 * `source`: the agent's request it came with (uploads.ts requestOf), for this computer's own record: the email says nothing of it.
 */
export type OutgoingFile = { fileName: string; mimeType: string; bytes: Uint8Array; source?: string };

/**
 * Content-Type and Content-Disposition for an attached file. An ASCII name goes as it is, quotes and backslashes escaped;
 * any other as encoded words inside the quotes, the way Gmail writes its own. Not as filename* (RFC 2231) beside an ASCII
 * fallback: Gmail shows the fallback, and keeps only that once a person changes the draft there (:#630).
 */
export function attachmentHeaders(f: Pick<OutgoingFile, "fileName" | "mimeType">): string[] {
  const name = sanitizeLine(f.fileName, 255) || "file";
  const quoted = `"${/^[\x20-\x7e]*$/.test(name) ? name.replace(/["\\]/g, "\\$&") : encodeHeaderValue(name)}"`;
  return [`Content-Type: ${f.mimeType}; name=${quoted}`, `Content-Disposition: attachment; filename=${quoted}`, "Content-Transfer-Encoding: base64"];
}

function randomBoundary(): string {
  const b = crypto.getRandomValues(new Uint8Array(18));
  // "=_" never occurs in base64 lines, so the boundary cannot appear in a part.
  return `=_jinbox_${bytesToB64url(b)}`;
}

/** Task #610: whether a message with this Content-Type is as buildMessage wrote it. Gmail writes a draft someone changes there with a boundary of its own. */
export const madeHere = (contentType: string): boolean => /\bboundary="?=_jinbox_/i.test(contentType);

/**
 * The boundary of the text and HTML parts inside a multipart/mixed one: another, and neither starts the other (a
 * reader that looks for "--" and the outer boundary at a line's start must never stop at the inner one's lines).
 */
export function alternativeBoundary(mixed: string): string {
  return `=_alt${mixed.replace(/^=_/, "_")}`;
}

/**
 * The HTML part: the Markdown's HTML (protocol emailMarkdownToHtml: only p, br, strong, em, lists and links, all text escaped) in a minimal document.
 * Task #507: `signature`, the owner's Gmail signature, under it in the block Gmail's own compose box wraps it in (so Gmail and
 * other clients know it as one). It is the owner's own HTML as Gmail keeps it, and goes as it is.
 */
export function emailHtmlDocument(markdown: string, signature = ""): string {
  const sig = signature ? `\n<br>\n<div dir="ltr" class="gmail_signature" data-smartmail="gmail_signature">${signature}</div>` : "";
  return `<!DOCTYPE html>\n<html><head><meta charset="utf-8"></head><body>\n${emailMarkdownToHtml(markdown)}${sig}\n</body></html>\n`;
}

/**
 * Task #507: email HTML without its signature block: the <div class="gmail_signature"> Gmail's compose box (and
 * emailHtmlDocument) puts the signature in, with all inside it, and the "-- " line Gmail writes above it
 * (gmail_signature_prefix). null: it has none. A draft begun in Gmail has the signature in it already; its words alone
 * come back to the composer, and the send signs once.
 */
export const withoutSignatureBlock = (html: string): string | null => signatureBlock(html)?.rest ?? null;

/**:#32: that HTML (`rest`), and what is inside the block (`inside`): Gmail puts what someone types after the signature in there too. */
export function signatureBlock(html: string): { rest: string; inside: string } | null {
  const OPEN = /<div\b[^<>]{0,2000}\bgmail_signature\b[^<>]{0,2000}>/i;
  let out = html;
  const inside: string[] = [];
  for (let n = 0; n < 5; n++) {
    const m = OPEN.exec(out);
    if (!m) break;
    const { end, after } = elementEnd(out, "div", m.index + m[0].length);
    inside.push(out.slice(m.index + m[0].length, end));
    const head = out.slice(0, m.index).replace(/<span\b[^<>]{0,500}\bgmail_signature_prefix\b[^<>]{0,500}>[^<]{0,20}<\/span>\s*(?:<br\s*\/?>)?\s*$/i, "");
    out = head + out.slice(after);
  }
  return inside.length ? { rest: out, inside: inside.join("<br>") } : null;
}

/** Where the element whose start tag ends at `from` ends: its end tag (not one of the same elements inside it), and what is after that. With none: the end of the HTML. */
function elementEnd(html: string, tag: string, from: number): { end: number; after: number } {
  const lower = lowerTags(html);
  // The next <div or </div that is a div's own tag (not <divider>), from `at`; -1: none.
  const next = (start: string, at: number): number => {
    for (let i = lower.indexOf(start, at); i >= 0; i = lower.indexOf(start, i + start.length)) if (/[\s>/]/.test(lower[i + start.length] ?? "")) return i;
    return -1;
  };
  let i = from;
  for (let depth = 1; ; ) {
    const close = next(`</${tag}`, i);
    if (close < 0) return { end: html.length, after: html.length };
    const open = next(`<${tag}`, i);
    if (open >= 0 && open < close) {
      depth++;
      i = open + 1 + tag.length;
      continue;
    }
    const gt = lower.indexOf(">", close);
    i = gt < 0 ? html.length : gt + 1;
    if (!--depth) return { end: close, after: i };
  }
}

/**
 * Task #610: email HTML without the thread's history as Gmail's compose box puts it under a reply (<div class="gmail_quote">:
 * "On ... wrote:", then the email in a <blockquote>). What comes after that email in the block stays: someone wrote it there.
 */
export function withoutQuoteBlock(html: string): string {
  const m = /<div\b[^<>]{0,2000}\bgmail_quote(?:_container)?\b[^<>]{0,2000}>/i.exec(html);
  if (!m) return html;
  const from = m.index + m[0].length;
  const { end, after } = elementEnd(html, "div", from);
  const email = /<blockquote(?:\s[^<>]{0,2000})?>/i.exec(html.slice(from, end));
  if (!email) return html;
  const rest = elementEnd(html.slice(0, end), "blockquote", from + email.index + email[0].length).after;
  return `${html.slice(0, m.index)}\n${html.slice(rest, end)}\n${html.slice(after)}`;
}

/**:#32: what is inside the draft's own signature block, not in those of the emails in the history under it. null: it has none. */
export const insideSignature = (html: string): string | null => signatureBlock(withoutQuoteBlock(html))?.inside ?? null;

/**
 * Task #507: a signature as the text part carries it: its words (emailHtmlToText; a picture alone leaves none).
 * Gmail's compose box writes each line of a signature as its own <div>, and an empty line as <div><br></div>:
 * one <div> after another is the next line here, not a paragraph apart (emailHtmlToText alone gave a blank line between).
 * <div>s inside one another (a pasted signature) are the same: a whole run of ends and starts is one line break.
 */
export function signatureText(signature: string): string {
  if (!signature) return "";
  const EMPTY_LINE = "\u0001";
  const lines = signature.slice(0, 2_000_000)
    .replaceAll(EMPTY_LINE, "")
    .replace(/<div(?:\s[^<>]{0,500})?>\s*<br\s*\/?>\s*<\/div>/gi, `<div>${EMPTY_LINE}</div>`)
    .replace(/<br\s*\/?>\s*<\/div>/gi, "</div>")
    .replace(/(?:<\/div>\s*)+(?:<div(?:\s[^<>]{0,500})?>\s*)+/gi, "<br>");
  return emailHtmlToText(lines).replaceAll(EMPTY_LINE, "").replace(/\n{3,}/g, "\n\n").trim();
}

/**
 *:#32: what someone wrote in a signature's block (insideSignature) besides the signature: `signatures`,
 * the ones it may be, the likeliest first. "" when it is none of them: another signature, not words of the email.
 */
export function besideSignature(inside: string, signatures: readonly string[]): string {
  const text = signatureText(inside);
  // Where each letter of it is: Gmail writes line breaks and spaces its own way.
  const at = [...text.matchAll(/\S/g)].map((m) => m.index);
  const letters = text.replace(/\s+/g, "");
  for (const s of signatures) {
    const own = signatureText(s).replace(/\s+/g, "");
    const from = letters.indexOf(own);
    if (!s || from < 0) continue;
    const to = from + own.length;
    return [text.slice(0, at[from] ?? text.length), to < at.length ? text.slice(at[to]) : ""].map((x) => x.trim()).filter(Boolean).join("\n\n");
  }
  return "";
}

/** Task #507: text with the signature under it, after the "-- " line mail clients know a signature by; the text alone when the signature has no words. */
export function signedText(text: string, signature: string): string {
  const sig = signatureText(signature);
  if (!sig) return text;
  return `${text.replace(/\s+$/, "")}${text.trim() ? "\n\n" : ""}-- \n${sig}`;
}

/** Text as a base64 UTF-8 body with CRLF line ends, as each text part goes. */
const textBody = (text: string): string => foldBase64(new TextEncoder().encode(text.replace(/\r\n?/g, "\n").replace(/\n/g, "\r\n")));

/**
 * An RFC 5322 message (CRLF), UTF-8, base64 bodies. The Markdown text (HAC-83) as multipart/alternative: text/plain
 * (emailMarkdownToText) first, then text/html (emailHtmlDocument), the last the one a client shows; `plain` (a forward)
 * as one text/plain part, the text as it is. With files, multipart/mixed: that text first, then the files. Throws on
 * an invalid address.
 */
export function buildMessage(m: OutgoingEmail): string {
  if (!isAddress(m.from.address)) throw new Error("invalid from");
  if (!m.to.length && !m.draft) throw new Error("no recipients");
  const lines = [
    `From: ${formatPerson(m.from)}`,
    ...(m.to.length ? [`To: ${m.to.map(formatPerson).join(",\r\n ")}`] : []),
    ...(m.cc.length ? [`Cc: ${m.cc.map(formatPerson).join(",\r\n ")}`] : []),
    // Task #356: Gmail sends to Bcc and keeps it on the owner's own copy only (Sent, Drafts), as in Gmail.
    ...(m.bcc?.length ? [`Bcc: ${m.bcc.map(formatPerson).join(",\r\n ")}`] : []),
    `Subject: ${encodeHeaderValue(sanitizeLine(m.subject, 900))}`,
    `Date: ${(m.date ?? new Date()).toUTCString().replace("GMT", "+0000")}`,
    ...(m.inReplyTo && /^<[^<>\s]+>$/.test(m.inReplyTo) ? [`In-Reply-To: ${m.inReplyTo}`] : []),
    ...(m.references && /^(<[^<>\s]+>)( <[^<>\s]+>)*$/.test(m.references) ? [`References: ${m.references}`] : []),
    "MIME-Version: 1.0",
  ];
  const textHead = ["Content-Type: text/plain; charset=UTF-8", "Content-Transfer-Encoding: base64"];
  const files = [...(m.attachment ? [m.attachment] : []), ...(m.attachments ?? [])];
  const b = m.boundary ?? randomBoundary();
  // The words: one part's head lines and its body (a part of its own under multipart/mixed, or the message's own).
  let head: string[];
  let body: string;
  if (m.plain) {
    head = textHead;
    body = textBody(m.text);
  } else {
    const alt = files.length ? alternativeBoundary(b) : b;
    head = [`Content-Type: multipart/alternative; boundary="${alt}"`];
    body = [
      `--${alt}`,
      `${textHead.join("\r\n")}\r\n`,
      textBody(signedText(emailMarkdownToText(m.text), m.signature ?? "")),
      `--${alt}`,
      `${["Content-Type: text/html; charset=UTF-8", "Content-Transfer-Encoding: base64"].join("\r\n")}\r\n`,
      textBody(emailHtmlDocument(m.text, m.signature ?? "")),
      `--${alt}--\r\n`,
    ].join("\r\n");
  }
  if (!files.length) return `${[...lines, ...head].join("\r\n")}\r\n\r\n${body}`;
  return [
    `${[...lines, `Content-Type: multipart/mixed; boundary="${b}"`].join("\r\n")}\r\n`,
    `--${b}`,
    `${head.join("\r\n")}\r\n`,
    body,
    ...files.flatMap((f) => [`--${b}`, `${attachmentHeaders(f).join("\r\n")}\r\n`, foldBase64(f.bytes)]),
    `--${b}--\r\n`,
  ].join("\r\n");
}

/** users.messages.send `raw`: the message as UTF-8 bytes (headers are ASCII except internationalized addresses), base64url. */
export function rawForGmail(message: string): string {
  return bytesToB64url(new TextEncoder().encode(message));
}
