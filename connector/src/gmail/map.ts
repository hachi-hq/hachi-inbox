// Gmail API JSON -> J-Inbox protocol shapes. One thread = one chat (chatID gmail:<address>:<threadId>).
// Everything Gmail sends is untrusted: headers are decoded and sanitizeLine'd, bodies decoded in
// their charset (HTML-only mail through emailHtmlToText), sanitizeText'd and truncated. Drafts are
// the owner's unsent text: they never leave the Mac (only hasDraft).
//
// Decisions (design/gmail-plan.md "Model mapping"): title = subject of the thread's first message
// or "(no subject)"; isArchived = no message has INBOX; isLowPriority = a message carries
// CATEGORY_PROMOTIONS / SOCIAL / FORUMS. That is only a hint for a single thread: the lists and
// unread_summary ask Gmail (`category:primary`) and set it from the query, because Gmail shows
// most CATEGORY_UPDATES mail in Primary; isPinned = STARRED; type = group when more than one other
// person is on the thread; lastActivity = the newest message that is not a draft.
// Task #356 (2026-12-06, Gmail parity): mailCategory = the category label of the thread's newest email from
// someone else (else its newest email; CATEGORY_PERSONAL or none: primary); mailLabels = Gmail's system labels (protocol
// mail.ts MAIL_LABELS) on any of its emails, but SPAM and TRASH only when every email has it (a thread with one email
// put in the Trash from Gmail is still in the Inbox with the others) and DRAFT when it has a draft; an email's
// `unsubscribe` = its List-Unsubscribe (parseListUnsubscribe), on someone else's email read in full only.
import { isOwnAddress } from "./own.ts";
import {
  GMAIL_ATTACHMENT_ID_RE,
  GMAIL_ID_RE,
  GMAIL_NETWORK,
  MAX_ATTACHMENTS_PER_MESSAGE,
  MAX_NAME_LENGTH,
  MAX_EMAIL_TEXT_LENGTH,
  MAX_TITLE_LENGTH,
  emailHeaders,
  gmailAccountID,
  gmailAssetURL,
  gmailChatID,
  MAIL_LABELS,
  mailCategoryOfLabels,
  mimeType as mimeTypeSchema,
  parse,
  parseListUnsubscribe,
  sanitizeLine,
  sanitizeText,
  truncateText,
  type Attachment,
  type ChatSummary,
  type EmailHeaders,
  type MailCategory,
  type MailLabel,
  type MessageItem,
} from "@j-inbox/protocol";
import { b64urlToBytes, charsetOf, decodeCharset, decodeEntities, emailHtmlToText, hasVisibleText, headerText, parseAddressList, reflowPlain, splitQuoted } from "./mime.ts";

export type GPart = { partId?: string; mimeType?: string; filename?: string; headers?: { name?: string; value?: string }[]; body?: { size?: number; data?: string; attachmentId?: string }; parts?: GPart[] };
export type GMessage = { id?: string; threadId?: string; labelIds?: string[]; snippet?: string; internalDate?: string; payload?: GPart };
export type GThread = { id?: string; messages?: GMessage[] };

export const LOW_PRIORITY_LABELS = ["CATEGORY_PROMOTIONS", "CATEGORY_SOCIAL", "CATEGORY_FORUMS"] as const;
export const NO_SUBJECT = "(no subject)";
const MAX_PART_DEPTH = 12;
const MAX_BODY_BYTES = 4 * 1024 * 1024;

const isObj = (v: unknown): v is Record<string, any> => typeof v === "object" && v !== null && !Array.isArray(v);
const labels = (m: GMessage): string[] => (Array.isArray(m.labelIds) ? m.labelIds.filter((l): l is string => typeof l === "string") : []);
const has = (m: GMessage, l: string) => labels(m).includes(l);
export const isDraft = (m: GMessage) => has(m, "DRAFT");

export function header(p: GPart | undefined, name: string): string {
  if (!p || !Array.isArray(p.headers)) return "";
  const n = name.toLowerCase();
  for (const h of p.headers) if (isObj(h) && typeof h.name === "string" && h.name.toLowerCase() === n && typeof h.value === "string") return h.value;
  return "";
}

function walk(p: GPart | undefined, fn: (p: GPart) => boolean | void, depth = 0): void {
  if (!isObj(p) || depth > MAX_PART_DEPTH) return;
  if (fn(p) === true) return;
  if (Array.isArray(p.parts)) for (const c of p.parts) walk(c, fn, depth + 1);
}

