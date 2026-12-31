// One Gmail account as a J-Inbox source: lists (as merge sources), reading a thread, search,
// unread summary, the writes (mark read, archive, reply-all draft and send, new email) and
// attachments. Every Gmail call goes through the account's GmailClient.
import {
  GMAIL_ID_RE,
  GMAIL_ATTACHMENT_ID_RE,
  GMAIL_NETWORK,
  LIST_SCAN_BUDGET_MS,
  MAX_CURSOR_LENGTH,
  MAX_PAGE_LIMIT,
  MAX_EMAIL_CID_IMAGE_BYTES,
  MAX_EMAIL_CID_TOTAL_BYTES,
  MAX_EMAIL_HTML_BYTES,
  MAX_EMAIL_RECIPIENTS,
  MAX_EMAIL_SUBJECT_LENGTH,
  MAX_EMAIL_TEXT_LENGTH,
  MAX_UPLOAD_BYTES,
  MIME_RE,
  gmailAccountID,
  gmailChatID,
  inMailFolder,
  isDraftRecipientName,
  isSafeUnsubscribeURL,
  mailFolderQuery,
  mailShownFor,
  makeError,
  MAX_SEND_TEXT_LENGTH,
  cleanMimeType,
  COPY_CHANGING_MESSAGE,
  DRAFT_BEING_SAVED_MESSAGE,
  DRAFT_CHANGED_MESSAGE,
  DRAFT_FILE_UNKNOWN_MESSAGE,
  DRAFT_GONE_MESSAGE,
  DRAFT_MORE_FILES_MESSAGE,
  DRAFT_MOVED_MESSAGE,
  DRAFT_UNSAVED_MESSAGE,
  DRAFT_UNSURE_MESSAGE,
  emailRecipient,
  MAIL_DRAFT_FILES_SHOWN,
  MAIL_FILE_REF_2,
  mailFileRefOf,
  parse,
  parseListUnsubscribe,
  recipientMatches,
  sanitizeFileName,
  sanitizeText,
  truncateText,
  type ActionParams,
  type EmailPerson,
  type MailDraftFile,
  type MailDraftView,
  type MailMirrorState,
  type MailRecipient,
  type ActionResult,
  type ChatSummary,
  type ErrorBody,
  type ListReadMark,
  type MailLabel,
  type MailLabelOp,
  type MessageItem,
} from "@j-inbox/protocol";
import { lookup } from "node:dns/promises";
import { isIP } from "node:net";
import { createHash } from "node:crypto";
import { SourceFailure, type MergeItem, type SourcePage } from "../merge.ts";
import { CursorTooLong, RequestAborted } from "../pager.ts";
import { unsent, WALK_PAGE_MORE_MS, type RequestContext } from "../actions.ts";
import { skipChats, skipRead } from "../skip-read.ts";
import type { GCall, GmailClient } from "./client.ts";
import { DraftCopies, refOf, type DraftCopy } from "./draft-copies.ts";
import { DraftFiles, type FileMark, type FileSeen } from "./draft-files.ts";
import { activityMs, charsetOfPart, forwardParts, header, htmlParts, inlineHtmlOf, isDraft, mapGmailMessage, mapGmailThread, messageBody, messageHtml, partsByContentId, primaryAsk, primaryListAnswersAsk, threadLabels, threadMessages, type GMessage, type GPart, type GThread } from "./map.ts";
import { cidReferences, imageDataUri, inlineCidImages, shownIfDiffers } from "./email-html.ts";
import { emailMarkdownToText } from "@j-inbox/protocol/email-markdown";
import { b64urlToBytes, besideSignature, buildMessage, decodeCharset, emailHtmlToText, forwardSubject, forwardText, headerText, insideSignature, madeHere, parseAddressList, rawForGmail, replyAllRecipients, replyReferences, replySenderRecipients, replySubject, signatureText, signedText, splitQuoted, withoutSignatureBlock, type OutgoingFile } from "./mime.ts";
import { sniffImageType } from "../media.ts";
import { GMAIL_BATCH_SIZE } from "./batch.ts";
import { ThreadMetaCache, keptThread } from "./meta-cache.ts";
import { CopySave, filePrint, mailPrint, markdownPrint, signPrint, wordsPrint, type CopyNow, type CopyPuts } from "./mirror-copy.ts";
import { accountAddresses, ownSendName, ownSignature, setOwnSignatures, signaturesOf } from "./own.ts";

/** Authentication-Results: whether Gmail found the sender's domain passed DMARC (map.ts dmarcPassed), for the list's sender pictures. */
const META_HEADERS = ["From", "To", "Cc", "Subject", "Date", "Message-ID", "Authentication-Results"];
/** How far back sentName looks: the newest sent mail may have gone out bare (J-Inbox's own, before it wrote a name). */
const SENT_NAME_MESSAGES = 10;
const REPLY_AUDIENCE_HEADERS = ["From", "To", "Cc", "Reply-To"];
const REPLY_HEADERS = [...REPLY_AUDIENCE_HEADERS, "Subject", "Message-ID", "References", "In-Reply-To"];
const MAX_REPLY_AUDIENCE_BYTES = 512 * 1024;
/**
 * Primary inbox: Gmail's own Primary tab (`category:primary`), which Gmail works out per account:
 * which tabs are on, and which Updates it shows in Primary. Never rebuild it from the category
 * labels: on an account with the Updates tab Gmail still puts most Updates mail in Primary.
 */
export const Q_PRIMARY = "in:inbox category:primary";
export const Q_LOW_PRIORITY = "in:inbox -category:primary";
/**
 * Task #508 (skipReadUpTo): Gmail is asked only for threads with an email after the owner's list mark (`after:` in epoch
 * seconds), so the older ones are never listed or read. `after:` is to the second, and Gmail's own reading of when an email
 * came: it is asked from this much before the mark, so an email after it is never missed; the few threads between are left
 * out here by their lastActivity (listFilterFor, unread), like any other at or before the mark.
 */
export const GMAIL_AFTER_SLACK_S = 60;
/**
 * Gmail's term for threads with an email after `upTo` (ms). Gmail matches a query per email: a thread whose newest email is
 * after the mark comes when that email matches the query's other terms too (an unread list: it is unread). One whose unread
 * emails are all from before the mark and whose newer email is not unread (most often the owner's own reply, which the cloud
 * reads as read) does not come, though its lastActivity is after the mark.
 */
export const gmailAfter = (upTo: number): string => `after:${Math.max(0, Math.floor(upTo / 1000) - GMAIL_AFTER_SLACK_S)}`;
const MAX_SCAN_PAGES = 5;
/** Task #508: Gmail's list call for a list's next pages asks for this many threads (threads.list's most; one call costs Gmail's quota the same). */
const LISTING_SIZE = 500;
/**
 * Task #508 (HAC-231, hachi's review): a page bigger than a caller can ask for (pageLimit, the cloud's walk of an agent's unread
 * chats) reads at most this many threads' metadata from Gmail, as a caller's page of MAX_PAGE_LIMIT would (about 2 s cold, at
 * Gmail's pace), and stops there at the first thread not read: the cloud waits a few seconds for it, so a cold page of 200
 * (about 8 s) would come too late and give nothing. Threads already kept (metaCache) cost nothing, so a warm page has them all.
 */
const WALK_PAGE_FETCHES = MAX_PAGE_LIMIT;
/** Task #508: a Gmail listing is kept this long for the list's next pages (listing)... */
const LISTING_KEPT_MS = 60_000;
/** ...the newest this many (a few lists paged at once, each a page token or two). */
const LISTINGS_KEPT = 16;
/** Task #508: one Gmail list call's answer (threads.list: ids, historyIds, the next page's token) and when it came. */
type Listing = { at: number; listed: { id: string; historyId?: string }[]; next: string | null };
/** Task #508: a new list's id (Pos.w): any safe integer, so one from before a restart is not taken for a new one. */
const newListID = (): number => Math.floor(Math.random() * Number.MAX_SAFE_INTEGER);
/** Task #395: Message-IDs asked of Gmail's Primary tab in one list call (placePrimary), and the answers kept. */
const PRIMARY_ASKS_AT_ONCE = 20;
const PRIMARY_KEPT_ENTRIES = 5000;
/** What reading a thread whole costs of Gmail's minute (client.ts unitsOf): threads.get, and the question of its Primary tab. */
const THREAD_UNITS = 130;
/** Emails' HTML (their cid: pictures in) kept in memory, here on the Mac and nowhere else: opening and folding an email again costs no Gmail quota. */
const HTML_KEPT_ENTRIES = 40;
/**
 * Task #392 (2026-12-08: an email's first open is slow, ~0.75 s for its content on a real account): the messages a
 * thread read just got whole from Gmail (read_chat asks threads.get format=full) kept a short while, so that the email's
 * HTML asked right after (the page asks it as the thread opens, or reads ahead) is made from them instead of a second
 * messages.get of the same message. Bounded by count and time, gone with the process.
 */
const FULL_KEPT_ENTRIES = 60;
const FULL_KEPT_MS = 2 * 60_000;
const HTML_KEPT_BYTES = 16 * 1024 * 1024;
const HTML_KEPT_MS = 10 * 60_000;
/** Emails' two versions compared in one read_chat at most; the rest wait for the next. Each answer is kept (meta-cache.ts shownOf). */
const AGREEMENT_MESSAGES_AT_ONCE = 30;
/** Between two emails compared, the event loop's turn: each is linear in its capped length, and a thread of big ones does not hold it. */
const yieldTurn = () => new Promise<void>((r) => setImmediate(r));

export type Out<T> = { ok: true; data: T } | { ok: false; error: ErrorBody };
const fail = (code: ErrorBody["code"], message: string): { ok: false; error: ErrorBody } => ({ ok: false, error: makeError(code, message) });

function must(r: GCall): any {
  if (!r.ok) throw new SourceFailure(r.error);
  return r.body;
}

const b64 = (s: string) => Buffer.from(s, "utf8").toString("base64url");
const unb64 = (s: string) => Buffer.from(s, "base64url").toString("utf8");
const scopeHash = (s: string) => createHash("sha256").update(s).digest().subarray(0, 9).toString("base64url");

/**
 * A place in a Gmail list: Gmail's page token (null = first page) and an offset in that page. Task #508: `w`, the list's id (a
 * first page starts one; its cursors carry it), whose kept Gmail listings its next pages read (listing). In the cursor's third
 * slot, which a connector from before reads and leaves (from before HAC-63 it held To do's count); one without (from before,
 * or left out of a merged cursor: compactGmailCursor) or one this connector does not know (from before a restart, or that
 * count) has none kept.
 */
type Pos = { t: string | null; o: number; w?: number };
function encodePos(p: Pos): string {
  const s = "g1." + b64(JSON.stringify(p.w === undefined ? [p.t, p.o] : [p.t, p.o, p.w]));
  if (s.length > MAX_CURSOR_LENGTH) throw new CursorTooLong();
  return s;
}
function decodePos(s: string | null): Pos | null {
  if (s === null) return { t: null, o: 0 };
  if (!s.startsWith("g1.")) return null;
  try {
    const v = JSON.parse(unb64(s.slice(3)));
    if (Array.isArray(v) && (v.length === 2 || (v.length === 3 && Number.isSafeInteger(v[2]) && v[2] >= 0)) && (v[0] === null || (typeof v[0] === "string" && v[0].length <= 512)) && Number.isSafeInteger(v[1]) && v[1] >= 0 && v[1] <= 500) return { t: v[0], o: v[1], ...(v.length === 3 ? { w: v[2] } : {}) };
  } catch {}
  return null;
}
/**
 * Task #508 (hachi's review: six Gmail accounts' list ids took a merged cursor past MAX_CURSOR_LENGTH): the same place without
 * the list id, which only spares the next page a Gmail list call (merge.ts). Any other cursor as it is.
 */
export function compactGmailCursor(s: string): string {
  const p = decodePos(s);
  return p && p.w !== undefined ? encodePos({ t: p.t, o: p.o }) : s;
}

export type ListFilter = {
  q: string;
  keep: (c: ChatSummary) => boolean;
  /** Set isLowPriority from the query (Gmail knows the tab; the labels only hint at it). */
  lowPriority?: boolean;
  /**
   * Task #395: what the query says of Gmail's Primary tab, so placePrimary need not ask: "primary", every thread it finds in
   * the Inbox is in it (category:primary); "other", none is (-category:primary).
   */
  placed?: "primary" | "other";
  /** Task #356: Spam and Trash are asked for (threads.list includeSpamTrash). */
  spamTrash?: boolean;
  /** Task #356: nothing can be in this list (Other mail with every category shown): Gmail is not asked. */
  empty?: boolean;
  /**
   * Task #508 (cloud-1): whether a listed thread has a read mark of its own (list_chats skipReadChats), by its id alone: `keep`
   * most likely leaves it out, so listThreads reads past it in the same batch instead of in a batch more.
   */
  marked?: (threadId: string) => boolean;
  /**
   * Task #508 (review of audit inbox-1): whether a thread `keep` left out was left out by its own read mark alone (the list
   * without the marks would have kept it). listThreads counts these as kept for when the page stops, past WALK_PAGE_MORE_MS.
   */
  leftOut?: (c: ChatSummary) => boolean;
};

/**
 * Gmail query and post-filter for list_chats params (network/accountIDs are routed before), for the account `email`.
 * Task #356: mailFolder is that Gmail folder (protocol mail.ts mailFolderQuery, kept by inMailFolder); with mailInbox,
 * inbox primary is the account's Inbox as the owner set it (Show in Inbox) and inbox low-priority its Other mail, by the
 * threads' labels, not Gmail's own Primary tab.
 */