const isFile = (p: GPart) => !!p.body?.attachmentId || (typeof p.filename === "string" && p.filename.length > 0) || /^\s*attachment/i.test(header(p, "Content-Disposition"));

function partText(p: GPart): string | null {
  const data = p.body?.data;
  if (typeof data !== "string" || data.length > MAX_BODY_BYTES * 2) return null;
  const bytes = b64urlToBytes(data);
  return bytes ? decodeCharset(bytes, charsetOf(header(p, "Content-Type"))) : null;
}

/**
 * The plain-text body (hard wrapping undone): the first text/plain part, else the first text/html part as
 * text; also when the plain part shows nothing (tags and invisible characters only, hasVisibleText) and
 * there is an HTML part. null for metadata-only messages.
 */
export function messageBody(payload: GPart | undefined): string | null {
  let plain: string | null = null;
  let html: string | null = null;
  walk(payload, (p) => {
    if (isFile(p)) return;
    const t = String(p.mimeType ?? "").toLowerCase();
    if (plain === null && t === "text/plain") plain = partText(p);
    else if (html === null && t === "text/html") html = partText(p);
    if (plain !== null && html !== null) return true;
  });
  if (plain !== null && (html === null || hasVisibleText(plain))) return reflowPlain((plain as string).replace(/\r\n?/g, "\n"));
  if (html !== null) return emailHtmlToText(html);
  return null;
}

/** Task #507: the first HTML part's HTML (no file), or null: a draft's, to take the signature block out of (mime.ts withoutSignatureBlock). */
export function messageHtml(payload: GPart | undefined): string | null {
  let html: string | null = null;
  walk(payload, (p) => {
    if (isFile(p)) return;
    if (String(p.mimeType ?? "").toLowerCase() === "text/html") html = partText(p);
    if (html !== null) return true;
  });
  return html;
}

/** Task #181: a message's files to forward (attachments with a name; not its text parts): name, type, size, where its bytes are. */
export function forwardParts(payload: GPart | undefined): GPart[] {
  const out: GPart[] = [];
  walk(payload, (p) => {
    if (!isFile(p) || !(typeof p.filename === "string" && p.filename.length > 0)) return;
    if (p.body?.attachmentId || typeof p.body?.data === "string") out.push(p);
  });
  return out;
}

function attachmentType(mime: string): Attachment["type"] {
  if (mime.startsWith("image/")) return "img";
  if (mime.startsWith("video/")) return "video";
  if (mime.startsWith("audio/")) return "audio";
  return "unknown";
}

function attachmentsOf(email: string, messageId: string, payload: GPart | undefined, onAsset?: (u: string) => void): Attachment[] {
  const out: Attachment[] = [];
  walk(payload, (p) => {
    if (out.length >= MAX_ATTACHMENTS_PER_MESSAGE) return true;
    const id = p.body?.attachmentId;
    if (typeof id !== "string" || !GMAIL_ATTACHMENT_ID_RE.test(id)) return;
    const mime = String(p.mimeType ?? "").toLowerCase();
    const a: Attachment = { type: attachmentType(mime) };
    const url = gmailAssetURL(email, messageId, id);
    a.url = url;
    onAsset?.(url);
    const m = parse(mimeTypeSchema, mime);
    if (m.ok) a.mimeType = m.value;
    const name = sanitizeLine(decodeEncodedName(p.filename ?? ""), 255);
    if (name) a.fileName = name;
    if (typeof p.body?.size === "number" && Number.isFinite(p.body.size) && p.body.size >= 0) a.fileSize = p.body.size;
    out.push(a);
  });
  return out;
}

function decodeEncodedName(v: string): string {
  return headerText(v, 255);
}

/**
 * An email's HTML parts (get_email_html): text/html that is no file, each part of a multipart/mixed
 * in order. Not what is inside an attached message: that is another email.
 */
export function htmlParts(payload: GPart | undefined): GPart[] {
  const out: GPart[] = [];
  const go = (p: GPart | undefined, depth: number) => {
    if (!isObj(p) || depth > MAX_PART_DEPTH) return;
    const t = String(p.mimeType ?? "").toLowerCase();
    if (t === "message/rfc822") return;
    const named = typeof p.filename === "string" && p.filename.length > 0;
    if (t === "text/html" && !named && !/^\s*attachment/i.test(header(p, "Content-Disposition")) && (typeof p.body?.data === "string" || typeof p.body?.attachmentId === "string")) out.push(p);
    if (Array.isArray(p.parts)) for (const c of p.parts) go(c, depth + 1);
  };
  go(payload, 0);
  return out;
}

/** One HTML part held in the message (Gmail may keep a very long one by attachmentId instead), in its charset. */
export const inlineHtmlOf = partText;
export const charsetOfPart = (p: GPart) => charsetOf(header(p, "Content-Type"));

/** A message's parts by Content-ID (cid: images come from these and from nowhere else). The first of an id wins. */
export function partsByContentId(payload: GPart | undefined): Map<string, GPart> {
  const out = new Map<string, GPart>();
  walk(payload, (p) => {
    const id = header(p, "Content-ID").trim().replace(/^<|>$/g, "");
    if (id && !out.has(id)) out.set(id, p);
  });
  return out;
}

/** Who checked the mail: Gmail's own receiving servers. An Authentication-Results anyone else wrote (a sender can write any header) says nothing. */
const GMAIL_AUTHSERV_ID = "mx.google.com";

/**
 * Whether Gmail found that the From address's domain passed DMARC (aligned), from `authResults`, the topmost
 * Authentication-Results of the message: Gmail adds its own above every header the sender wrote. Only when that one is
 * Gmail's (authserv-id mx.google.com) and says `dmarc=pass` with `header.from` the From address's domain. Anything else
 * (none, someone else's on top, fail, none, temperror, another domain): false, and no brand logo stands for the sender.
 */
export function dmarcPassed(authResults: string, fromAddress: string): boolean {
  const at = fromAddress.lastIndexOf("@");
  const domain = at > 0 ? fromAddress.slice(at + 1).toLowerCase() : "";
  if (!domain) return false;
  // RFC 8601: authserv-id [version] ; resinfo ; resinfo ..., with (comments) anywhere (Gmail's "(p=REJECT sp=REJECT dis=NONE)").
  let v = authResults.slice(0, 8000);
  for (let i = 0; i < 4 && v.includes("("); i++) v = v.replace(/\([^()]*\)/g, " ");
  const [id, ...results] = v.split(";");
  if (id?.trim().split(/\s+/)[0]?.toLowerCase() !== GMAIL_AUTHSERV_ID) return false;
  return results.some((r) => {
    if (!/^\s*dmarc\s*=\s*pass(?:\s|$)/i.test(r)) return false;
    const from = /(?:^|\s)header\.from\s*=\s*"?([^\s"]+)"?/i.exec(r)?.[1]?.toLowerCase();
    return !!from && from.slice(from.lastIndexOf("@") + 1) === domain;
  });
}

export function emailHeadersOf(payload: GPart | undefined): EmailHeaders {
  const from = parseAddressList(header(payload, "From"), 1)[0] ?? { address: "unknown@unknown.invalid" };
  const h: EmailHeaders = {
    subject: headerText(header(payload, "Subject"), MAX_TITLE_LENGTH),
    from,
    to: parseAddressList(header(payload, "To")),
    cc: parseAddressList(header(payload, "Cc")),
  };
  if (dmarcPassed(header(payload, "Authentication-Results"), from.address)) h.dmarcPass = true;
  return parse(emailHeaders, h).ok ? h : { subject: "", from: { address: from.address }, to: [], cc: [] };
}

function iso(ms: number): string {
  return new Date(ms).toISOString();
}

function dateOf(m: GMessage): number | null {
  const s = m.internalDate;
  if (typeof s !== "string" || !/^\d{1,15}$/.test(s)) return null;
  const n = Number(s);
  return n > 0 && n < 8.64e15 ? n : null;
}

export type GmailMapOptions = {
  onAsset?: (url: string) => void;
  /** A person's photo as an asset URL (people.ts PeoplePhotos.photoFor), or undefined: the account's contacts' photos. */
  photo?: (address: string) => string | undefined;
};