export function listFilterFor(p: Partial<ActionParams<"list_chats">>, email?: string): ListFilter {
  const q: string[] = [];
  const keeps: ((c: ChatSummary) => boolean)[] = [];
  let lowPriority: boolean | undefined;
  let spamTrash: boolean | undefined;
  let placed: ListFilter["placed"];
  const shown = p.mailInbox && email ? mailShownFor(p.mailInbox, gmailAccountID(email)) : null;
  const folder = p.mailFolder ?? (shown && p.inbox === "primary" ? "inbox" : shown && p.inbox === "low-priority" ? "other" : undefined);
  if (folder) {
    const fq = mailFolderQuery(folder, shown ?? []);
    if (!fq) return { q: "", keep: () => false, empty: true };
    if (fq.q) q.push(fq.q);
    if (fq.spamTrash) spamTrash = true;
    keeps.push((c) => inMailFolder(c, folder, shown ?? []));
    // All chats and Low priority as before, their place said from the folder (the thread's own labels say the same).
    if (!p.mailFolder) lowPriority = folder === "other";
    if (folder === "other") placed = "other";
  } else if (p.inbox === "primary") q.push(Q_PRIMARY), keeps.push((c) => !c.isArchived), (lowPriority = false), (placed = "primary");
  else if (p.inbox === "low-priority") q.push(Q_LOW_PRIORITY), keeps.push((c) => !c.isArchived), (lowPriority = true), (placed = "other");
  else if (p.inbox === "archive") q.push("-in:inbox"), keeps.push((c) => c.isArchived);
  if (p.unreadOnly) q.push("is:unread"), keeps.push((c) => c.unreadCount > 0);
  if (p.pinnedOnly) q.push("is:starred"), keeps.push((c) => c.isPinned);
  if (p.type && p.type !== "any") keeps.push((c) => c.type === p.type);
  if (p.query) {
    // Words of the title: each as a quoted subject term, so Gmail operators in the text stay words.
    const words = p.query.split(/\s+/).map((w) => w.replace(/["{}()]/g, "")).filter(Boolean).slice(0, 20);
    for (const w of words) q.push(`subject:"${w}"`);
    keeps.push((c) => words.every((w) => c.title.toLowerCase().includes(w.toLowerCase())));
  }
  // Task #508: what the owner's list marks already read (skipReadUpTo) is not asked for, and left out here by lastActivity.
  const skip = skipRead(p.skipReadUpTo);
  const upTo = skip?.upTo(GMAIL_NETWORK) ?? null;
  if (skip && upTo !== null) q.push(gmailAfter(upTo)), keeps.push((c) => !skip.skips(c));
  // Task #508 (cloud-1): nor the threads their own marks read (skipReadChats): left out here, thread by thread. Never in the
  // query, so Gmail lists what it did and every place in its list (a cursor) is as without them.
  const chats = skipChats(p.skipReadChats);
  const others = [...keeps];
  if (chats) keeps.push((c) => !chats.skips(c));
  const marked = chats && email ? { marked: (threadId: string) => chats.marked(gmailChatID(email, threadId)) } : {};
  const leftOut = chats ? { leftOut: (c: ChatSummary) => chats.skips(c) && others.every((k) => k(c)) } : {};
  return { q: q.join(" "), keep: (c) => keeps.every((k) => k(c)), ...(lowPriority === undefined ? {} : { lowPriority }), ...(spamTrash ? { spamTrash } : {}), ...(placed ? { placed } : {}), ...marked, ...leftOut };
}

/**
 * Task #356: what an email the owner writes in Hachi may carry beyond a reply's text and one file: their own To and Cc
 * (a reply's, in place of the thread's people), Bcc, several files, a subject, and whether it is a Gmail draft.
 */
/** `signature` (task #507): the owner's Gmail signature, under the words of an email that goes now, or of a draft kept in Drafts (:#32). */
export type MailExtra = { to?: string[]; cc?: string[]; bcc?: string[]; subject?: string; files?: OutgoingFile[]; draft?: boolean; signature?: string };

/** Task #356: a Gmail draft's content as the page saves it (email_draft_save, a send with mailDraftId). */
export type DraftContent = {
  /** A reply in this thread; absent: a new email. */
  threadId?: string;
  draftId?: string;
  replyTo?: string;
  all?: boolean;
  to?: string[];
  cc?: string[];
  bcc?: string[];
  subject?: string;
  text: string;
  /** Refs of the draft's files that go. */
  drop?: readonly string[];
  /** New files (uploads), on top of the draft's own. */
  files?: OutgoingFile[];
  /** Task #633: the version of the draft the page shows: with another one in Gmail nothing is saved or sent (DRAFT_CHANGED_MESSAGE). */
  version?: string;
};

/** Task #507: the signature is read from Gmail again before a send when it was last read longer ago than this (the owner may just have changed it in Gmail). */
export const SIGNATURE_FRESH_MS = 60_000;

/** Task #356: the Markdown of the drafts saved from here, by draft id (the plain part Gmail keeps is its words without the marks). */
const DRAFT_WORDS_KEPT = 200;
/** The files of the drafts saved from here, kept for their next save (saveDraft): at most this many bytes, all drafts together (one draft's most)... */
const DRAFT_FILES_KEPT_BYTES = MAX_UPLOAD_BYTES;
/** ...and for this long after a save (an autosave comes 1.5 s after each pause in typing). */
const DRAFT_FILES_KEPT_MS = 10 * 60_000;
/** Tasks #610 and #633: a save of a draft that finds it changed in Gmail meanwhile reads it anew, this many times in all. */
const COPY_TRIES = 3;
/** Task #633: a page's read of a draft changed in Gmail waits this long at most for the bytes of its files (are they the ones known here?), out of the 15 s a read has. */
const DRAFT_COMPARE_MS = 6_000;
/** Task #356: an agent draft's mirror's place in Gmail, asked at most this often (draft_store_get with mail). */
export const MIRROR_CHECK_MS = 5_000;
/** A draft gone after a send of it that Gmail never answered (as the cloud's mailMaybeSent). */
export const DRAFT_MAYBE_SENT_MESSAGE = "This email may have been sent already. Look in Sent before trying again.";
/** Task #356: recipient suggestions' list of the owner's correspondents, made again at most this often. */
const CORRESPONDENTS_MS = 60_000;

/** Task #356: where an unsubscribe POST may go: these addresses are the owner's own network or no one's (never a list's). */
export function isPrivateAddress(ip: string): boolean {
  const v = ip.toLowerCase();
  if (isIP(v) === 4) {
    const [a, b] = v.split(".").map(Number) as [number, number];
    return a === 0 || a === 10 || a === 127 || (a === 100 && b >= 64 && b <= 127) || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 198 && (b === 18 || b === 19)) || a >= 224;
  }
  if (isIP(v) === 6) {
    if (v === "::" || v === "::1") return true;
    const mapped = /^::ffff:(\d+\.\d+\.\d+\.\d+)$/.exec(v);
    if (mapped) return isPrivateAddress(mapped[1]!);
    return /^(?:fc|fd|fe[89ab]|ff)/.test(v);
  }
  return true;
}

/** Task #356: how long an unsubscribe POST may take. */
export const UNSUBSCRIBE_TIMEOUT_MS = 10_000;

export type GmailSource = ReturnType<typeof createGmailSource>;

/** A draft's file, with its bytes. */
/** `file.ref`: of the form of before (draft-copies.ts keeps those); a page gets its mark's (draft-files.ts). `kind`: that of its mark. */
type KeptFile = { file: MailDraftFile; kind: string; bytes: Uint8Array };

export function createGmailSource(o: {
  email: string;
  client: GmailClient;
  scan?: { maxPages?: number; budgetMs?: number };
  now?: () => number;
  metaCache?: ThreadMetaCache;
  htmlKeptMs?: number;
  /** People's photos by address (people.ts): senderAvatarURL on emails, avatarURL on threads. */
  photo?: (address: string) => string | undefined;
  /** Task #356: RFC 8058's unsubscribe POST (tests: a fake list's server). Default fetch. */
  unsubscribeFetch?: typeof fetch;
  /** Task #356: a list's host's addresses, to refuse one on the owner's own network (tests: a fake). Default DNS. */
  resolveHost?: (host: string) => Promise<string[]>;
  /** Task #356 (recipient suggestions): the account's Google contacts and Other contacts (people.ts PeoplePhotos.contacts), address -> name. */
  contacts?: () => ReadonlyMap<string, string>;
  /** Task #508 (HAC-231): every change counted here (a write, the poller's history) may change what a list answers, and a failed Primary check leaves one unsure (agent-copy.ts). */
  listsChanged?: () => void;
  /** Task #612: what is known of each draft saved and sent from here (draft-copies.ts). Default: this process's memory only. */
  draftCopies?: DraftCopies;
  /** Task #633: which file is which on those drafts (draft-files.ts). Default: this process's memory only. */
  draftFiles?: DraftFiles;
}) {
  const { email } = o;
  const now = o.now ?? Date.now;
  // Task #508: a change of this account's mail the inbox made or heard of (a write here; the poller's history, historyChanged)
  // ends every kept Gmail listing, and any still being asked for is not kept (listing).
  let changes = 0;
  const changed = () => {
    changes++;
    listings.clear();
    o.listsChanged?.();
  };
  const writing = async <T>(w: Promise<T>): Promise<T> => {
    changed();
    try {
      return await w;
    } finally {
      changed();
    }
  };
  const client: GmailClient = {
    ...o.client,
    write: (path, body, ctx) => writing(o.client.write(path, body, ctx)),
    put: (path, body, ctx) => writing(o.client.put(path, body, ctx)),
    del: (path, ctx) => writing(o.client.del(path, ctx)),
  };
  const opts = (ctx: RequestContext) => ({ signal: ctx.signal });

  function checkTime(ctx: RequestContext) {
    if (ctx.signal?.aborted) throw new RequestAborted();
  }

  // Thread metadata by id, valid while the thread's historyId (from threads.list) is unchanged: the
  // inbox lists the same threads again and again, and each fetch costs Gmail quota. The service
  // shares one cache, kept on disk (meta-cache.ts), across its accounts.
  const metaCache = o.metaCache ?? new ThreadMetaCache();
  const metaPath = (id: string) => client.path(["threads", id], { format: "metadata", metadataHeaders: META_HEADERS });

  /**
   * Metadata of many threads: cached ones as they are, the rest in Gmail batch requests (`asked`: how many). null = gone (404).
   * `asListed` (task #508, review of audit inbox-7): the ids Gmail has just answered at the historyId their listing said, so
   * whose labels are the ones the listing's query matched. Not a cached one: it may have been asked after a listing older than
   * itself, and is kept by that listing's historyId all the same.
   */
  async function threadMetas(ids: string[], historyOf: (id: string) => string | undefined, ctx: RequestContext, asked?: (n: number) => void, asListed?: Set<string>): Promise<(GThread | null)[]> {
    const out: (GThread | null | undefined)[] = ids.map((id) => metaCache.get(email, id, historyOf(id)) ?? undefined);
    const missing = ids.map((_, i) => i).filter((i) => out[i] === undefined);
    asked?.(missing.length);
    for (let k = 0; k < missing.length; k += GMAIL_BATCH_SIZE) {
      checkTime(ctx);
      const part = missing.slice(k, k + GMAIL_BATCH_SIZE);
      const got = await client.batchGet(part.map((i) => metaPath(ids[i]!)), opts(ctx));
      part.forEach((i, j) => {
        const r = got[j]!;
        if (!r.ok && r.error.code === "NOT_FOUND") return void (out[i] = null);
        const raw = must(r);
        if (asListed && typeof raw?.historyId === "string" && raw.historyId === historyOf(ids[i]!)) asListed.add(ids[i]!);
        // The same shape whether it came from Gmail now or from the cache later.
        out[i] = metaCache.set(email, ids[i]!, historyOf(ids[i]!), raw) ?? keptThread(raw) ?? (raw as GThread);
      });
    }
    return out as (GThread | null)[];
  }

  /**
   * Task #395 (2026-12-08: a Stripe Tax setup email in Other mail, while his Gmail shows it in its Primary tab): Gmail
   * shows much of the mail it tags CATEGORY_UPDATES (and nothing else) in its Primary tab, and says so only in its search
   * (`category:primary`). Each thread here in the Inbox whose label says a category other than Primary is asked about, by
   * its category email's Message-ID, PRIMARY_ASKS_AT_ONCE in one list call (ids only); one Gmail shows in Primary is said
   * Primary (mailCategory, and not low priority). `placed`: the list's query already said it (ListFilter.placed). An answer
   * is kept by the email's id and its Inbox and category labels (one Gmail moves to another tab is asked again). Gmail failing
   * to answer leaves the label's category, as before. Task #508: a list of the Primary tab is such an answer too, kept when it
   * is exact (below).
   */
  const primaryKnown = new Map<string, boolean>();
  function keepPrimary(key: string, v: boolean) {
    primaryKnown.delete(key);
    primaryKnown.set(key, v);
    if (primaryKnown.size > PRIMARY_KEPT_ENTRIES) primaryKnown.delete(primaryKnown.keys().next().value!);
  }
  async function placePrimary(found: { chat: ChatSummary; thread: GThread; asListed?: boolean }[], ctx: RequestContext, placed?: ListFilter["placed"]): Promise<void> {
    const setPrimary = (c: ChatSummary) => ((c.mailCategory = "primary"), (c.isLowPriority = false));
    const ask: { chat: ChatSummary; messageID: string; key: string }[] = [];
    for (const { chat, thread, asListed } of found) {
      const l = chat.mailLabels;
      if (!chat.mailCategory || chat.mailCategory === "primary" || !l?.includes("INBOX") || l.includes("SPAM") || l.includes("TRASH")) continue;
      if (placed === "other") continue;
      if (placed === "primary") {
        setPrimary(chat);
        // Task #508 (audit inbox-7): the list's query has just said what a read of this thread would ask Gmail next (a first
        // read_chat after an unread list): remembered as that answer, but only when it is that answer for sure (map.ts
        // primaryListAnswersAsk: the email the query matched can only be the one the question is about). Review: and only when
        // these labels are the ones the query matched (`asListed`: Gmail answered the thread at the historyId its listing said):
        // a page may read a listing up to LISTING_KEPT_MS old, and the email may have moved to another tab since.
        const a = asListed && primaryListAnswersAsk(thread) ? primaryAsk(thread) : null;
        if (a) keepPrimary(a.key, true);
        continue;
      }
      const a = primaryAsk(thread);
      if (!a) continue;
      const known = primaryKnown.get(a.key);
      if (known !== undefined) {
        if (known) setPrimary(chat);
      } else ask.push({ chat, ...a });
    }
    for (let k = 0; k < ask.length; k += PRIMARY_ASKS_AT_ONCE) {
      const part = ask.slice(k, k + PRIMARY_ASKS_AT_ONCE);
      let inPrimary: Set<string>;
      try {
        // Task #651: with OR, never in braces: Gmail's API finds nothing for two or more rfc822msgid: in {…} (read on a live
        // account, 2026-12-30), so emails asked about together were all said to be in no Primary tab.
        inPrimary = new Set((await threadIDs(`in:inbox category:primary (${part.map((a) => `rfc822msgid:${a.messageID}`).join(" OR ")})`, null, ctx)).ids);
      } catch (e) {
        if (e instanceof RequestAborted) throw e;
        // Task #508 (HAC-231): not known whether these are in Primary, and the answer does not say so (no failedSources): a
        // list may leave them out. Counted as a change, so no copy of an answer worked out now is kept (agent-copy.ts).
        o.listsChanged?.();
        return;
      }
      for (const a of part) {
        const yes = inPrimary.has(a.chat.id.slice(a.chat.id.lastIndexOf(":") + 1));
        keepPrimary(a.key, yes);
        if (yes) setPrimary(a.chat);
      }
    }
  }

  /**
   * Task #508 (HAC-231: an agent's unread count walks the unread list's pages one after another, and each Gmail list call
   * took about 0.4 s whatever its size): Gmail's listing of a list's threads from a page token, by the list's id (Pos.w), query
   * and token. One kept from the list's page before is read, LISTING_KEPT_MS at most, when it reaches the place (a shorter one
   * would skip to its own next token and list again what came before), unless this account's mail changed since (`changes`)
   * or Google refused its access (client.refusals). Each listing asked is kept unless either happened while it was asked, the
   * newest LISTINGS_KEPT.
   */
  const listings = new Map<string, Listing & { changes: number; refusals: number }>();
  async function listing(filter: ListFilter, pos: Pos, size: number, ctx: RequestContext): Promise<Listing> {
    const key = pos.w === undefined ? null : JSON.stringify([pos.w, filter.q, !!filter.spamTrash, pos.t]);
    const had = key === null ? undefined : listings.get(key);
    if (had && now() - had.at < LISTING_KEPT_MS && had.changes === changes && had.refusals === client.refusals() && (pos.o < had.listed.length || had.next === null)) return had;
    const asked = { changes, refusals: client.refusals() };
    const list = must(await client.get(client.path(["threads"], { q: filter.q || undefined, maxResults: String(size), pageToken: pos.t ?? undefined, includeSpamTrash: filter.spamTrash ? "true" : undefined }), opts(ctx)));
    const got: Listing = {
      at: now(),
      listed: Array.isArray(list?.threads)
        ? list.threads.filter((t: any) => typeof t?.id === "string").map((t: any) => ({ id: t.id, ...(typeof t.historyId === "string" && t.historyId ? { historyId: t.historyId } : {}) }))
        : [],
      next: typeof list?.nextPageToken === "string" && list.nextPageToken ? list.nextPageToken : null,
    };
    if (key !== null && asked.changes === changes && asked.refusals === client.refusals()) {
      listings.delete(key);
      listings.set(key, { ...got, ...asked });
      while (listings.size > LISTINGS_KEPT) listings.delete(listings.keys().next().value!);
    }
    return got;
  }

  /**
   * Threads matching `filter`, newest first, from the list position `cursor`: up to `limit` kept
   * chats, scanning at most a few Gmail pages. A merge source page.
   */
  async function listThreads(filter: ListFilter, cursor: string | null, limit: number, ctx: RequestContext): Promise<SourcePage<ChatSummary>> {
    const start = decodePos(cursor);
    if (!start) throw new SourceFailure(makeError("BAD_PARAMS", "cursor is not from this list."));
    if (filter.empty) return { items: [], hasMore: false, cursorAfter: () => null };
    const t0 = now();
    const budget = o.scan?.budgetMs ?? LIST_SCAN_BUDGET_MS;
    const maxPages = o.scan?.maxPages ?? MAX_SCAN_PAGES;
    const kept: { item: MergeItem<ChatSummary>; after: Pos }[] = [];
    // Task #508: the list's id: a first page starts one, and so does a cursor without one (from before, or left out of a merged
    // cursor), which then asks Gmail for what it shows, as a first page does (with no list id the next page may well have none
    // either); one from a connector before a restart (not known here) goes on as it is. Its next pages read what it lists.
    const fresh = cursor === null || start.w === undefined;
    const w = fresh ? newListID() : start.w!;
    let pos: Pos = { ...start, w };
    let hasMore = false;
    let resume: Pos | null = null;
    // Task #508 (HAC-231): a page the cloud asks for itself (pageLimit, up to MAX_WALK_PAGE_LIMIT; only its walk of an agent's
    // unread chats asks more than MAX_PAGE_LIMIT) asks Gmail for LISTING_SIZE threads at once: one listing for its first page
    // instead of two, and (audit inbox-2) the walk's next pages read that listing too (listing: the same list id, a minute at
    // most, no change and no refusal since) instead of asking Gmail again past the page's own size. One list call costs
    // Gmail's quota the same whatever its size. A caller's own page (up to MAX_PAGE_LIMIT) asks what it did.
    const pageSize = limit > MAX_PAGE_LIMIT ? LISTING_SIZE : Math.min(LISTING_SIZE, Math.max(limit + 5, 20));
    const over = () => now() - t0 >= budget || (ctx.deadline !== undefined && now() >= ctx.deadline);
    // hachi's review (HAC-231): a page bigger than a caller's reads at most WALK_PAGE_FETCHES threads from Gmail.
    const fetchCap = limit > MAX_PAGE_LIMIT ? WALK_PAGE_FETCHES : Number.POSITIVE_INFINITY;
    let fetched = 0;
    let read = false;
    // Task #508 (review of audit inbox-1): the threads their own marks left out (filter.leftOut) count as kept for when the page
    // stops, past WALK_PAGE_MORE_MS: a page with the marks then reads about the threads a page without them does (the room waits
    // only a few seconds for its pages), with fewer kept, and goes on from the first thread it did not look at.
    let leftOut = 0;
    const enough = () => filter.leftOut !== undefined && kept.length + leftOut >= limit && now() - t0 >= WALK_PAGE_MORE_MS;
    for (let pages = 1; ; pages++) {
      checkTime(ctx);
      // Task #508: a list's first page asks Gmail for what it shows (from a cursor without a list id, as far as its place and
      // what it shows: hachi's review, a place past this page's size, from a bigger page or a listing of 500); its next pages
      // ask for LISTING_SIZE at once, and read the listing kept from the page before when it has their place (listing).
      const { listed, next } = await listing(filter, pos, fresh && pages === 1 ? Math.min(LISTING_SIZE, pos.o + pageSize) : LISTING_SIZE, ctx);
      const ids = listed.map((t) => t.id);
      const historyOf = new Map(listed.map((t) => [t.id, t.historyId]));
      let i = pos.o;
      let stopped = false;
      while (i < ids.length && kept.length < limit) {
        // hachi's review (task #508): a long listing with few chats kept (a filter on the computer) stops at the budget between
        // its batches, at the first thread not looked at; at least one batch a call.
        if (read && (over() || fetched >= fetchCap || enough())) {
          stopped = true;
          break;
        }
        read = true;
        // Task #508 (cloud-1): a thread with a read mark of its own is most likely left out (filter.marked), so it does not
        // count against what is still wanted: the batch goes on past it, within the same most.
        const most = Math.min(GMAIL_BATCH_SIZE, fetchCap - fetched);
        let size = Math.min(most, limit - kept.length + 2);
        if (filter.marked) for (let n = 0; n < size && size < most && i + size < ids.length; n++) if (filter.marked(ids[i + n]!)) size++;
        const chunk = ids.slice(i, i + size);
        const asListed = new Set<string>();
        const got = await threadMetas(chunk, (id) => historyOf.get(id), ctx, (n) => (fetched += n), asListed);
        const mapped = got.map((t, j) => {
          const urls: string[] = [];
          const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
          return { t, chat, urls, asListed: asListed.has(chunk[j]!) };
        });
        await placePrimary(
          mapped.flatMap((m) => (m.chat && m.t ? [{ chat: m.chat, thread: m.t, asListed: m.asListed }] : [])),
          ctx,
          filter.placed,
        );
        for (let j = 0; j < chunk.length; j++) {
          const idx = i + j;
          const after: Pos = idx + 1 < ids.length ? { t: pos.t, o: idx + 1, w } : next ? { t: next, o: 0, w } : { t: pos.t, o: ids.length, w };
          const { chat, urls } = mapped[j]!;
          if (chat && filter.lowPriority !== undefined) chat.isLowPriority = filter.lowPriority;
          if (chat && filter.keep(chat)) kept.push({ item: { value: chat, time: activityMs(chat), key: chat.id, urls }, after });
          else if (chat && filter.leftOut?.(chat)) leftOut++;
          if (kept.length >= limit) {
            hasMore = idx + 1 < ids.length || !!next;
            resume = hasMore ? after : null;
            break;
          }
        }
        if (kept.length >= limit) break;
        i += chunk.length;
      }
      if (kept.length >= limit) break;
      if (stopped) {
        hasMore = true;
        resume = { t: pos.t, o: i, w };
        break;
      }
      if (!next) {
        hasMore = false;
        resume = null;
        break;
      }
      pos = { t: next, o: 0, w };
      if (pages >= maxPages || now() - t0 >= budget || (ctx.deadline !== undefined && now() >= ctx.deadline) || enough()) {
        hasMore = true;
        resume = pos;
        break;
      }
    }
    const items = kept.map((k) => k.item);
    return {
      items,
      hasMore,
      cursorAfter: (n) => {
        if (n < items.length) return n > 0 ? encodePos(kept[n - 1]!.after) : encodePos({ ...start, w });
        return hasMore && resume ? encodePos(resume) : null;
      },
    };
  }

  /** Ids of the threads Gmail lists for a query, one page: a list call, no thread read (10 quota units per 100 threads). */
  async function threadIDs(q: string, pageToken: string | null, ctx: RequestContext): Promise<{ ids: string[]; next: string | null }> {
    checkTime(ctx);
    const list = must(await client.get(client.path(["threads"], { q, maxResults: "100", pageToken: pageToken ?? undefined }), opts(ctx)));
    const ids: string[] = Array.isArray(list?.threads) ? list.threads.map((t: any) => t?.id).filter((id: unknown): id is string => typeof id === "string" && GMAIL_ID_RE.test(id)) : [];
    return { ids, next: typeof list?.nextPageToken === "string" && list.nextPageToken ? list.nextPageToken : null };
  }

  /**
   * Unread chats in the primary inbox, newest first (unread_summary). Task #508: without those the owner's list marks
   * (`skipReadUpTo`) already read: Gmail is asked only for threads with an email after the mark (gmailAfter).
   */
  async function unread(limit: number, ctx: RequestContext, skipReadUpTo?: readonly ListReadMark[]): Promise<{ items: MergeItem<ChatSummary>[]; truncated: boolean }> {
    const skip = skipRead(skipReadUpTo);
    const upTo = skip?.upTo(GMAIL_NETWORK) ?? null;
    const q = `is:unread ${Q_PRIMARY}${upTo === null ? "" : ` ${gmailAfter(upTo)}`}`;
    const page = await listThreads({ q, keep: (c) => c.unreadCount > 0 && !c.isArchived && !skip?.skips(c), lowPriority: false, placed: "primary" }, null, limit, ctx);
    return { items: page.items, truncated: page.hasMore };
  }

  /** read_chat: the thread, newest messages first in pages of `limit`, returned oldest first. */
  async function readThread(threadId: string, cursor: string | undefined, limit: number, ctx: RequestContext): Promise<Out<{ chat: ChatSummary; items: MessageItem[]; offsets: { total: number; from: number; slice: number }; urls: string[][]; chatURLs: string[] }>> {
    const scope = scopeHash(`read_chat\u0000${gmailChatID(email, threadId)}`);
    let offset = 0;
    if (cursor !== undefined) {
      const m = /^jg\.([A-Za-z0-9_-]{1,64})$/.exec(cursor);
      let v: any = null;
      try {
        v = m ? JSON.parse(unb64(m[1]!)) : null;
      } catch {}
      if (!v || v.s !== scope || !Number.isSafeInteger(v.o) || v.o < 0) return fail("BAD_PARAMS", "cursor is not from this chat.");
      offset = v.o;
    }
    // Task #392: an email's HTML asked meanwhile waits for this read and is made from what it gets (emailHtml).
    let readDone = () => {};
    const reading = new Promise<void>((done) => (readDone = done));
    threadReads.set(threadId, reading);
    let r: Awaited<ReturnType<typeof client.get>>;
    try {
      r = await client.get(client.path(["threads", threadId], { format: "full" }), opts(ctx));
      if (r.ok) keepFull(threadId, threadMessages(r.body as GThread));
    } finally {
      // Always: an HTML ask waiting on this read goes on (to its own fetch when this one failed).
      if (threadReads.get(threadId) === reading) threadReads.delete(threadId);
      readDone();
    }
    if (!r.ok) return r;
    const t = r.body as GThread;
    const chatURLs: string[] = [];
    const chat = mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => chatURLs.push(u) });
    if (!chat) return fail("NOT_FOUND", "This email thread is empty or was deleted.");
    await placePrimary([{ chat, thread: t }], ctx);
    const msgs = threadMessages(t);
    const end = Math.max(0, msgs.length - offset);
    const startAt = Math.max(0, end - limit);
    const urls: string[][] = [];
    const items: MessageItem[] = [];
    for (const m of msgs.slice(startAt, end)) {
      const u: string[] = [];
      const item = mapGmailMessage(m, email, { photo: o.photo, onAsset: (x) => u.push(x) });
      if (item) items.push(item), urls.push(u);
    }
    await showWhatTheOwnerSees(msgs, chat.preview ? [...items, chat.preview] : items);
    return { ok: true, data: { chat, items, offsets: { total: msgs.length, from: offset, slice: end - startAt }, urls, chatURLs } };
  }

  function readCursor(threadId: string, newOffset: number): string {
    return "jg." + b64(JSON.stringify({ o: newOffset, s: scopeHash(`read_chat\u0000${gmailChatID(email, threadId)}`) }));
  }

  /**
   * Messages matching a Gmail query, newest first, as a merge source page; chats of the returned messages in `chats`.
   * Task #508 (audit inbox-3): messages.list says each hit's thread, and threads.get format=metadata answers every email of a
   * thread with the headers, labels and snippet messages.get format=metadata would. So one batch of thread reads gives both
   * the hits and their chats' rows, where a batch of message reads and then a batch of thread reads did. `keepChat`: a search
   * in given chats reads only those threads (`keep` then leaves the same messages as before). What Gmail answers here is used
   * for this page and kept nowhere: not in the sealed metadata cache (meta-cache.ts, on disk: searched mail, old and archived
   * too, is never written there) and in no other one.
   */
  async function search(q: string, keep: (m: MessageItem) => boolean, cursor: string | null, limit: number, ctx: RequestContext, chats: Map<string, { chat: ChatSummary; urls: string[] }>, keepChat?: (chatID: string) => boolean): Promise<SourcePage<MessageItem>> {
    const start = decodePos(cursor);
    if (!start) throw new SourceFailure(makeError("BAD_PARAMS", "cursor is not from this search."));
    checkTime(ctx);
    const pageSize = Math.min(100, Math.max(limit + 5, 20));
    const list = must(await client.get(client.path(["messages"], { q, maxResults: String(pageSize), pageToken: start.t ?? undefined }), opts(ctx)));
    const refs: { id: string; threadId: string }[] = Array.isArray(list?.messages) ? list.messages.filter((m: any) => typeof m?.id === "string" && typeof m?.threadId === "string") : [];
    const next: string | null = typeof list?.nextPageToken === "string" && list.nextPageToken ? list.nextPageToken : null;
    const slice = refs.slice(start.o, start.o + limit);
    // The hits' threads, each once, as Gmail answers them (null: gone).
    const wanted = [...new Set(slice.map((r) => r.threadId))].filter((id) => !keepChat || keepChat(gmailChatID(email, id)));
    const answers = new Map<string, any>();
    const readThreads = async (ids: string[]) => {
      for (let k = 0; k < ids.length; k += GMAIL_BATCH_SIZE) {
        checkTime(ctx);
        const part = ids.slice(k, k + GMAIL_BATCH_SIZE);
        const got = await client.batchGet(part.map(metaPath), opts(ctx));
        part.forEach((id, j) => answers.set(id, !got[j]!.ok && got[j]!.error.code === "NOT_FOUND" ? null : must(got[j]!)));
      }
    };
    await readThreads(wanted);
    const inThread = (r: { id: string; threadId: string }): GMessage | null => {
      const all: unknown = answers.get(r.threadId)?.messages;
      return (Array.isArray(all) ? (all.find((m) => m?.id === r.id) as GMessage | undefined) : undefined) ?? null;
    };
    // A hit its thread's answer does not have, or whose thread is gone (Gmail may have put the email in another thread since it
    // listed it), is asked for alone, as every hit was before.
    const stray = slice.filter((r) => answers.has(r.threadId) && !inThread(r));
    const alone = new Map<string, GMessage | null>();
    for (let k = 0; k < stray.length; k += GMAIL_BATCH_SIZE) {
      checkTime(ctx);
      const part = stray.slice(k, k + GMAIL_BATCH_SIZE);
      const got = await client.batchGet(part.map((r) => client.path(["messages", r.id], { format: "metadata", metadataHeaders: META_HEADERS })), opts(ctx));
      part.forEach((r, j) => alone.set(r.id, !got[j]!.ok && got[j]!.error.code === "NOT_FOUND" ? null : (must(got[j]!) as GMessage)));
    }
    const kept: { item: MergeItem<MessageItem>; after: Pos }[] = [];
    for (let j = 0; j < slice.length; j++) {
      const idx = start.o + j;
      const after: Pos = idx + 1 < refs.length ? { t: start.t, o: idx + 1 } : next ? { t: next, o: 0 } : { t: start.t, o: refs.length };
      const raw = inThread(slice[j]!) ?? alone.get(slice[j]!.id);
      if (!raw || isDraft(raw)) continue;
      const urls: string[] = [];
      const m = mapGmailMessage(raw, email, { photo: o.photo, onAsset: (u) => urls.push(u) });
      if (!m || !keep(m)) continue;
      kept.push({ item: { value: m, time: Number(m.sortKey), key: `${m.chatID}\u0000${m.id}`, urls }, after });
    }
    // The chats of these messages, from the same answers, in the shape a list's kept metadata has (keptThread; a thread too
    // big for it as Gmail answered).
    const threads = [...new Set(kept.map((k) => k.item.value.chatID))].filter((id) => !chats.has(id));
    // Review of audit inbox-3: a hit asked for alone says its thread itself; one not read above (Gmail put the email in
    // another thread since it listed it) is read now, one batch more, as the old path read every hit's thread.
    await readThreads(threads.map((chatID) => chatID.slice(chatID.lastIndexOf(":") + 1)).filter((id) => !answers.has(id)));
    const found: { chatID: string; chat: ChatSummary; thread: GThread; urls: string[] }[] = [];
    for (const chatID of threads) {
      const raw = answers.get(chatID.slice(chatID.lastIndexOf(":") + 1));
      const t = raw ? (keptThread(raw) ?? (raw as GThread)) : null;
      const urls: string[] = [];
      const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
      if (chat && t) found.push({ chatID, chat: { ...chat, preview: null }, thread: t, urls });
    }
    await placePrimary(found, ctx);
    for (const f of found) chats.set(f.chatID, { chat: f.chat, urls: f.urls });
    const items = kept.filter((k) => chats.has(k.item.value.chatID));
    const consumedAll = start.o + slice.length;
    const hasMore = consumedAll < refs.length || !!next;
    const resume: Pos | null = consumedAll < refs.length ? { t: start.t, o: consumedAll } : next ? { t: next, o: 0 } : null;
    return {
      items: items.map((k) => k.item),
      hasMore,
      cursorAfter: (n) => {
        if (n < items.length) return n > 0 ? encodePos(items[n - 1]!.after) : cursor === null ? encodePos({ t: null, o: 0 }) : cursor;
        return hasMore && resume ? encodePos(resume) : null;
      },
    };
  }

  async function modifyThread(threadId: string, add: string[], remove: string[], ctx: RequestContext): Promise<Out<null>> {
    const r = await client.write(client.path(["threads", threadId, "modify"]), { addLabelIds: add, removeLabelIds: remove }, opts(ctx));
    return r.ok ? { ok: true, data: null } : r;
  }

  /**
   * Task #356: email_label: star / unstar (STARRED on every email, as threads.modify does), trash / untrash (Gmail's own
   * threads.trash / untrash), spam (SPAM, out of INBOX), not_spam (out of SPAM, into INBOX), inbox (out of Trash, out of
   * Spam, into INBOX). The thread's system labels after it, from Gmail's answer (or, if that has no emails, a read).
   */
  async function labelThread(threadId: string, op: MailLabelOp, ctx: RequestContext): Promise<Out<{ labels: MailLabel[] }>> {
    const post = (verb: "trash" | "untrash" | "modify", body: unknown) => client.write(client.path(["threads", threadId, verb]), body, opts(ctx));
    const modify = (add: string[], remove: string[]) => post("modify", { addLabelIds: add, removeLabelIds: remove });
    let r: GCall;
    switch (op) {
      case "star":
        r = await modify(["STARRED"], []);
        break;
      case "unstar":
        r = await modify([], ["STARRED"]);
        break;
      case "trash":
        r = await post("trash", {});
        break;
      case "untrash":
        r = await post("untrash", {});
        break;
      case "spam":
        r = await modify(["SPAM"], ["INBOX"]);
        break;
      case "not_spam":
        r = await modify(["INBOX"], ["SPAM"]);
        break;
      case "inbox": {
        const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
        if (!t.ok) return t;
        if ((t.body as GThread)?.messages?.some((m) => m.labelIds?.includes("TRASH"))) {
          const u = await post("untrash", {});
          if (!u.ok) return u;
        }
        r = await modify(["INBOX"], ["SPAM"]);
        break;
      }
    }
    if (!r.ok) return r;
    let thread = r.body as GThread | null;
    if (!Array.isArray(thread?.messages) || !thread.messages.length) {
      const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
      if (!t.ok) return t;
      thread = t.body as GThread;
    }
    const all = (thread?.messages ?? []).filter((m): m is GMessage => typeof m === "object" && m !== null);
    return { ok: true, data: { labels: threadLabels(all.filter((m) => !isDraft(m)), all) } };
  }

  /**
   * Task #356: email_unsubscribe. The email's own List-Unsubscribe (read here, never taken from the page): RFC 8058's
   * one-click POST to its https link when List-Unsubscribe-Post allows it (no cookies, no redirect followed, the host not
   * on the owner's own network), else the unsubscribe email to its mailto: address, from this account. A link that needs
   * the owner's browser is NOT_SUPPORTED: the page opens it.
   */
  async function unsubscribe(threadId: string, messageId: string, via: "one-click" | "mailto" | undefined, ctx: RequestContext): Promise<Out<{ via: "one-click" | "mailto" }>> {
    const m = await client.get(client.path(["messages", messageId], { format: "metadata", metadataHeaders: ["List-Unsubscribe", "List-Unsubscribe-Post", "Subject"] }), opts(ctx));
    if (!m.ok) return m;
    const msg = m.body as GMessage;
    if (msg?.threadId !== threadId || isDraft(msg)) return fail("NOT_FOUND", "That message is not in this email thread.");
    const u = parseListUnsubscribe(header(msg.payload, "List-Unsubscribe"), header(msg.payload, "List-Unsubscribe-Post"));
    if (!u) return fail("NOT_FOUND", "This email has no way to unsubscribe.");
    const how = via ?? (u.oneClick ? "one-click" : u.mailto ? "mailto" : null);
    if (how === "one-click") {
      if (!u.oneClick || !u.url || !isSafeUnsubscribeURL(u.url)) return fail("NOT_SUPPORTED", "This email does not allow a one-click unsubscribe. Open its link instead.");
      const host = new URL(u.url).hostname;
      let addrs: string[];
      try {
        addrs = await (o.resolveHost ?? (async (h: string) => (await lookup(h, { all: true })).map((a) => a.address)))(host);
      } catch {
        return fail("UPSTREAM_DOWN", "The list's server could not be found. Try again later.");
      }
      if (!addrs.length || addrs.some(isPrivateAddress)) return fail("NOT_ALLOWED", "This unsubscribe link points into a private network, so Hachi does not follow it.");
      checkTime(ctx);
      const signal = ctx.signal ? AbortSignal.any([ctx.signal, AbortSignal.timeout(UNSUBSCRIBE_TIMEOUT_MS)]) : AbortSignal.timeout(UNSUBSCRIBE_TIMEOUT_MS);
      let res: Response;
      try {
        res = await (o.unsubscribeFetch ?? fetch)(u.url, { method: "POST", headers: { "content-type": "application/x-www-form-urlencoded" }, body: "List-Unsubscribe=One-Click", redirect: "manual", credentials: "omit", signal });
      } catch {
        return fail("UPSTREAM_DOWN", "The list's server did not answer. Try again later.");
      }
      void res.body?.cancel().catch(() => {});
      if (res.status >= 200 && res.status < 300) return { ok: true, data: { via: "one-click" } };
      return fail("UPSTREAM_DOWN", `The list's server refused the unsubscribe (HTTP ${res.status}).`);
    }
    if (how !== "mailto" || !u.mailto) return fail("NOT_SUPPORTED", u.url ? "This email unsubscribes through its link: open it in the browser." : "This email has no unsubscribe address.");
    let raw: string;
    try {
      raw = rawForGmail(buildMessage({ from: self(), to: [{ address: u.mailto.address }], cc: [], subject: u.mailto.subject ?? "unsubscribe", text: u.mailto.body ?? "unsubscribe", plain: true, date: new Date(now()) }));
    } catch {
      return fail("BAD_PARAMS", "The unsubscribe address is not valid.");
    }
    const r = await client.write(client.path(["messages", "send"]), { raw }, opts(ctx));
    return r.ok ? { ok: true, data: { via: "mailto" } } : r;
  }

  async function markRead(threadId: string, read: boolean, messageID: string | undefined, ctx: RequestContext): Promise<Out<null>> {
    if (!messageID && read) return modifyThread(threadId, [], ["UNREAD"], ctx);
    const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
    if (!t.ok) return t;
    const msgs = threadMessages(t.body as GThread);
    if (!read) {
      // Task #634: unread is one email, not every one (a thread of 8 said "8 unread"): the newest in the inbox from someone else
      // (Gmail's `is:unread in:inbox` goes by each email), else in the inbox, else from someone else, else the newest. Unread already: nothing.
      const has = (m: GMessage, l: string) => (m.labelIds ?? []).includes(l);
      const inbox = msgs.filter((m) => has(m, "INBOX"));
      const some = [inbox.filter((m) => !has(m, "SENT")), inbox, msgs.filter((m) => !has(m, "SENT")), msgs].find((x) => x.length);
      if (!some) return modifyThread(threadId, ["UNREAD"], [], ctx);
      if (some.some((m) => has(m, "UNREAD"))) return { ok: true, data: null };
      const r = await client.write(client.path(["messages", some.at(-1)!.id!, "modify"]), { addLabelIds: ["UNREAD"] }, opts(ctx));
      return r.ok ? { ok: true, data: null } : r;
    }
    // Read up to one message: every message of the thread up to and including it.
    const idx = msgs.findIndex((m) => m.id === messageID);
    if (idx < 0) return fail("NOT_FOUND", "That message is not in this email thread.");
    for (const m of msgs.slice(0, idx + 1)) {
      if (!(m.labelIds ?? []).includes("UNREAD")) continue;
      const r = await client.write(client.path(["messages", m.id!, "modify"]), { removeLabelIds: ["UNREAD"] }, opts(ctx));
      if (!r.ok) return r;
    }
    return { ok: true, data: null };
  }

  /** The owner as Gmail's own From would show them: the account's "send mail as" name, then the address. */
  const self = () => ({ name: ownSendName(email), address: email });

  /**
   * Task #507: the owner's Gmail signature for an email that goes now ("" for none): what Gmail's own compose box puts
   * under a new email, and here under replies and forwards too (2026-12-17: every email Hachi sends carries it;
   * an account with no signature in Gmail sends as before). Read from Gmail again when the last read is older than
   * SIGNATURE_FRESH_MS; a Gmail that does not answer leaves the one known.
   *:#32: a draft kept in Drafts has it too, as Gmail's own has: Gmail adds none when the owner presses Send
   * there. Opened here it comes back without it (getDraft), and a send from here builds the whole email again, so it signs once.
   */
  let signatureReadAt = -Infinity;
  async function signature(ctx: RequestContext): Promise<string> {
    if (now() - signatureReadAt > SIGNATURE_FRESH_MS) {
      const r = await client.get(client.path(["settings", "sendAs"]), opts(ctx)).catch(() => null);
      checkTime(ctx);
      if (r?.ok) {
        setOwnSignatures(email, signaturesOf(r.body));
        signatureReadAt = now();
      }
    }
    return ownSignature(email);
  }

  /** Task #507 (mail_signature): that signature as text, as the text part of an email carries it ("" for none, or a picture alone). */
  async function signatureWords(ctx: RequestContext): Promise<string> {
    return signatureText(await signature(ctx));
  }

  /** Who a reply goes to. Mail the owner sent from a "send mail as" alias, or that came to one, is theirs as much (map.ts isSender). */
  function replyRecipients(payload: GPart | undefined, all = true) {
    return (all ? replyAllRecipients : replySenderRecipients)({
      from: parseAddressList(header(payload, "From"), 1),
      replyTo: parseAddressList(header(payload, "Reply-To")),
      to: parseAddressList(header(payload, "To")),
      cc: parseAddressList(header(payload, "Cc")),
    }, email, accountAddresses(email));
  }

  async function draftRecipientPreview(threadId: string, ctx: RequestContext): Promise<ActionResult<"draft_recipient_preview">> {
    const unavailable = { recipient: null, app: null };
    const path = client.path(["threads", threadId], {
      format: "metadata",
      metadataHeaders: REPLY_AUDIENCE_HEADERS,
      fields: "id,messages(id,internalDate,labelIds,payload(headers))",
    });
    const r = await client.get(path, { ...opts(ctx), maxBodyBytes: MAX_REPLY_AUDIENCE_BYTES });
    if (!r.ok || r.body?.id !== threadId) return unavailable;
    const target = threadMessages(r.body as GThread).at(-1);
    if (!target) return unavailable;
    const { to, cc } = replyRecipients(target.payload);
    const mailbox = to[0];
    if (!mailbox || mailbox.address === email.toLowerCase()) return unavailable;
    const first = mailbox.name;
    if (!first || first === threadId || first === target.id || !isDraftRecipientName(first)) return unavailable;
    const others = to.length + cc.length - 1;
    const recipient = others ? `${first} +${others}` : first;
    return isDraftRecipientName(recipient) ? { recipient, app: GMAIL_NETWORK } : unavailable;
  }

  /**
   * A reply's head in a thread (to its newest message, or to `replyTo`): the email it answers, its subject, its References,
   * and its recipients, reply-all, or (`everyone` false, task #181) the sender only.
   */
  async function replyHead(threadId: string, replyTo: string | undefined, ctx: RequestContext, refuseIfDraft: boolean, everyone = true): Promise<Out<{ targetId: string; subject: string; to: EmailPerson[]; cc: EmailPerson[]; inReplyTo: string; references: string }>> {
    const t = await client.get(client.path(["threads", threadId], { format: "metadata", metadataHeaders: REPLY_HEADERS }), opts(ctx));
    if (!t.ok) return t;
    const thread = t.body as GThread;
    const all = Array.isArray(thread.messages) ? thread.messages : [];
    if (refuseIfDraft && all.some(isDraft)) return fail("CONFLICT", "This email thread already has a draft. J-Inbox never replaces it; ask the owner to send or delete it.");
    const msgs = threadMessages(thread);
    const target = replyTo ? msgs.find((m) => m.id === replyTo) : msgs.at(-1);
    if (!target) return fail(replyTo ? "NOT_FOUND" : "NOT_FOUND", replyTo ? "That message is not in this email thread." : "This email thread has no message to reply to.");
    const p: GPart | undefined = target.payload;
    const base = {
      subject: headerText(header(p, "Subject"), 900),
      messageId: header(p, "Message-ID").trim(),
      references: header(p, "References"),
    };
    const firstSubject = headerText(header(msgs[0]?.payload, "Subject"), 900);
    const { to, cc } = replyRecipients(p, everyone);
    const refs = replyReferences(base);
    return { ok: true, data: { targetId: target.id!, subject: replySubject(base.subject || firstSubject), to, cc, inReplyTo: refs.inReplyTo, references: refs.references } };
  }

  /**
   * The reply-all message for a thread (to its newest message, or to `replyTo`); `all` false (task #181): to its sender only.
   * Task #356 (`extra`): the owner's own To and Cc (then `everyone` is not read), Bcc, several files, a subject, a draft.
   */
  async function buildReply(threadId: string, text: string, replyTo: string | undefined, ctx: RequestContext, refuseIfDraft: boolean, attachment?: OutgoingFile, everyone = true, extra: MailExtra = {}): Promise<Out<{ raw: string; head: { targetId: string; subject: string; to: EmailPerson[]; cc: EmailPerson[] } }>> {
    const h = await replyHead(threadId, replyTo, ctx, refuseIfDraft, everyone);
    if (!h.ok) return h;
    const to = extra.to ? extra.to.map((address) => ({ address })) : h.data.to;
    const cc = extra.to ? (extra.cc ?? []).map((address) => ({ address })) : extra.cc ? extra.cc.map((address) => ({ address })) : h.data.cc;
    const subject = extra.subject ?? h.data.subject;
    let raw: string;
    try {
      raw = rawForGmail(
        buildMessage({ from: self(), to, cc, ...(extra.bcc?.length ? { bcc: extra.bcc.map((address) => ({ address })) } : {}), subject, text, ...(h.data.inReplyTo ? { inReplyTo: h.data.inReplyTo } : {}), ...(h.data.references ? { references: h.data.references } : {}), date: new Date(now()), ...(attachment ? { attachment } : {}), ...(extra.files?.length ? { attachments: extra.files } : {}), ...(extra.draft ? { draft: true } : {}), ...(extra.signature ? { signature: extra.signature } : {}) }),
      );
    } catch {
      return fail("BAD_PARAMS", "An address is not valid.");
    }
    return { ok: true, data: { raw, head: { targetId: h.data.targetId, subject, to, cc } } };
  }

  async function draftReply(threadId: string, text: string, ctx: RequestContext): Promise<Out<null>> {
    const sig = await signature(ctx);
    const b = await buildReply(threadId, text, undefined, ctx, true, undefined, true, sig ? { signature: sig } : {});
    if (!b.ok) return b;
    const r = await client.write(client.path(["drafts"]), { message: { raw: b.data.raw, threadId } }, opts(ctx));
    return r.ok ? { ok: true, data: null } : r;
  }

  /** A reply-all in the thread (`all` false: to the sender only, task #181); with a file, multipart/mixed (still threaded). */
  async function sendReply(threadId: string, text: string, replyTo: string | undefined, ctx: RequestContext, attachment?: OutgoingFile, all = true, extra: MailExtra = {}): Promise<Out<{ id: string; threadId: string }>> {
    const sig = await signature(ctx);
    const b = await buildReply(threadId, text, replyTo, ctx, false, attachment, all, { ...extra, ...(sig ? { signature: sig } : {}) });
    if (!b.ok) return b;
    const r = await client.write(client.path(["messages", "send"]), { raw: b.data.raw, threadId }, opts(ctx));
    if (!r.ok) return r;
    const id = r.body?.id;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id)) return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check the thread before sending again.");
    return { ok: true, data: { id, threadId: typeof r.body?.threadId === "string" ? r.body.threadId : threadId } };
  }

  async function compose(p: { to: string[]; cc?: string[]; bcc?: string[]; subject: string; text?: string }, ctx: RequestContext, attachment?: OutgoingFile, files: OutgoingFile[] = []): Promise<Out<{ id: string; threadId: string }>> {
    const sig = await signature(ctx);
    let raw: string;
    try {
      raw = rawForGmail(buildMessage({ from: self(), to: p.to.map((a) => ({ address: a })), cc: (p.cc ?? []).map((a) => ({ address: a })), ...(p.bcc?.length ? { bcc: p.bcc.map((a) => ({ address: a })) } : {}), subject: p.subject, text: p.text ?? "", date: new Date(now()), ...(attachment ? { attachment } : {}), ...(files.length ? { attachments: files } : {}), ...(sig ? { signature: sig } : {}) }));
    } catch {
      return fail("BAD_PARAMS", "An address is not valid.");
    }
    const r = await client.write(client.path(["messages", "send"]), { raw }, opts(ctx));
    if (!r.ok) return r;
    const id = r.body?.id;
    const threadId = r.body?.threadId;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id) || typeof threadId !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(threadId))
      return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check Sent before sending again.");
    return { ok: true, data: { id, threadId } };
  }

  /**
   * Task #181: forward one message of a thread as a new email (a new thread): "Fwd: <subject>", the note, the forwarded
   * message's head and its text, and its files (with `extra`, at most MAX_UPLOAD_BYTES all together).
   */
  async function forward(threadId: string, messageId: string, p: { to: string[]; cc?: string[]; bcc?: string[]; text?: string }, ctx: RequestContext, extra?: OutgoingFile, more: OutgoingFile[] = []): Promise<Out<{ id: string; threadId: string }>> {
    const m = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
    if (!m.ok) return m;
    const msg = m.body as GMessage;
    if (msg?.threadId !== threadId || isDraft(msg)) return fail("NOT_FOUND", "That message is not in this email thread.");
    const h = (n: string) => headerText(header(msg.payload, n), 2000);
    const files: OutgoingFile[] = [];
    let total = (extra?.bytes.length ?? 0) + more.reduce((n, f) => n + f.bytes.length, 0);
    for (const part of forwardParts(msg.payload)) {
      const size = typeof part.body?.size === "number" ? part.body.size : 0;
      if (total + size > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `This email's files are larger than an email may carry (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB all together). Forward it without them from Gmail.`);
      const bytes = await partBytes(messageId, part, ctx);
      if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment. Try again.");
      total += bytes.length;
      if (total > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `This email's files are larger than an email may carry (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB all together). Forward it without them from Gmail.`);
      const type = String(part.mimeType ?? "").toLowerCase();
      files.push({ fileName: headerText(part.filename, 255) || "file", mimeType: MIME_RE.test(type) ? type : "application/octet-stream", bytes });
    }
    // Task #507: the signature under the owner's note, above the forwarded message, where Gmail's own forward has it.
    const body = forwardText(signedText(p.text ?? "", await signature(ctx)), { from: h("From"), date: h("Date"), subject: h("Subject"), to: h("To"), cc: h("Cc"), body: messageBody(msg.payload) ?? "" });
    let raw: string;
    try {
      raw = rawForGmail(buildMessage({ from: self(), to: p.to.map((a) => ({ address: a })), cc: (p.cc ?? []).map((a) => ({ address: a })), ...(p.bcc?.length ? { bcc: p.bcc.map((a) => ({ address: a })) } : {}), subject: forwardSubject(h("Subject")), text: body, plain: true, date: new Date(now()), ...(extra ? { attachment: extra } : {}), attachments: [...more, ...files] }));
    } catch {
      return fail("BAD_PARAMS", "An address is not valid.");
    }
    const r = await client.write(client.path(["messages", "send"]), { raw }, opts(ctx));
    if (!r.ok) return r;
    const id = r.body?.id;
    const tid = r.body?.threadId;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id) || typeof tid !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(tid))
      return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check Sent before sending again.");
    return { ok: true, data: { id, threadId: tid } };
  }

  /**
   * An attachment's bytes (Gmail sends it whole, base64url). Task #508 (audit inbox-4): its part (type, name, size) is looked
   * up in the message as the thread's read just got it whole (fullKept: read_chat gave the file's URL, and get_media comes
   * right after), and Gmail is asked for the message, as before, only when that copy is not kept (any more) or has no such
   * part. The size is checked before the download either way.
   */
  async function attachment(messageId: string, attachmentId: string, ctx: RequestContext): Promise<Out<{ mimeType: string; fileName: string | null; bytes: Uint8Array }>> {
    const partOf = (m: GMessage | null | undefined): GPart | null => {
      let part: GPart | null = null;
      const walk = (p: GPart | undefined, d: number) => {
        if (!p || d > 12 || part) return;
        if (p.body?.attachmentId === attachmentId) part = p;
        for (const c of p.parts ?? []) walk(c, d + 1);
      };
      walk(m?.payload, 0);
      return part;
    };
    let found = partOf(fullKeptOf(messageId)?.m);
    if (!found) {
      const m = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
      if (!m.ok) return m;
      found = partOf(m.body as GMessage);
    }
    if (found && typeof found.body?.size === "number" && found.body.size > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `This file is larger than J-Inbox relays (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB).`);
    const a = await client.get(client.path(["messages", messageId, "attachments", attachmentId]), { ...opts(ctx), download: true });
    if (!a.ok) return a;
    const bytes = typeof a.body?.data === "string" ? b64urlToBytes(a.body.data) : null;
    if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment.");
    if (bytes.length > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `This file is larger than J-Inbox relays (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB).`);
    const declared = String(found?.mimeType ?? "").toLowerCase();
    let mimeType = declared.length >= 3 && declared.length <= 255 && MIME_RE.test(declared) ? declared : "application/octet-stream";
    if (mimeType === "application/octet-stream") mimeType = sniffImageType(bytes) ?? mimeType;
    const name = found?.filename ? headerText(found.filename, 255) : "";
    return { ok: true, data: { mimeType, fileName: name || null, bytes } };
  }

  // Task #392: thread reads under way (an email's HTML asked meanwhile waits for them), and the messages they got whole.
  const threadReads = new Map<string, Promise<void>>();
  const fullKept = new Map<string, { threadId: string; m: GMessage; until: number }>();
  const keepFull = (threadId: string, msgs: GMessage[]) => {
    const until = now() + FULL_KEPT_MS;
    // Newest last in a thread: those are the ones opened first, so they are the ones kept when the bound is reached.
    for (const m of msgs) if (typeof m.id === "string" && m.threadId === threadId) fullKept.delete(m.id), fullKept.set(m.id, { threadId, m, until });
    for (const k of fullKept.keys()) {
      if (fullKept.size <= FULL_KEPT_ENTRIES) break;
      fullKept.delete(k);
    }
  };
  /** The message as a thread read just got it, and its thread, if still fresh (no draft is kept: threadMessages leaves them out). */
  const fullKeptOf = (messageId: string): { threadId: string; m: GMessage } | null => {
    const f = fullKept.get(messageId);
    if (!f) return null;
    if (f.until <= now()) {
      fullKept.delete(messageId);
      return null;
    }
    return f;
  };
  /** That message, if of that thread (a draft is refused after, as ever). */
  const fullOf = (messageId: string, threadId: string): GMessage | null => {
    const f = fullKeptOf(messageId);
    return f && f.threadId === threadId ? f.m : null;
  };

  // Messages do not change; drafts are refused before they get here. Bounded, gone with the process, and gone when their time is up: a timer, not the next read.
  const htmlKept = new Map<string, { threadId: string; bytes: Uint8Array; until: number }>();
  const keepHtml = (messageId: string, threadId: string, bytes: Uint8Array) => {
    if (bytes.length > HTML_KEPT_BYTES) return;
    const keptMs = o.htmlKeptMs ?? HTML_KEPT_MS;
    const entry = { threadId, bytes, until: now() + keptMs };
    htmlKept.set(messageId, entry);
    (setTimeout(() => {
      if (htmlKept.get(messageId) === entry) htmlKept.delete(messageId);
    }, keptMs) as { unref?: () => void }).unref?.();
    let total = 0;
    for (const v of htmlKept.values()) total += v.bytes.length;
    for (const [k, v] of htmlKept) {
      if (htmlKept.size <= HTML_KEPT_ENTRIES && total <= HTML_KEPT_BYTES) break;
      htmlKept.delete(k);
      total -= v.bytes.length;
    }
  };

  /**
   * When an email's plain part clearly differs from what its HTML shows, `text` becomes what the HTML shows, so that whoever reads
   * the thread (agents) reads what the owner sees; the plain part stays as `plainText`, for the owner's Plain text view (the
   * cloud gives it to no agent). A separate step on purpose: messageBody decides which part is the body, this only compares.
   * An email whose HTML says nothing that can be told (email-html.ts visibleText null) keeps its text. In-process, linear in each
   * email's capped length, a turn of the event loop between two; worked out once a message and kept, sealed (meta-cache.ts).
   */
  async function showWhatTheOwnerSees(msgs: GMessage[], items: MessageItem[]): Promise<void> {
    const byId = new Map(items.map((i) => [i.id, i]));
    const shownBy = new Map<string, string | null>();
    let compared = 0;
    for (const m of msgs) {
      const item = m.id ? byId.get(m.id) : undefined;
      if (!item?.hasHtml || shownBy.has(item.id)) continue;
      // A draft's words are the owner's and change: worked out each time, never kept.
      const draft = isDraft(m);
      const kept = draft ? undefined : metaCache.shownOf(email, item.id);
      if (kept !== undefined) {
        shownBy.set(item.id, kept);
        continue;
      }
      if (compared >= AGREEMENT_MESSAGES_AT_ONCE) continue;
      const html = htmlParts(m.payload)
        .map(inlineHtmlOf)
        .filter((t): t is string => t !== null)
        .join("\n");
      if (!html || Buffer.byteLength(html, "utf8") > MAX_EMAIL_HTML_BYTES) continue;
      if (compared++) await yieldTurn();
      const shown = shownIfDiffers(html, `${item.text ?? ""}\n${item.quotedText ?? ""}`)?.slice(0, MAX_EMAIL_TEXT_LENGTH * 2) ?? null;
      shownBy.set(item.id, shown);
      if (!draft) metaCache.keepShown(email, item.id, shown);
    }
    for (const item of items) {
      const shown = shownBy.get(item.id);
      if (!shown) continue;
      const { main, quoted } = splitQuoted(sanitizeText(shown));
      const t = truncateText(main.replace(/\s+$/, ""), MAX_EMAIL_TEXT_LENGTH);
      if (item.text) item.plainText = item.text;
      item.text = t.text;
      if (t.truncated) item.textTruncated = true;
      else delete item.textTruncated;
      if (quoted) item.quotedText = truncateText(quoted, MAX_EMAIL_TEXT_LENGTH).text;
      else delete item.quotedText;
    }
  }

  /** A part's bytes, held in the message or by attachmentId (a download: to the request's deadline, see GCallOptions). null: unreadable. */
  async function partBytes(messageId: string, p: GPart, ctx: RequestContext): Promise<Uint8Array | null> {
    if (typeof p.body?.data === "string") return b64urlToBytes(p.body.data);
    const id = p.body?.attachmentId;
    if (typeof id !== "string" || !GMAIL_ATTACHMENT_ID_RE.test(id)) return null;
    const a = await client.get(client.path(["messages", messageId, "attachments", id]), { ...opts(ctx), download: true });
    return a.ok && typeof a.body?.data === "string" ? b64urlToBytes(a.body.data) : null;
  }

  /** The message's own images that its HTML names, as data: URIs: only those parts are fetched, within the limits; the rest are simply not there. */
  async function cidImages(messageId: string, payload: GPart | undefined, html: string, ctx: RequestContext): Promise<Map<string, string>> {
    const out = new Map<string, string>();
    const wanted = cidReferences(html);
    if (!wanted.length) return out;
    const parts = partsByContentId(payload);
    let total = 0;
    for (const id of wanted) {
      const p = parts.get(id);
      if (!p) continue;
      const declared = typeof p.body?.size === "number" ? p.body.size : 0;
      if (declared > MAX_EMAIL_CID_IMAGE_BYTES || total + declared > MAX_EMAIL_CID_TOTAL_BYTES) continue;
      checkTime(ctx);
      const bytes = await partBytes(messageId, p, ctx);
      if (!bytes || total + bytes.length > MAX_EMAIL_CID_TOTAL_BYTES) continue;
      const uri = imageDataUri(bytes);
      if (!uri) continue;
      total += bytes.length;
      out.set(id, uri);
    }
    return out;
  }

  /**
   * get_email_html: one message's HTML as Gmail has it, its own cid: pictures put in as data: URIs. Not sanitized here: the owner's
   * page does that where it draws it (web/src/email/inline-view.ts), and no agent can ask for this. Its plain metadata was already read by read_chat; this asks Gmail once per message, and no more while it is kept. */
  async function emailHtml(threadId: string, messageId: string, ctx: RequestContext): Promise<Out<Uint8Array>> {
    const gone = () => fail("NOT_FOUND", "This email is not in this thread, or has no HTML.");
    const kept = htmlKept.get(messageId);
    if (kept && kept.until > now()) return kept.threadId === threadId ? { ok: true, data: kept.bytes } : gone();
    // Task #392: the thread's own read, under way or just done, already has this message whole: no second fetch.
    const reading = threadReads.get(threadId);
    if (reading) await reading;
    let m = fullOf(messageId, threadId);
    if (!m) {
      const r = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
      if (!r.ok) return r;
      m = r.body as GMessage;
    }
    // A draft is the owner's unsent text: it never leaves the Mac, in any form.
    if (m?.threadId !== threadId || isDraft(m)) return gone();
    const parts = htmlParts(m.payload);
    if (!parts.length) return gone();
    const tooLarge = () => fail("TOO_LARGE", "This email's HTML is too large to show here.");
    if (parts.reduce((n, p) => n + (typeof p.body?.size === "number" ? p.body.size : 0), 0) > MAX_EMAIL_HTML_BYTES) return tooLarge();
    const texts: string[] = [];
    for (const p of parts) {
      checkTime(ctx);
      const inline = typeof p.body?.data === "string" ? inlineHtmlOf(p) : null;
      const bytes = inline === null ? await partBytes(messageId, p, ctx) : null;
      const t = inline ?? (bytes ? decodeCharset(bytes, charsetOfPart(p)) : null);
      if (t !== null) texts.push(t);
    }
    if (!texts.length) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable email.");
    const html = texts.join("\n");
    if (Buffer.byteLength(html, "utf8") > MAX_EMAIL_HTML_BYTES) return tooLarge();
    // Unreadable to the rewriter: as it is, its cid: pictures simply not there (the page leaves them out).
    const withImages = inlineCidImages(html, await cidImages(messageId, m.payload, html, ctx)) ?? html;
    const bytes = new TextEncoder().encode(withImages);
    keepHtml(messageId, threadId, bytes);
    return { ok: true, data: bytes };
  }

  /** "Send mail as": the account's aliases and their names (own.ts). */
  async function sendAs(): Promise<{ ok: true; data: unknown } | { ok: false }> {
    const r = await client.get(client.path(["settings", "sendAs"]));
    return r.ok ? { ok: true, data: r.body } : { ok: false };
  }

  /**
   * The name Gmail put in the From of the account's newest sent mail from one of `addresses` (lower-case): for an
   * address whose "send mail as" has no name of its own, the Google account's name, which no scope J-Inbox holds
   * gives. One messages.list, then metadata reads one by one until a name: usually one, so the account's pacing
   * (and what the owner opens meanwhile) hardly notices. name "" = none; not ok = Gmail did not say.
   */
  async function sentName(addresses: ReadonlySet<string>): Promise<{ ok: true; name: string } | { ok: false }> {
    const list = await client.get(client.path(["messages"], { labelIds: "SENT", maxResults: String(SENT_NAME_MESSAGES) }));
    if (!list.ok) return { ok: false };
    const ids: string[] = Array.isArray(list.body?.messages) ? list.body.messages.map((m: any) => m?.id).filter((id: unknown): id is string => typeof id === "string" && GMAIL_ID_RE.test(id)) : [];
    let unknown = false;
    for (const id of ids) {
      const r = await client.get(client.path(["messages", id], { format: "metadata", metadataHeaders: ["From"] }));
      if (!r.ok) {
        unknown ||= r.error.code !== "NOT_FOUND";
        continue;
      }
      const from = parseAddressList(header((r.body as GMessage | null)?.payload, "From"), 1)[0];
      if (from?.name && addresses.has(from.address)) return { ok: true, name: from.name };
    }
    return unknown ? { ok: false } : { ok: true, name: "" };
  }

  // ---- Task #356: Gmail drafts (users.drafts.*), several files, recipient suggestions ----

  /** The Markdown of the drafts saved from here (the plain part Gmail keeps is its words without the marks), and the signature each has. Memory only, bounded. */
  const draftWords = new Map<string, { text: string; sig: string }>();
  const keepWords = (draftId: string, text: string, sig: string) => {
    draftWords.delete(draftId);
    draftWords.set(draftId, { text, sig });
    while (draftWords.size > DRAFT_WORDS_KEPT) draftWords.delete(draftWords.keys().next().value!);
  };
  /**
   * The files of the drafts saved from here as each save left them: the message Gmail made of that save, and each file by
   * the ref it has on it. Every save of a draft with files used to fetch them all from Gmail again (bug hunt #499:
   * a 20 MB file, 20 MB down at each pause in typing). Used only while Gmail's draft is still that message: a change
   * made elsewhere (Gmail numbers each version of a draft anew) fetches them again. Memory only, bounded.
   */
  const draftFiles = new Map<string, { messageId: string; files: Map<string, KeptFile>; bytes: number; at: number }>();
  /** Task #499 review: the drafts not saved from here for DRAFT_FILES_KEPT_MS go (their composer closed, sent or deleted in Gmail itself). */
  const dropStaleFiles = () => {
    const t = now();
    for (const [id, e] of draftFiles) if (t - e.at > DRAFT_FILES_KEPT_MS) draftFiles.delete(id);
  };
  const keepFiles = (draftId: string, messageId: string, files: KeptFile[]) => {
    draftFiles.delete(draftId);
    dropStaleFiles();
    const bytes = files.reduce((n, f) => n + f.bytes.length, 0);
    if (!files.length || bytes > DRAFT_FILES_KEPT_BYTES) return;
    draftFiles.set(draftId, { messageId, files: new Map(files.map((f) => [f.file.ref, f])), bytes, at: now() });
    // The oldest go first; this one fits by itself.
    let total = 0;
    for (const e of draftFiles.values()) total += e.bytes;
    for (const [id, e] of draftFiles) {
      if (total <= DRAFT_FILES_KEPT_BYTES) break;
      draftFiles.delete(id);
      total -= e.bytes;
    }
  };
  const keptFiles = (draftId: string, messageId: string): Map<string, KeptFile> | null => {
    dropStaleFiles();
    const e = draftFiles.get(draftId);
    if (!e) return null;
    if (e.messageId === messageId && now() - e.at <= DRAFT_FILES_KEPT_MS) return e.files;
    draftFiles.delete(draftId);
    return null;
  };
  /** Task #612: the versions of the drafts and their unanswered saves (draft-copies.ts), a file there by its ref and its bytes. */
  const copies = o.draftCopies ?? new DraftCopies();
  const copyKey = (draftId: string) => DraftCopies.key(email, draftId);
  /** Tasks #605 and #633: which file is which on them, and the refs a page knows them by. */
  const fileMarks = o.draftFiles ?? new DraftFiles();
  const shown = (f: MailDraftFile, m: FileMark): MailDraftFile => ({ ...f, ref: m.ref, ...(m.source ? { source: { requestId: m.source } } : {}) });
  const hashes = new WeakMap<Uint8Array, string>();
  const shaOf = (bytes: Uint8Array): string => {
    let h = hashes.get(bytes);
    if (h === undefined) hashes.set(bytes, (h = createHash("sha256").update(bytes).digest("hex")));
    return h;
  };
  const printOf = (f: KeptFile): string => `${f.file.ref}:${shaOf(f.bytes)}`;
  const sameWords = (a: string, b: string) => a.replace(/\s+/g, " ").trim() === b.replace(/\s+/g, " ").trim();
  const addresses = (list: EmailPerson[] | undefined) => (list ?? []).map((p) => p.address.toLowerCase()).filter((a) => parse(emailRecipient, a).ok).slice(0, MAX_EMAIL_RECIPIENTS);

  const DRAFT_NOT_THERE = "That draft is not in Gmail any more (sent or deleted).";
  /** A draft's files (its message's attachments), each with its ref of the form of before (mail-compose.ts mailFileRefOf), its kind and the part its bytes are in. */
  async function draftFilesOf(payload: GPart | undefined): Promise<{ file: MailDraftFile; kind: string; part: GPart }[]> {
    const out: { file: MailDraftFile; kind: string; part: GPart }[] = [];
    const seen = new Map<string, number>();
    for (const part of forwardParts(payload)) {
      const fileName = sanitizeFileName(headerText(part.filename, 255)) || "file";
      const mimeType = cleanMimeType(String(part.mimeType ?? "").toLowerCase());
      const size = typeof part.body?.size === "number" && part.body.size >= 0 ? part.body.size : 0;
      const k = `${fileName}\u0000${mimeType}\u0000${size}`;
      const nth = seen.get(k) ?? 0;
      seen.set(k, nth + 1);
      const f = { fileName, mimeType, size };
      out.push({ file: { ref: await mailFileRefOf(f, nth), ...f }, kind: await mailFileRefOf(f), part });
    }
    return out;
  }

  /** The files of a draft just written, each with the ref it is read back with (draftFilesOf). */
  async function fileRefs(files: OutgoingFile[]): Promise<KeptFile[]> {
    const seen = new Map<string, number>();
    const out: KeptFile[] = [];
    for (const { bytes, ...sent } of files) {
      const f = { fileName: sanitizeFileName(sent.fileName) || "file", mimeType: cleanMimeType(sent.mimeType), size: bytes.length };
      const k = `${f.fileName}\u0000${f.mimeType}\u0000${f.size}`;
      const nth = seen.get(k) ?? 0;
      seen.set(k, nth + 1);
      out.push({ file: { ref: await mailFileRefOf(f, nth), ...f }, kind: await mailFileRefOf(f), bytes });
    }
    return out;
  }

  /** users.drafts.get: the draft's message (format full: its words and files). */
  async function draftMessage(draftId: string, format: "full" | "minimal", ctx: RequestContext): Promise<Out<GMessage>> {
    const r = await client.get(client.path(["drafts", draftId], { format }), opts(ctx));
    if (!r.ok) return r.error.code === "NOT_FOUND" ? fail("NOT_FOUND", DRAFT_NOT_THERE) : r;
    const m = r.body?.message as GMessage | undefined;
    if (!m || typeof m.id !== "string" || !GMAIL_ID_RE.test(m.id) || typeof m.threadId !== "string" || !GMAIL_ID_RE.test(m.threadId)) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable draft.");
    return { ok: true, data: m };
  }

  type BaseFile = KeptFile & { mark: FileMark };
  /** `now`: the version Gmail has. `unsure`: the refs of `c.drop` nobody here can say the file of (it stays on). `count`: the files on it. */
  type DraftBase = { base: DraftCopy; now: string; kept: BaseFile[]; unsure: string[]; count: number; was?: CopyNow };
  /**
   * What a save or a send of a draft builds on: its files but `c.drop`, and the version of it they are (draft-copies.ts).
   * That is what Gmail has now, unless a save it never answered may have put it there: then the version a page was told of
   * last, or null, when this computer cannot say what the draft's files should be. Task #633: a page that names the version
   * it shows (`c.version`) gets that one or none.
   */
  async function draftBase(c: DraftContent & { draftId: string }, unsettled: boolean, ctx: RequestContext, copy?: Pick<CopySave, "look">): Promise<Out<DraftBase | null>> {
    const d = await draftMessage(c.draftId, "full", ctx);
    if (!d.ok) return d;
    if (c.threadId && d.data.threadId !== c.threadId) return unsent(fail("BAD_PARAMS", DRAFT_MOVED_MESSAGE));
    const id = d.data.id!;
    if (c.version !== undefined && c.version !== id) return unsent(fail("CONFLICT", DRAFT_CHANGED_MESSAGE));
    const key = copyKey(c.draftId);
    const drop = c.drop ?? [];
    const late = c.version === undefined && copies.late(key, id, unsettled);
    // Still the version saved from here: its files as that save had them, not fetched again.
    const had = late ? null : keptFiles(c.draftId, id);
    const there = await draftFilesOf(d.data.payload);
    const { off, left } = fileMarks.places(key, id, there.length, drop, copies.told(key)?.id === id ? there.map((f) => f.file.ref) : null);
    const on: (KeptFile | null)[] = [];
    let total = 0;
    for (const [i, f] of there.entries()) {
      if (off.has(i) && !late) {
        on.push(null);
        continue;
      }
      if (!off.has(i)) total += f.file.size;
      if (total > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `This draft's files are larger than an email may carry (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB all together).`);
      checkTime(ctx);
      const bytes = had?.get(f.file.ref)?.bytes ?? (await partBytes(id, f.part, ctx));
      if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment. Try again.");
      on.push({ file: { ...f.file, size: bytes.length }, kind: f.kind, bytes });
    }
    const base: DraftCopy = { id, files: on.map((f, i) => (f ? printOf(f) : `${there[i]!.file.ref}:`)) };
    const basis = late && !copy ? copies.basis(key, base, unsettled) : "now";
    if (basis === null) return { ok: true, data: null };
    const count = there.length;
    const staying = (files: readonly (KeptFile | null)[], marks: FileMark[], gone: Set<number>): BaseFile[] => files.flatMap((f, i) => (f && !gone.has(i) ? [{ ...f, mark: marks[i]! }] : []));
    if (basis === "now") {
      const { marks, unsure } = fileMarks.settle(key, id, left, on.map((f, i) => ({ kind: there[i]!.kind, ...(f ? { sha: shaOf(f.bytes) } : {}) })), off);
      const kept = staying(on, marks, off);
      if (!copy) return { ok: true, data: { base, now: id, kept, unsure, count } };
      // Task #610: an agent's: by its own list of what was put on it from here, the saves never answered among it.
      const p = d.data.payload;
      const html = messageHtml(p);
      const inside = html === null ? null : insideSignature(html);
      const was: CopyNow = {
        version: id,
        words: wordsPrint(html, messageBody(p) ?? ""),
        ...(inside !== null ? { sign: signPrint(inside), signs: signPrint(ownSignature(email)) } : {}),
        mail: mailPrint({ to: peopleOf(p, "To"), cc: peopleOf(p, "Cc"), bcc: peopleOf(p, "Bcc"), subject: headerText(header(p, "Subject"), MAX_EMAIL_SUBJECT_LENGTH) }),
        files: kept.map((k) => filePrint({ fileName: k.file.fileName, bytes: k.bytes })),
        ours: madeHere(header(p, "Content-Type")),
      };
      const goes = copy.look(was, (c.files ?? []).map(filePrint));
      return Array.isArray(goes) ? { ok: true, data: { base, now: id, kept: kept.filter((_, i) => !goes[i]), unsure, count, was } } : goes;
    }
    // A save of before landed late: the draft as it was told of last, which is what `c.drop` is about.
    const told = copies.told(key)!;
    const saved = keptFiles(c.draftId, told.id);
    const files = told.files.map((print) => [...on, ...(saved?.values() ?? [])].find((x) => x?.file.ref === refOf(print) && printOf(x) === print) ?? null);
    const t = fileMarks.places(key, told.id, files.length, drop, told.files.map(refOf));
    const { marks, unsure } = fileMarks.settle(key, told.id, t.left, files.map((f) => (f ? { kind: f.kind, sha: shaOf(f.bytes) } : {})), t.off);
    if (files.some((f, i) => !f && !t.off.has(i))) return { ok: true, data: null };
    return { ok: true, data: { base: told, now: id, kept: staying(files, marks, t.off), unsure, count } };
  }

  const peopleOf = (payload: GPart | undefined, name: string) => addresses(parseAddressList(header(payload, name)));

  /** Task #633: one of the files a page took off cannot be told, and may be among those that would go (`kept`). A ref of before says at least what kind of file it was. */
  async function mayStayOn(unsure: string[], kept: KeptFile[]): Promise<boolean> {
    if (kept.length && unsure.some((ref) => MAIL_FILE_REF_2.test(ref))) return true;
    for (const f of unsure.length ? kept : []) for (let nth = 0; nth < MAIL_DRAFT_FILES_SHOWN; nth++) if (unsure.includes(await mailFileRefOf(f.file, nth))) return true;
    return false;
  }

  /** Whether Gmail has another version of the draft by now than the one its write was made from (`now`): asked right before the write, as Gmail has no write that depends on the version it replaces. */
  async function changedSince(draftId: string, now: string, ctx: RequestContext): Promise<Out<boolean>> {
    const v = await draftMessage(draftId, "minimal", ctx);
    return v.ok ? { ok: true, data: v.data.id !== now } : v;
  }

  /** Task #610: an agent's draft is about to be written or sent: why not, or go. */
  const copyGoes = (copy: CopySave, c: DraftContent, sig: string, { head, added }: DraftMail) =>
    copy.begin({ words: markdownPrint(c.text), ...(sig ? { sign: signPrint(sig) } : {}), mail: mailPrint({ to: head.to, cc: head.cc, bcc: c.bcc ?? [], subject: headerText(head.subject, MAX_EMAIL_SUBJECT_LENGTH) }), files: added.map(filePrint) });

  /** `run` again while it says null (the draft changed since it was read), COPY_TRIES times at most. */
  async function tries<T>(changing: string, run: () => Promise<Out<T> | null>): Promise<Out<T>> {
    for (let n = 1; n <= COPY_TRIES; n++) {
      const r = await run();
      if (r) return r;
    }
    return unsent(fail("CONFLICT", changing));
  }

  type DraftMail = { message: { raw: string; threadId?: string }; head: { targetId?: string; subject: string; to: string[]; cc: string[] }; files: KeptFile[]; added: OutgoingFile[] };
  /**
   * The whole email of a save or a send: `c` with the draft's own files (`kept`) and `c.files` (a file already on it, the same
   * name, type and bytes, is not put on twice: an agent's file on its mirrored draft; one with other bytes is another file,
   * task #605). All files together at most MAX_UPLOAD_BYTES.
   */
  async function draftMail(c: DraftContent, kept: KeptFile[], sig: string, ctx: RequestContext, copy?: CopySave): Promise<Out<DraftMail>> {
    const threadId = c.threadId;
    // Task #610: on an agent's draft a file is the same only with the same bytes.
    const onIt = copy ? kept.map((k) => filePrint({ fileName: k.file.fileName, bytes: k.bytes })) : null;
    const same = (f: OutgoingFile) => onIt ? onIt.includes(filePrint(f)) : kept.some((k) => k.file.fileName === (sanitizeFileName(f.fileName) || "file") && k.file.mimeType === cleanMimeType(f.mimeType) && Buffer.from(k.bytes).equals(f.bytes));
    const added = (c.files ?? []).filter((f) => !same(f));
    const files: OutgoingFile[] = [...kept.map((k) => ({ fileName: k.file.fileName, mimeType: k.file.mimeType, bytes: k.bytes })), ...added];
    if (files.reduce((n, f) => n + f.bytes.length, 0) > MAX_UPLOAD_BYTES) return fail("TOO_LARGE", `These files are larger than an email may carry (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB all together).`);
    let raw: string;
    let head: DraftMail["head"];
    if (threadId) {
      const b = await buildReply(threadId, c.text, c.replyTo, ctx, false, undefined, c.all !== false, { ...(c.to ? { to: c.to } : {}), ...(c.cc ? { cc: c.cc } : {}), ...(c.bcc ? { bcc: c.bcc } : {}), ...(c.subject !== undefined ? { subject: c.subject } : {}), files, draft: true, ...(sig ? { signature: sig } : {}) });
      if (!b.ok) return b;
      raw = b.data.raw;
      head = { targetId: b.data.head.targetId, subject: b.data.head.subject, to: addresses(b.data.head.to), cc: addresses(b.data.head.cc) };
    } else {
      try {
        raw = rawForGmail(buildMessage({ from: self(), to: (c.to ?? []).map((address) => ({ address })), cc: (c.cc ?? []).map((address) => ({ address })), ...(c.bcc?.length ? { bcc: c.bcc.map((address) => ({ address })) } : {}), subject: c.subject ?? "", text: c.text, date: new Date(now()), ...(files.length ? { attachments: files } : {}), draft: true, ...(sig ? { signature: sig } : {}) }));
      } catch {
        return fail("BAD_PARAMS", "An address is not valid.");
      }
      head = { subject: c.subject ?? "", to: c.to ?? [], cc: c.cc ?? [] };
    }
    // By the refs the next save reads off this message (draftFilesOf: in order, counted from none), the kept ones first.
    return { ok: true, data: { message: { raw, ...(threadId ? { threadId } : {}) }, head, files: await fileRefs(files), added } };
  }

  /** Task #612: a draft's save or send in its turn, or why it never went. */
  async function inTurn<T>(draftId: string, waited: string, ctx: RequestContext, run: () => Promise<Out<T>>): Promise<Out<T>> {
    const r = await copies.turn(copyKey(draftId), ctx.signal, run);
    if (r) return r;
    checkTime(ctx);
    return unsent(fail("CONFLICT", waited));
  }

  /**
   * email_draft_save: the draft made (users.drafts.create) or brought up to date (users.drafts.update) with `c`: the whole
   * email, and the files it has (draftBase) but `c.drop`. A new email's draft is a thread of its own, which Gmail may number
   * anew with each save. `unsettled` (task #612): the cloud's word that an earlier save or send of it was never answered.
   * A file of `c.drop` that nobody here can tell stays on, and the answer lists it.
   */
  function saveDraft(c: DraftContent, ctx: RequestContext, unsettled = false, copy?: CopySave): Promise<Out<MailDraftView & { version: string }>> {
    const { draftId } = c;
    return draftId ? inTurn(draftId, DRAFT_UNSAVED_MESSAGE, ctx, () => tries(copy ? COPY_CHANGING_MESSAGE : DRAFT_UNSAVED_MESSAGE, () => writeDraft({ ...c, draftId }, unsettled, ctx, copy))) : tries(DRAFT_UNSAVED_MESSAGE, () => writeDraft(c, false, ctx, copy));
  }

  async function writeDraft(c: DraftContent, unsettled: boolean, ctx: RequestContext, copy?: CopySave): Promise<Out<MailDraftView & { version: string }> | null> {
    const { draftId } = c;
    const sig = await signature(ctx);
    let on: DraftBase | null = null;
    if (draftId) {
      const b = await draftBase({ ...c, draftId }, unsettled, ctx, copy);
      if (!b.ok) return b.error.code === "NOT_FOUND" ? notThere(draftId, b) : b;
      if (!b.data) return unsent(fail("CONFLICT", DRAFT_UNSAVED_MESSAGE));
      on = b.data;
    }
    const kept = on?.kept ?? [];
    const base = on?.base;
    const m = await draftMail(c, kept, sig, ctx, copy);
    if (!m.ok) return m;
    if (draftId && on) {
      const changed = await changedSince(draftId, on.now, ctx);
      if (!changed.ok) return changed.error.code === "NOT_FOUND" ? notThere(draftId, changed) : changed;
      if (changed.data) return null;
    }
    const no = copy && copyGoes(copy, c, sig, m.data);
    if (no) return no;
    const { message, head, files, added } = m.data;
    let answered: ((copy?: DraftCopy) => void) | null = null;
    if (draftId && base) {
      try {
        answered = copies.begin(copyKey(draftId), base, files.map(printOf));
      } catch {
        copy?.end(null);
        return unsent(fail("CONFLICT", DRAFT_UNSAVED_MESSAGE));
      }
    }
    const r = draftId ? await client.put(client.path(["drafts", draftId]), { id: draftId, message }, opts(ctx)) : await client.write(client.path(["drafts"]), { message }, opts(ctx));
    if (!r.ok) {
      if (r.error.code !== "UNKNOWN_OUTCOME") {
        answered?.();
        copy?.end(null);
      }
      return draftId && r.error.code === "NOT_FOUND" ? notThere(draftId, fail("NOT_FOUND", DRAFT_NOT_THERE)) : r;
    }
    const id = r.body?.id;
    const msg = r.body?.message;
    if (typeof id !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(id) || typeof msg?.id !== "string" || !GMAIL_ID_RE.test(msg.id) || typeof msg?.threadId !== "string" || !GMAIL_ID_RE.test(msg.threadId))
      return fail("UNKNOWN_OUTCOME", "Gmail took the draft but its answer was unreadable. Look in Drafts before saving again.");
    copy?.end(msg.id);
    const put: DraftCopy = { id: msg.id, files: files.map(printOf) };
    try {
      if (answered) answered(put);
      else copies.tell(copyKey(id), put);
    } catch {
      return fail("UNKNOWN_OUTCOME", "Gmail took the draft, but this computer couldn't note it. Look in Drafts before saving again.");
    }
    keepWords(id, c.text, sig);
    keepFiles(id, msg.id, files);
    // The files that stayed keep their refs; those put on now get theirs from this version.
    const fresh = fileMarks.marks(copyKey(id), msg.id, files.map((f, i) => ({ kind: f.kind, source: added[i - kept.length]?.source })));
    const marks = files.map((f, i): FileMark => ({ ...(kept[i]?.mark ?? fresh[i]!), sha: shaOf(f.bytes) }));
    fileMarks.put(email, copyKey(id), msg.id, marks);
    return {
      ok: true,
      data: {
        accountID: gmailAccountID(email),
        draftId: id,
        chatID: gmailChatID(email, msg.threadId),
        ...(head.targetId ? { replyToMessageID: head.targetId } : {}),
        to: head.to,
        cc: head.cc,
        bcc: c.bcc ?? [],
        subject: headerText(head.subject, MAX_EMAIL_SUBJECT_LENGTH),
        text: c.text,
        ...listed(files.map((f, i) => shown(f.file, marks[i]!))),
        updatedAt: new Date(now()).toISOString(),
        version: msg.id,
      },
    };
  }

  /** A draft's files as an answer lists them: no more than a page shows, and whether there are more. */
  const listed = (files: MailDraftFile[]): Pick<MailDraftView, "files" | "moreFiles"> => ({ files: files.slice(0, MAIL_DRAFT_FILES_SHOWN), ...(files.length > MAIL_DRAFT_FILES_SHOWN ? { moreFiles: true as const } : {}) });

  /** A save or a send found the draft gone: `gone`, unless a send of it that Gmail never answered may be why (task #612). */
  function notThere(draftId: string, gone: { ok: false; error: ErrorBody }): { ok: false; error: ErrorBody } {
    const key = copyKey(draftId);
    fileMarks.end(key);
    if (copies.maybeSent(key)) return fail("UNKNOWN_OUTCOME", DRAFT_MAYBE_SENT_MESSAGE);
    copies.gone(key);
    return gone;
  }

  /**
   * Task #633: the files of a draft as a page reads it, each as the one it was before (draft-files.ts). A version made elsewhere
   * (Gmail, another computer) has to say so by their bytes, which are kept for the next save; one whose bytes do not come in
   * time is a new file to the page, never a failed read.
   */
  async function readMarks(draftId: string, version: string, there: { file: MailDraftFile; kind: string; part: GPart }[], ctx: RequestContext): Promise<FileMark[]> {
    const key = copyKey(draftId);
    const files: FileSeen[] = there.map(({ kind }) => ({ kind }));
    const compare = fileMarks.toCompare(key, version, files);
    if (compare.length && compare.reduce((n, i) => n + there[i]!.file.size, 0) <= MAX_UPLOAD_BYTES) {
      const soon = AbortSignal.timeout(DRAFT_COMPARE_MS);
      const signal = ctx.signal ? AbortSignal.any([ctx.signal, soon]) : soon;
      const got = await Promise.all(
        compare.map(async (i): Promise<KeptFile | null> => {
          const { file, kind, part } = there[i]!;
          const bytes = await partBytes(version, part, { ...ctx, signal }).catch(() => null);
          if (!bytes) return null;
          files[i] = { kind, sha: shaOf(bytes) };
          return { file: { ...file, size: bytes.length }, kind, bytes };
        }),
      );
      checkTime(ctx);
      keepFiles(draftId, version, got.filter((f) => f !== null));
    }
    return fileMarks.marks(key, version, files);
  }

  /** Task #507: `text` without the signature block (signedText) at its end, when that is what ends it. */
  function unsigned(text: string, sig: string): string {
    const words = signatureText(sig);
    if (!words) return text;
    const at = text.lastIndexOf("-- \n");
    if (at < 0 || (at > 0 && text[at - 1] !== "\n")) return text;
    return sameWords(text.slice(at + 4), words) ? text.slice(0, at) : text;
  }

  /** email_draft_get: a draft as the composer resumes it (the Markdown saved from here, unless Gmail's words changed since). */
  async function getDraft(draftId: string, ctx: RequestContext): Promise<Out<MailDraftView & { version: string }>> {
    const key = copyKey(draftId);
    const was = copies.told(key);
    const known = fileMarks.version(key);
    const d = await draftMessage(draftId, "full", ctx);
    if (!d.ok) return d;
    const m = d.data;
    const t = await client.get(client.path(["threads", m.threadId!], { format: "metadata", metadataHeaders: ["Message-ID"] }), opts(ctx));
    if (!t.ok) return t;
    const real = threadMessages(t.body as GThread);
    const inReplyTo = header(m.payload, "In-Reply-To").trim();
    const replyTo = real.length ? (real.find((x) => header(x.payload, "Message-ID").trim() === inReplyTo) ?? real.at(-1)!).id : undefined;
    // Task #507: a draft with the signature in it (saved from here, or begun in Gmail): its words alone come back, by the block the
    // signature is in, so the next send does not sign twice. Task #633: nor the empty lines Gmail puts above and below them as it
    // saves a draft of ours.:#32: by that block too the Markdown saved from here is known again when the owner has
    // another signature in Gmail since; and what they typed there under the signature, which Gmail puts in the block, comes under the words.
    const html = messageHtml(m.payload);
    const bare = html === null ? null : withoutSignatureBlock(html);
    const plain = sanitizeText(messageBody(m.payload) ?? "");
    const own = bare === null ? null : sanitizeText(emailHtmlToText(bare));
    const { text: saved, sig: savedSig = "" } = draftWords.get(draftId) ?? {};
    const sig = ownSignature(email);
    const more = html === null ? "" : sanitizeText(besideSignature(insideSignature(html) ?? "", [savedSig, sig]));
    const above =
      saved !== undefined && (sameWords(emailMarkdownToText(saved), plain) || (sig !== "" && sameWords(signedText(emailMarkdownToText(saved), sig), plain)) || (own !== null && sameWords(emailMarkdownToText(saved), own)))
        ? saved
        : unsigned(splitQuoted(own ?? plain).main, sig).replace(/^\s*\n/, "").replace(/\s+$/, "");
    const words = more ? `${above}${above.trim() ? "\n\n" : ""}${more}` : above;
    const at = Number(m.internalDate);
    const there = await draftFilesOf(m.payload);
    const marks = await readMarks(draftId, m.id!, there, ctx);
    // A save on its way, or one that came between, says it better (as copies.read).
    if (fileMarks.version(key) === known && !copies.busy(key)) fileMarks.put(email, key, m.id!, marks);
    copies.read(key, was, m.id!, there.map((f) => f.file.ref));
    return {
      ok: true,
      data: {
        accountID: gmailAccountID(email),
        draftId,
        chatID: gmailChatID(email, m.threadId!),
        ...(replyTo ? { replyToMessageID: replyTo } : {}),
        to: addresses(parseAddressList(header(m.payload, "To"))),
        cc: addresses(parseAddressList(header(m.payload, "Cc"))),
        bcc: addresses(parseAddressList(header(m.payload, "Bcc"))),
        subject: headerText(header(m.payload, "Subject"), MAX_EMAIL_SUBJECT_LENGTH),
        text: truncateText(words, MAX_SEND_TEXT_LENGTH).text,
        ...listed(there.map((f, i) => shown(f.file, marks[i]!))),
        updatedAt: new Date(Number.isFinite(at) && at > 0 ? at : now()).toISOString(),
        version: m.id!,
      },
    };
  }

  /**
   * email_draft_get by thread: its newest draft's id (users.drafts.list, a few pages at most). Task #356 review: `skip`, an
   * agent's draft mirrored into Gmail's Drafts (gmail/mirror.ts): never the owner's to resume, so the owner's own newest.
   */
  async function draftOfThread(threadId: string, ctx: RequestContext, skip?: (draftId: string) => boolean): Promise<Out<string>> {
    const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
    if (!t.ok) return t;
    const ids = ((t.body as GThread)?.messages ?? []).filter((m) => isDraft(m)).sort((a, b) => Number(b.internalDate) - Number(a.internalDate)).map((m) => m.id);
    if (!ids.length) return fail("NOT_FOUND", "This email thread has no draft.");
    let token: string | undefined;
    for (let page = 0; page < 5; page++) {
      checkTime(ctx);
      const r = await client.get(client.path(["drafts"], { maxResults: "100", pageToken: token }), opts(ctx));
      if (!r.ok) return r;
      const list: { id?: unknown; message?: { id?: unknown } }[] = Array.isArray(r.body?.drafts) ? r.body.drafts : [];
      for (const id of ids) {
        const d = list.find((x) => x?.message?.id === id && typeof x.id === "string" && !skip?.(x.id as string));
        if (d) return { ok: true, data: d.id as string };
      }
      token = typeof r.body?.nextPageToken === "string" && r.body.nextPageToken ? r.body.nextPageToken : undefined;
      if (!token) break;
    }
    return fail("NOT_FOUND", "This email thread's draft was not found in Drafts.");
  }

  /**
   * email_draft_delete (users.drafts.delete). false: it was not there any more. Task #633: `version`, the one the page shows,
   * goes only while Gmail has that one, after the saves before it: another window's would be thrown away unseen.
   */
  async function deleteDraft(draftId: string, ctx: RequestContext, version?: string): Promise<Out<boolean>> {
    if (version === undefined) return throwAway(draftId, ctx);
    return inTurn(draftId, DRAFT_BEING_SAVED_MESSAGE, ctx, async () => {
      const changed = await changedSince(draftId, version, ctx);
      if (changed.ok && changed.data) return unsent(fail("CONFLICT", DRAFT_CHANGED_MESSAGE));
      return changed.ok || changed.error.code === "NOT_FOUND" ? throwAway(draftId, ctx) : changed;
    });
  }

  async function throwAway(draftId: string, ctx: RequestContext): Promise<Out<boolean>> {
    const r = await client.del(client.path(["drafts", draftId]), opts(ctx));
    return r.ok || r.error.code === "NOT_FOUND" ? wentAway(draftId, r.ok) : r;
  }

  /** A draft deleted from here, or found gone. */
  function wentAway(draftId: string, deleted: boolean): Out<boolean> {
    draftFiles.delete(draftId);
    fileMarks.end(copyKey(draftId));
    if (deleted) copies.end(copyKey(draftId));
    else copies.gone(copyKey(draftId));
    return { ok: true, data: deleted };
  }

  /**
   * Task #652: an agent's draft whose request is over (gmail/mirror.ts) is deleted, unless anything on it is a person's: then
   * it stays, as they left it, a draft of their own. false: that, or it was not there any more. `known`: what was put on it
   * from here. Gmail has no delete that depends on the version, so that is asked right before.
   */
  function deleteCopy(draftId: string, known: CopyPuts, ctx: RequestContext): Promise<Out<boolean>> {
    return inTurn(draftId, DRAFT_BEING_SAVED_MESSAGE, ctx, () => tries(COPY_CHANGING_MESSAGE, async (): Promise<Out<boolean> | null> => {
      const d = await draftMessage(draftId, "minimal", ctx);
      if (!d.ok) return d.error.code === "NOT_FOUND" ? wentAway(draftId, false) : d;
      // As a save from here left it: only a file of theirs from before that save is a person's.
      const last = known.puts.find((p) => p.version === d.data.id);
      if (last) return last.kept ? { ok: true, data: false } : throwAway(draftId, ctx);
      await signature(ctx);
      const b = await draftBase({ draftId, text: "" }, false, ctx, { look: (now) => now.files.map(() => false) });
      if (!b.ok) return b.error.code === "NOT_FOUND" ? wentAway(draftId, false) : b;
      if (!b.data?.was || CopySave.hasTheirs(known, b.data.was)) return { ok: true, data: false };
      const changed = await changedSince(draftId, b.data.now, ctx);
      if (!changed.ok) return changed.error.code === "NOT_FOUND" ? wentAway(draftId, false) : changed;
      return changed.data ? null : throwAway(draftId, ctx);
    }));
  }

  /**
   * A send with mailDraftId: users.drafts.send with the whole email (task #612: `c`, the draft's own files but `c.drop`, the
   * signature), so Drafts keeps no copy of what went, and nothing that changes the draft at that moment (a save on its way,
   * the owner in Gmail) changes what goes. A Gmail draft goes once: its id ends with it. Refused, the draft stays as it was.
   *
   * Gone from Gmail, it is never sent again as a new email without the owner's say (task #356 review): most often it went
   * already (sent from Gmail, or by a send whose answer was lost), and its own files went with it. NOT_FOUND
   * (DRAFT_GONE_MESSAGE); UNKNOWN_OUTCOME when a send from here was never answered. Another email of the owner's in the
   * thread proves nothing: it may be one more they wrote.
   */
  async function sendDraftAs(c: DraftContent & { draftId: string }, ctx: RequestContext, unsettled = false, copy?: CopySave): Promise<Out<{ id: string; threadId: string }>> {
    // Task #507: the signature as it is now; the one saved on the draft goes with the rest of it.
    const sig = await signature(ctx);
    const gone = () => notThere(c.draftId, fail("NOT_FOUND", DRAFT_GONE_MESSAGE));
    return inTurn(c.draftId, DRAFT_UNSURE_MESSAGE, ctx, () => tries(COPY_CHANGING_MESSAGE, async (): Promise<Out<{ id: string; threadId: string }> | null> => {
      const b = await draftBase(c, unsettled, ctx, copy);
      if (!b.ok) return b.error.code === "NOT_FOUND" ? gone() : b;
      if (!b.data) return unsent(fail("CONFLICT", DRAFT_UNSURE_MESSAGE));
      if (c.version !== undefined && b.data.count > MAIL_DRAFT_FILES_SHOWN) return unsent(fail("CONFLICT", DRAFT_MORE_FILES_MESSAGE));
      if (await mayStayOn(b.data.unsure, b.data.kept)) return unsent(fail("CONFLICT", DRAFT_FILE_UNKNOWN_MESSAGE));
      const m = await draftMail(c, b.data.kept, sig, ctx, copy);
      if (!m.ok) return m;
      if (copy || c.version !== undefined) {
        const changed = await changedSince(c.draftId, b.data.now, ctx);
        if (!changed.ok) return changed.error.code === "NOT_FOUND" ? gone() : changed;
        if (changed.data) return null;
      }
      const no = copy && copyGoes(copy, c, sig, m.data);
      if (no) return no;
      const key = copyKey(c.draftId);
      let answered: () => void;
      try {
        answered = copies.begin(key, b.data.base, "send");
      } catch {
        copy?.end(null);
        return unsent(fail("CONFLICT", DRAFT_UNSURE_MESSAGE));
      }
      const r = await client.write(client.path(["drafts", "send"]), { id: c.draftId, message: m.data.message }, opts(ctx));
      if (!r.ok) {
        // Gone between its read and this: by a send of before, or by the owner.
        if (r.error.code === "NOT_FOUND") return fail("UNKNOWN_OUTCOME", "Gmail lost the draft as it was being sent. Look in Sent before sending again.");
        if (r.error.code !== "UNKNOWN_OUTCOME") {
          answered();
          copy?.end(null);
        }
        return r;
      }
      const id = r.body?.id;
      const tid = r.body?.threadId;
      if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id) || typeof tid !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(tid)) return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check Sent before sending again.");
      copies.end(key);
      fileMarks.end(key);
      draftWords.delete(c.draftId);
      draftFiles.delete(c.draftId);
      return { ok: true, data: { id, threadId: tid } };
    }));
  }

  /** The newest email the owner sent in a thread since `since` (a minute's leeway for the clocks): its id, or null; "gone": the thread is gone; null: Gmail did not say. */
  async function sentSince(threadId: string, since: number, ctx: RequestContext): Promise<{ sent: string | null } | "gone" | null> {
    const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
    if (!t.ok) return t.error.code === "NOT_FOUND" ? "gone" : null;
    const sent = ((t.body as GThread)?.messages ?? []).filter((m) => !isDraft(m) && (m.labelIds ?? []).includes("SENT") && Number(m.internalDate) >= since - 60_000 && typeof m.id === "string" && GMAIL_ID_RE.test(m.id));
    return { sent: sent.sort((a, b) => Number(b.internalDate) - Number(a.internalDate))[0]?.id ?? null };
  }

  /**
   * Where an agent's mirrored draft stands (draft_store_get with mail): in Drafts (kept), gone with an email the owner sent
   * in its thread since `since` (sent), or gone (gone). null: Gmail did not say.
   */
  async function mirrorState(draftId: string, threadId: string, since: number, ctx: RequestContext): Promise<MailMirrorState | null> {
    const d = await draftMessage(draftId, "minimal", ctx);
    if (d.ok) return "kept";
    if (d.error.code !== "NOT_FOUND") return null;
    const t = await sentSince(threadId, since, ctx);
    return t === null ? null : t !== "gone" && t.sent ? "sent" : "gone";
  }

  /** Task #356 (mail_recipients): the owner's correspondents from the threads kept here (metaCache): address -> name, and how much mail went to and came from them. */
  let correspondents: { at: number; list: Map<string, { name: string; sent: number; got: number }> } | null = null;
  function correspondentsNow(): Map<string, { name: string; sent: number; got: number }> {
    if (correspondents && now() - correspondents.at < CORRESPONDENTS_MS) return correspondents.list;
    const list = new Map<string, { name: string; sent: number; got: number }>();
    const me = email.toLowerCase();
    const add = (p: EmailPerson, k: "sent" | "got") => {
      const a = p.address.toLowerCase();
      if (a === me || !parse(emailRecipient, a).ok) return;
      const e = list.get(a) ?? { name: "", sent: 0, got: 0 };
      if (!e.name && p.name) e.name = p.name.slice(0, 200);
      e[k]++;
      if (!list.has(a) && list.size >= 20_000) return;
      list.set(a, e);
    };
    for (const t of metaCache.threadsOf(email)) {
      for (const m of t.messages ?? []) {
        if (isDraft(m)) continue;
        const from = parseAddressList(header(m.payload, "From"), 1)[0];
        const mine = (m.labelIds ?? []).includes("SENT") || from?.address.toLowerCase() === me;
        if (mine) for (const n of ["To", "Cc"]) for (const p of parseAddressList(header(m.payload, n), 50)) add(p, "sent");
        else if (from) add(from, "got");
      }
    }
    correspondents = { at: now(), list };
    return list;
  }

  /** mail_recipients for this account: people the owner wrote to first, then contacts, then people who wrote to the owner; the words typed in their name or address. */
  function recipients(query: string, limit: number): (MailRecipient & { score: number })[] {
    const out = new Map<string, MailRecipient & { score: number }>();
    for (const [address, c] of correspondentsNow()) {
      const r = { address, ...(c.name ? { name: c.name } : {}) };
      if (recipientMatches(r, query)) out.set(address, { ...r, source: "mail", score: c.sent * 10 + c.got });
    }
    for (const [address, name] of o.contacts?.() ?? []) {
      const r = { address, ...(name ? { name } : {}) };
      if (!recipientMatches(r, query) || !parse(emailRecipient, address).ok) continue;
      const had = out.get(address);
      out.set(address, { ...r, ...(had?.name && !name ? { name: had.name } : {}), source: "contact", score: (had?.score ?? 0) + 5 });
    }
    return [...out.values()].sort((a, b) => b.score - a.score || a.address.localeCompare(b.address)).slice(0, limit);
  }

  async function profile(ctx: RequestContext): Promise<Out<{ emailAddress: string; historyId: string }>> {
    const r = await client.get(client.path(["profile"]), opts(ctx));
    if (!r.ok) return r;
    const e = r.body?.emailAddress;
    const h = r.body?.historyId;
    if (typeof e !== "string" || typeof h !== "string" || !/^\d{1,20}$/.test(h)) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable profile.");
    return { ok: true, data: { emailAddress: e, historyId: h } };
  }

  /** In how many ms a whole thread nobody waits for may be read (client.ts roomIn), with the question of its Primary tab; 0: now. */
  const threadRoomIn = () => client.roomIn(THREAD_UNITS);

  return { email, client, threadRoomIn, historyChanged: changed, sendAs, sentName, signatureWords, listThreads, threadIDs, unread, readThread, readCursor, search, markRead, modifyThread, labelThread, unsubscribe, draftReply, draftRecipientPreview, sendReply, compose, forward, attachment, emailHtml, profile, saveDraft, getDraft, draftOfThread, deleteDraft, deleteCopy, sendDraftAs, mirrorState, recipients };
}