/** One Gmail message as a MessageItem (text from the body when the payload has one, else the snippet). */
export function mapGmailMessage(raw: unknown, email: string, o: GmailMapOptions = {}): MessageItem | null {
  if (!isObj(raw)) return null;
  const m = raw as GMessage;
  const at = dateOf(m);
  if (typeof m.id !== "string" || !GMAIL_ID_RE.test(m.id) || typeof m.threadId !== "string" || !GMAIL_ID_RE.test(m.threadId) || at === null) return null;
  const headers = emailHeadersOf(m.payload);
  const self = isOwnAddress(headers.from.address, email);
  const out: MessageItem = {
    id: m.id,
    chatID: gmailChatID(email, m.threadId),
    accountID: gmailAccountID(email),
    senderID: headers.from.address,
    senderName: sanitizeLine(headers.from.name ?? headers.from.address, MAX_NAME_LENGTH),
    timestamp: iso(at),
    sortKey: String(at),
    type: "TEXT",
    isSender: has(m, "SENT") || self,
    email: headers,
  };
  // Someone else's email: their photo from the owner's contacts, when there is one (the page then asks no one else).
  const pic = out.isSender ? undefined : o.photo?.(headers.from.address);
  if (pic) {
    out.senderAvatarURL = pic;
    o.onAsset?.(pic);
  }
  const body = messageBody(m.payload);
  const text = body ?? (typeof m.snippet === "string" ? decodeEntities(m.snippet) : "");
  if (text) {
    // The new part as text; the quoted history apart (shown folded, like Gmail's "•••").
    const { main, quoted } = body !== null ? splitQuoted(sanitizeText(text)) : { main: sanitizeText(text), quoted: "" };
    const t = truncateText(main.replace(/\s+$/, ""), MAX_EMAIL_TEXT_LENGTH);
    out.text = t.text;
    if (t.truncated) out.textTruncated = true;
    if (quoted) out.quotedText = truncateText(quoted, MAX_EMAIL_TEXT_LENGTH).text;
  }
  out.isUnread = has(m, "UNREAD");
  if (htmlParts(m.payload).length) out.hasHtml = true;
  // Task #356: how to leave the list this email came from (someone else's, never a draft: drafts never get here).
  const unsub = out.isSender ? null : parseListUnsubscribe(header(m.payload, "List-Unsubscribe"), header(m.payload, "List-Unsubscribe-Post"));
  if (unsub) out.unsubscribe = { ...(unsub.oneClick ? { oneClick: true as const } : {}), ...(unsub.url ? { url: unsub.url } : {}), ...(unsub.mailto ? { mailto: unsub.mailto.address } : {}) };
  const atts = attachmentsOf(email, m.id, m.payload, o.onAsset);
  if (atts.length) {
    out.attachments = atts;
    if (!out.text) out.type = atts[0]!.type === "img" ? "IMAGE" : "FILE";
  }
  if (!out.text && !atts.length) out.type = "TEXT";
  return out;
}

/** The thread's messages oldest first, drafts left out (the owner's unsent text stays on the Mac). */
export function threadMessages(t: GThread): GMessage[] {
  const list = Array.isArray(t.messages) ? t.messages.filter((m): m is GMessage => isObj(m) && dateOf(m) !== null) : [];
  return list.filter((m) => !isDraft(m)).sort((a, b) => dateOf(a)! - dateOf(b)! || (String(a.id) < String(b.id) ? -1 : 1));
}

/** Task #356: the email a thread's Gmail category is said from: its newest from someone else (or, none, its newest). */
export function categoryMessage(msgs: GMessage[], all: GMessage[]): GMessage | undefined {
  return [...msgs].reverse().find((m) => !has(m, "SENT")) ?? msgs.at(-1) ?? all.at(-1);
}

/**
 * Task #356: a thread's Gmail category by its labels: categoryMessage's category label. Task #395: only a first answer; Gmail
 * shows much CATEGORY_UPDATES mail in its Primary tab, and the source asks it (source.ts placePrimary).
 */
export function threadCategory(msgs: GMessage[], all: GMessage[]): MailCategory {
  const from = categoryMessage(msgs, all);
  return from ? mailCategoryOfLabels(labels(from)) : "primary";
}

/**
 * Task #395: what the source asks Gmail about a thread whose label says a category other than Primary: the Message-ID of the
 * email its category is said from (without <>), and that email's id and labels (what an answer is kept by). null: nothing
 * to ask (no such email, or a Message-ID Gmail's search could not take as one word).
 */
export function primaryAsk(t: GThread): { messageID: string; key: string } | null {
  const all = Array.isArray(t.messages) ? t.messages.filter(isObj) : [];
  const m = categoryMessage(threadMessages(t), all as GMessage[]);
  if (!m || typeof m.id !== "string") return null;
  const id = header(m.payload, "Message-ID").trim().replace(/^<|>$/g, "");
  if (!id || id.length > 250 || !/^[^\s<>(){}"',:\\]+@[^\s<>(){}"',:\\]+$/.test(id)) return null;
  return { messageID: id, key: `${m.id}\u0000${labels(m).filter((l) => l === "INBOX" || l.startsWith("CATEGORY_")).sort().join(",")}` };
}

/**
 * Task #508 (audit inbox-7): whether a list of Gmail's Primary tab (`in:inbox category:primary`, whatever else its query
 * asks) that has this thread has answered what primaryAsk would ask of it. Gmail matches a query per email, so the list
 * says only that some email of the thread is in the Inbox and in Primary; that email is the one the thread's category is
 * said from (categoryMessage) for sure when no other could be: the thread has exactly one email not sent by the owner, and
 * no other email of it is in the Inbox (the owner's own, sent to themselves, would be: read or unread).
 */
export function primaryListAnswersAsk(t: GThread): boolean {
  const all = Array.isArray(t.messages) ? (t.messages.filter(isObj) as GMessage[]) : [];
  const others = threadMessages(t).filter((m) => !has(m, "SENT"));
  if (others.length !== 1) return false;
  const m = others[0]!;
  return has(m, "INBOX") && all.every((x) => x === m || !has(x, "INBOX"));
}

/** Task #356: a thread's system labels (mail.ts MAIL_LABELS): any email's, SPAM and TRASH only every email's, DRAFT when it has a draft. */
export function threadLabels(msgs: GMessage[], all: GMessage[]): MailLabel[] {
  const out = new Set<MailLabel>();
  for (const m of msgs) for (const l of labels(m)) if (l === "INBOX" || l === "STARRED" || l === "SENT" || l === "IMPORTANT") out.add(l);
  for (const l of ["SPAM", "TRASH"] as const) if (msgs.length ? msgs.every((m) => has(m, l)) : all.some((m) => has(m, l))) out.add(l);
  if (all.some(isDraft)) out.add("DRAFT");
  return MAIL_LABELS.filter((l) => out.has(l));
}

/** One Gmail thread as a ChatSummary, with its newest message as the preview. */
export function mapGmailThread(raw: unknown, email: string, o: GmailMapOptions = {}): ChatSummary | null {
  if (!isObj(raw)) return null;
  const t = raw as GThread;
  if (typeof t.id !== "string" || !GMAIL_ID_RE.test(t.id)) return null;
  const all = Array.isArray(t.messages) ? t.messages.filter(isObj) : [];
  const msgs = threadMessages(t);
  if (!msgs.length && !all.length) return null;
  const first = msgs[0] ?? all[0]!;
  const last = msgs.at(-1) ?? null;
  const people = new Set<string>();
  for (const m of msgs) for (const n of ["From", "To", "Cc"]) for (const p of parseAddressList(header(m.payload, n))) if (p.address !== email) people.add(p.address);
  const subject = headerText(header(first.payload, "Subject"), MAX_TITLE_LENGTH);
  const newest = last ? dateOf(last) : Math.max(...all.map((m) => dateOf(m) ?? 0));
  const chat: ChatSummary = {
    id: gmailChatID(email, t.id),
    accountID: gmailAccountID(email),
    network: GMAIL_NETWORK,
    title: subject || NO_SUBJECT,
    type: people.size > 1 ? "group" : "single",
    unreadCount: msgs.filter((m) => has(m, "UNREAD")).length,
    isPinned: msgs.some((m) => has(m, "STARRED")),
    isMuted: false,
    isArchived: !msgs.some((m) => has(m, "INBOX")),
    isLowPriority: msgs.some((m) => LOW_PRIORITY_LABELS.some((l) => has(m, l))),
    lastActivity: newest ? iso(newest) : null,
    participantCount: people.size + 1,
    hasDraft: all.some(isDraft),
    mailCategory: threadCategory(msgs, all as GMessage[]),
    mailLabels: threadLabels(msgs, all as GMessage[]),
    // A row's preview carries no sender picture (the row's own avatarURL is the one shown).
    preview: last ? mapGmailMessage(last, email, { onAsset: o.onAsset }) : null,
  };
  // The row's picture: the person the page's row is about (web lib/media.ts threadPictureKey), the newest email's sender,
  // or, when that is the owner, the first person it went to.
  const p = chat.preview;
  const who = o.photo && p?.email ? (p.isSender ? p.email.to.find((x) => x.address !== email)?.address : p.email.from.address) : undefined;
  const pic = who ? o.photo!(who) : undefined;
  if (pic) {
    chat.avatarURL = pic;
    o.onAsset?.(pic);
  }
  return chat;
}

/** Epoch ms of a chat's last activity (0 when unknown). */
export function activityMs(c: ChatSummary): number {
  const t = c.lastActivity ? Date.parse(c.lastActivity) : NaN;
  return Number.isFinite(t) ? t : 0;
}
