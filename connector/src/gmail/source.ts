// One Gmail account as a J-Inbox source: lists (as merge sources), reading a thread, search,
// unread summary, the writes (mark read, archive, reply-all draft and send, new email) and
// attachments. Every Gmail call goes through the account's GmailClient.
import {
  GMAIL_ID_RE,
  GMAIL_ATTACHMENT_ID_RE,
  GMAIL_NETWORK,
  LIST_SCAN_BUDGET_MS,
  MAX_CURSOR_LENGTH,
  MAX_EMAIL_CID_IMAGE_BYTES,
  MAX_EMAIL_CID_TOTAL_BYTES,
  MAX_EMAIL_HTML_BYTES,
  MAX_EMAIL_TEXT_LENGTH,
  MAX_MEDIA_BYTES,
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
  emailRecipient,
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
  type MailLabel,
  type MailLabelOp,
  type MessageItem,
} from "@j-inbox/protocol";
import { lookup } from "node:dns/promises";
import { isIP } from "node:net";
import { createHash } from "node:crypto";
import { contactName } from "../contacts.ts";
import { SourceFailure, type MergeItem, type SourcePage } from "../merge.ts";
import { CursorTooLong, RequestAborted } from "../pager.ts";
import type { RequestContext } from "../actions.ts";
import type { GCall, GmailClient } from "./client.ts";
import { activityMs, charsetOfPart, forwardParts, header, htmlParts, inlineHtmlOf, isDraft, mapGmailMessage, mapGmailThread, messageBody, partsByContentId, primaryAsk, threadLabels, threadMessages, type GMessage, type GPart, type GThread } from "./map.ts";
import { cidReferences, imageDataUri, inlineCidImages, shownIfDiffers } from "./email-html.ts";
import { emailMarkdownToText } from "@j-inbox/protocol/email-markdown";
import { b64urlToBytes, buildMessage, decodeCharset, forwardSubject, forwardText, headerText, parseAddressList, rawForGmail, replyAllRecipients, replyReferences, replySenderRecipients, replySubject, splitQuoted, type OutgoingFile } from "./mime.ts";
import { sniffImageType } from "../media.ts";
import { GMAIL_BATCH_SIZE } from "./batch.ts";
import { ThreadMetaCache, keptThread } from "./meta-cache.ts";
import { ownSendName } from "./own.ts";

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
const MAX_SCAN_PAGES = 5;
/** Task #395: Message-IDs asked of Gmail's Primary tab in one list call (placePrimary), and the answers kept. */
const PRIMARY_ASKS_AT_ONCE = 20;
const PRIMARY_KEPT_ENTRIES = 5000;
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

/** A position in a Gmail list: page token (null = first page) and offset in that page. A cursor from before HAC-63 may carry a third number (To do's count), read and ignored. */
type Pos = { t: string | null; o: number };
function encodePos(p: Pos): string {
  const s = "g1." + b64(JSON.stringify([p.t, p.o]));
  if (s.length > MAX_CURSOR_LENGTH) throw new CursorTooLong();
  return s;
}
function decodePos(s: string | null): Pos | null {
  if (s === null) return { t: null, o: 0 };
  if (!s.startsWith("g1.")) return null;
  try {
    const v = JSON.parse(unb64(s.slice(3)));
    if (Array.isArray(v) && (v.length === 2 || (v.length === 3 && Number.isSafeInteger(v[2]) && v[2] >= 0)) && (v[0] === null || (typeof v[0] === "string" && v[0].length <= 512)) && Number.isSafeInteger(v[1]) && v[1] >= 0 && v[1] <= 500) return { t: v[0], o: v[1] };
  } catch {}
  return null;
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
  return { q: q.join(" "), keep: (c) => keeps.every((k) => k(c)), ...(lowPriority === undefined ? {} : { lowPriority }), ...(spamTrash ? { spamTrash } : {}), ...(placed ? { placed } : {}) };
}

/**
 * Task #356: what an email the owner writes in Hachi may carry beyond a reply's text and one file: their own To and Cc
 * (a reply's, in place of the thread's people), Bcc, several files, a subject, and whether it is a Gmail draft.
 */
export type MailExtra = { to?: string[]; cc?: string[]; bcc?: string[]; subject?: string; files?: OutgoingFile[]; draft?: boolean };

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
};

/** Task #356: the Markdown of the drafts saved from here, by draft id (the plain part Gmail keeps is its words without the marks). */
const DRAFT_WORDS_KEPT = 200;
/** Task #356: an agent draft's mirror's place in Gmail, asked at most this often (draft_store_get with mail). */
export const MIRROR_CHECK_MS = 5_000;
/**
 * Task #356 review: a send of a draft gone from Gmail whose last save here is not known (the computer restarted since): an
 * email the owner sent in its thread this recently counts as that draft gone out.
 */
const DRAFT_GONE_LOOKBACK_MS = 15 * 60_000;
/** Task #356 review: what a send of a draft no longer in Gmail says (sources.ts; the page offers to send it as a new email). */
export const DRAFT_GONE_MESSAGE = "This draft is no longer in Gmail (it was sent or deleted there), so nothing was sent. Look in Sent before sending it again.";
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
}) {
  const { email, client } = o;
  const now = o.now ?? Date.now;
  const opts = (ctx: RequestContext) => ({ signal: ctx.signal });

  function checkTime(ctx: RequestContext) {
    if (ctx.signal?.aborted) throw new RequestAborted();
  }

  // Thread metadata by id, valid while the thread's historyId (from threads.list) is unchanged: the
  // inbox lists the same threads again and again, and each fetch costs Gmail quota. The service
  // shares one cache, kept on disk (meta-cache.ts), across its accounts.
  const metaCache = o.metaCache ?? new ThreadMetaCache();
  const metaPath = (id: string) => client.path(["threads", id], { format: "metadata", metadataHeaders: META_HEADERS });

  /** Metadata of many threads: cached ones as they are, the rest in Gmail batch requests. null = gone (404). */
  async function threadMetas(ids: string[], historyOf: (id: string) => string | undefined, ctx: RequestContext): Promise<(GThread | null)[]> {
    const out: (GThread | null | undefined)[] = ids.map((id) => metaCache.get(email, id, historyOf(id)) ?? undefined);
    const missing = ids.map((_, i) => i).filter((i) => out[i] === undefined);
    for (let k = 0; k < missing.length; k += GMAIL_BATCH_SIZE) {
      checkTime(ctx);
      const part = missing.slice(k, k + GMAIL_BATCH_SIZE);
      const got = await client.batchGet(part.map((i) => metaPath(ids[i]!)), opts(ctx));
      part.forEach((i, j) => {
        const r = got[j]!;
        if (!r.ok && r.error.code === "NOT_FOUND") return void (out[i] = null);
        const raw = must(r);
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
   * to answer leaves the label's category, as before.
   */
  const primaryKnown = new Map<string, boolean>();
  function keepPrimary(key: string, v: boolean) {
    primaryKnown.delete(key);
    primaryKnown.set(key, v);
    if (primaryKnown.size > PRIMARY_KEPT_ENTRIES) primaryKnown.delete(primaryKnown.keys().next().value!);
  }
  async function placePrimary(found: { chat: ChatSummary; thread: GThread }[], ctx: RequestContext, placed?: ListFilter["placed"]): Promise<void> {
    const setPrimary = (c: ChatSummary) => ((c.mailCategory = "primary"), (c.isLowPriority = false));
    const ask: { chat: ChatSummary; messageID: string; key: string }[] = [];
    for (const { chat, thread } of found) {
      const l = chat.mailLabels;
      if (!chat.mailCategory || chat.mailCategory === "primary" || !l?.includes("INBOX") || l.includes("SPAM") || l.includes("TRASH")) continue;
      if (placed === "other") continue;
      if (placed === "primary") {
        setPrimary(chat);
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
        inPrimary = new Set((await threadIDs(`in:inbox category:primary {${part.map((a) => `rfc822msgid:${a.messageID}`).join(" ")}}`, null, ctx)).ids);
      } catch (e) {
        if (e instanceof RequestAborted) throw e;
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
    let pos: Pos = start;
    let hasMore = false;
    let resume: Pos | null = null;
    const pageSize = Math.min(100, Math.max(limit + 5, 20));
    for (let pages = 1; ; pages++) {
      checkTime(ctx);
      const list = must(await client.get(client.path(["threads"], { q: filter.q || undefined, maxResults: String(pageSize), pageToken: pos.t ?? undefined, includeSpamTrash: filter.spamTrash ? "true" : undefined }), opts(ctx)));
      const listed: { id: string; historyId?: string }[] = Array.isArray(list?.threads)
        ? list.threads.filter((t: any) => typeof t?.id === "string").map((t: any) => ({ id: t.id, ...(typeof t.historyId === "string" && t.historyId ? { historyId: t.historyId } : {}) }))
        : [];
      const ids = listed.map((t) => t.id);
      const historyOf = new Map(listed.map((t) => [t.id, t.historyId]));
      const next: string | null = typeof list?.nextPageToken === "string" && list.nextPageToken ? list.nextPageToken : null;
      let i = pos.o;
      while (i < ids.length && kept.length < limit) {
        const chunk = ids.slice(i, i + Math.min(GMAIL_BATCH_SIZE, limit - kept.length + 2));
        const got = await threadMetas(chunk, (id) => historyOf.get(id), ctx);
        const mapped = got.map((t) => {
          const urls: string[] = [];
          const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
          return { t, chat, urls };
        });
        await placePrimary(
          mapped.flatMap((m) => (m.chat && m.t ? [{ chat: m.chat, thread: m.t }] : [])),
          ctx,
          filter.placed,
        );
        for (let j = 0; j < chunk.length; j++) {
          const idx = i + j;
          const after: Pos = idx + 1 < ids.length ? { t: pos.t, o: idx + 1 } : next ? { t: next, o: 0 } : { t: pos.t, o: ids.length };
          const { chat, urls } = mapped[j]!;
          if (chat && filter.lowPriority !== undefined) chat.isLowPriority = filter.lowPriority;
          if (chat && filter.keep(chat)) kept.push({ item: { value: chat, time: activityMs(chat), key: chat.id, urls }, after });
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
      if (!next) {
        hasMore = false;
        resume = null;
        break;
      }
      pos = { t: next, o: 0 };
      if (pages >= maxPages || now() - t0 >= budget || (ctx.deadline !== undefined && now() >= ctx.deadline)) {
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
        if (n < items.length) return n > 0 ? encodePos(kept[n - 1]!.after) : cursor === null ? encodePos({ t: null, o: 0 }) : cursor;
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

  /** Unread chats in the primary inbox, newest first (unread_summary). */
  async function unread(limit: number, ctx: RequestContext): Promise<{ items: MergeItem<ChatSummary>[]; truncated: boolean }> {
    const page = await listThreads({ q: `is:unread ${Q_PRIMARY}`, keep: (c) => c.unreadCount > 0 && !c.isArchived, lowPriority: false, placed: "primary" }, null, limit, ctx);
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

  /** Messages matching a Gmail query, newest first, as a merge source page; chats of the returned messages in `chats`. */
  async function search(q: string, keep: (m: MessageItem) => boolean, cursor: string | null, limit: number, ctx: RequestContext, chats: Map<string, { chat: ChatSummary; urls: string[] }>): Promise<SourcePage<MessageItem>> {
    const start = decodePos(cursor);
    if (!start) throw new SourceFailure(makeError("BAD_PARAMS", "cursor is not from this search."));
    checkTime(ctx);
    const pageSize = Math.min(100, Math.max(limit + 5, 20));
    const list = must(await client.get(client.path(["messages"], { q, maxResults: String(pageSize), pageToken: start.t ?? undefined }), opts(ctx)));
    const refs: { id: string; threadId: string }[] = Array.isArray(list?.messages) ? list.messages.filter((m: any) => typeof m?.id === "string" && typeof m?.threadId === "string") : [];
    const next: string | null = typeof list?.nextPageToken === "string" && list.nextPageToken ? list.nextPageToken : null;
    const slice = refs.slice(start.o, start.o + limit);
    const msgs: (GMessage | null)[] = [];
    for (let k = 0; k < slice.length; k += GMAIL_BATCH_SIZE) {
      checkTime(ctx);
      const got = await client.batchGet(slice.slice(k, k + GMAIL_BATCH_SIZE).map((r) => client.path(["messages", r.id], { format: "metadata", metadataHeaders: META_HEADERS })), opts(ctx));
      for (const g of got) msgs.push(!g.ok && g.error.code === "NOT_FOUND" ? null : (must(g) as GMessage));
    }
    const kept: { item: MergeItem<MessageItem>; after: Pos }[] = [];
    for (let j = 0; j < slice.length; j++) {
      const idx = start.o + j;
      const after: Pos = idx + 1 < refs.length ? { t: start.t, o: idx + 1 } : next ? { t: next, o: 0 } : { t: start.t, o: refs.length };
      const raw = msgs[j];
      if (!raw || isDraft(raw)) continue;
      const urls: string[] = [];
      const m = mapGmailMessage(raw, email, { photo: o.photo, onAsset: (u) => urls.push(u) });
      if (!m || !keep(m)) continue;
      kept.push({ item: { value: m, time: Number(m.sortKey), key: `${m.chatID}\u0000${m.id}`, urls }, after });
    }
    // The chats of these messages (their thread metadata, batched).
    const threads = [...new Set(kept.map((k) => k.item.value.chatID))].filter((id) => !chats.has(id));
    const metas = await threadMetas(
      threads.map((chatID) => chatID.slice(chatID.lastIndexOf(":") + 1)),
      () => undefined,
      ctx,
    );
    const found: { chatID: string; chat: ChatSummary; thread: GThread; urls: string[] }[] = [];
    threads.forEach((chatID, i) => {
      const t = metas[i];
      const urls: string[] = [];
      const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
      if (chat && t) found.push({ chatID, chat: { ...chat, preview: null }, thread: t, urls });
    });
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
    if (!messageID || !read) return modifyThread(threadId, read ? [] : ["UNREAD"], read ? ["UNREAD"] : [], ctx);
    // Read up to one message: every message of the thread up to and including it.
    const t = await client.get(client.path(["threads", threadId], { format: "minimal" }), opts(ctx));
    if (!t.ok) return t;
    const msgs = threadMessages(t.body as GThread);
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

  function replyRecipients(payload: GPart | undefined, all = true) {
    return (all ? replyAllRecipients : replySenderRecipients)({
      from: parseAddressList(header(payload, "From"), 1),
      replyTo: parseAddressList(header(payload, "Reply-To")),
      to: parseAddressList(header(payload, "To")),
      cc: parseAddressList(header(payload, "Cc")),
    }, email);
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
    const first = contactName(mailbox.address) ?? mailbox.name;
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
        buildMessage({ from: self(), to, cc, ...(extra.bcc?.length ? { bcc: extra.bcc.map((address) => ({ address })) } : {}), subject, text, ...(h.data.inReplyTo ? { inReplyTo: h.data.inReplyTo } : {}), ...(h.data.references ? { references: h.data.references } : {}), date: new Date(now()), ...(attachment ? { attachment } : {}), ...(extra.files?.length ? { attachments: extra.files } : {}), ...(extra.draft ? { draft: true } : {}) }),
      );
    } catch {
      return fail("BAD_PARAMS", "An address is not valid.");
    }
    return { ok: true, data: { raw, head: { targetId: h.data.targetId, subject, to, cc } } };
  }

  async function draftReply(threadId: string, text: string, ctx: RequestContext): Promise<Out<null>> {
    const b = await buildReply(threadId, text, undefined, ctx, true);
    if (!b.ok) return b;
    const r = await client.write(client.path(["drafts"]), { message: { raw: b.data.raw, threadId } }, opts(ctx));
    return r.ok ? { ok: true, data: null } : r;
  }

  /** A reply-all in the thread (`all` false: to the sender only, task #181); with a file, multipart/mixed (still threaded). */
  async function sendReply(threadId: string, text: string, replyTo: string | undefined, ctx: RequestContext, attachment?: OutgoingFile, all = true, extra: MailExtra = {}): Promise<Out<{ id: string; threadId: string }>> {
    const b = await buildReply(threadId, text, replyTo, ctx, false, attachment, all, extra);
    if (!b.ok) return b;
    const r = await client.write(client.path(["messages", "send"]), { raw: b.data.raw, threadId }, opts(ctx));
    if (!r.ok) return r;
    const id = r.body?.id;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id)) return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check the thread before sending again.");
    return { ok: true, data: { id, threadId: typeof r.body?.threadId === "string" ? r.body.threadId : threadId } };
  }

  async function compose(p: { to: string[]; cc?: string[]; bcc?: string[]; subject: string; text?: string }, ctx: RequestContext, attachment?: OutgoingFile, files: OutgoingFile[] = []): Promise<Out<{ id: string; threadId: string }>> {
    let raw: string;
    try {
      raw = rawForGmail(buildMessage({ from: self(), to: p.to.map((a) => ({ address: a })), cc: (p.cc ?? []).map((a) => ({ address: a })), ...(p.bcc?.length ? { bcc: p.bcc.map((a) => ({ address: a })) } : {}), subject: p.subject, text: p.text ?? "", date: new Date(now()), ...(attachment ? { attachment } : {}), ...(files.length ? { attachments: files } : {}) }));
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
   * message's head and its text, and its files (with `extra`, at most MAX_MEDIA_BYTES all together).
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
      if (total + size > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "This email's files are larger than an email may carry (25 MiB all together). Forward it without them from Gmail.");
      const bytes = await partBytes(messageId, part, ctx);
      if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment. Try again.");
      total += bytes.length;
      if (total > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "This email's files are larger than an email may carry (25 MiB all together). Forward it without them from Gmail.");
      const type = String(part.mimeType ?? "").toLowerCase();
      files.push({ fileName: headerText(part.filename, 255) || "file", mimeType: MIME_RE.test(type) ? type : "application/octet-stream", bytes });
    }
    const body = forwardText(p.text ?? "", { from: h("From"), date: h("Date"), subject: h("Subject"), to: h("To"), cc: h("Cc"), body: messageBody(msg.payload) ?? "" });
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

  /** An attachment's bytes (Gmail sends it whole, base64url). */
  async function attachment(messageId: string, attachmentId: string, ctx: RequestContext): Promise<Out<{ mimeType: string; fileName: string | null; bytes: Uint8Array }>> {
    const m = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
    if (!m.ok) return m;
    let part: GPart | null = null;
    const walk = (p: GPart | undefined, d: number) => {
      if (!p || d > 12 || part) return;
      if (p.body?.attachmentId === attachmentId) part = p;
      for (const c of p.parts ?? []) walk(c, d + 1);
    };
    walk((m.body as GMessage).payload, 0);
    const found = part as GPart | null;
    if (found && typeof found.body?.size === "number" && found.body.size > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "This file is larger than J-Inbox relays (25 MiB).");
    const a = await client.get(client.path(["messages", messageId, "attachments", attachmentId]), opts(ctx));
    if (!a.ok) return a;
    const bytes = typeof a.body?.data === "string" ? b64urlToBytes(a.body.data) : null;
    if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment.");
    if (bytes.length > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "This file is larger than J-Inbox relays (25 MiB).");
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
  /** The message as a thread read just got it, if still fresh and of that thread (a draft is refused after, as ever). */
  const fullOf = (messageId: string, threadId: string): GMessage | null => {
    const f = fullKept.get(messageId);
    if (!f) return null;
    if (f.until <= now()) {
      fullKept.delete(messageId);
      return null;
    }
    return f.threadId === threadId ? f.m : null;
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

  /** A part's bytes, held in the message or by attachmentId. null: unreadable. */
  async function partBytes(messageId: string, p: GPart, ctx: RequestContext): Promise<Uint8Array | null> {
    if (typeof p.body?.data === "string") return b64urlToBytes(p.body.data);
    const id = p.body?.attachmentId;
    if (typeof id !== "string" || !GMAIL_ATTACHMENT_ID_RE.test(id)) return null;
    const a = await client.get(client.path(["messages", messageId, "attachments", id]), opts(ctx));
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

  /** The Markdown of the drafts saved from here (the plain part Gmail keeps is its words without the marks). Memory only, bounded. */
  const draftWords = new Map<string, string>();
  /** When each of them was last saved from here (sendDraftAs: an email sent in its thread after that is that draft gone out). */
  const draftSaved = new Map<string, number>();
  const keepWords = (draftId: string, text: string) => {
    draftWords.delete(draftId);
    draftWords.set(draftId, text);
    draftSaved.delete(draftId);
    draftSaved.set(draftId, now());
    while (draftWords.size > DRAFT_WORDS_KEPT) draftWords.delete(draftWords.keys().next().value!);
    while (draftSaved.size > DRAFT_WORDS_KEPT) draftSaved.delete(draftSaved.keys().next().value!);
  };
  const sameWords = (a: string, b: string) => a.replace(/\s+/g, " ").trim() === b.replace(/\s+/g, " ").trim();
  const addresses = (list: EmailPerson[] | undefined) => (list ?? []).map((p) => p.address.toLowerCase()).filter((a) => parse(emailRecipient, a).ok).slice(0, 50);

  /** A draft's files (its message's attachments), each with its ref (mail-compose.ts mailFileRefOf) and the part its bytes are in. */
  async function draftFilesOf(payload: GPart | undefined): Promise<{ file: MailDraftFile; part: GPart }[]> {
    const out: { file: MailDraftFile; part: GPart }[] = [];
    const seen = new Map<string, number>();
    for (const part of forwardParts(payload)) {
      const fileName = sanitizeFileName(headerText(part.filename, 255)) || "file";
      const mimeType = cleanMimeType(String(part.mimeType ?? "").toLowerCase());
      const size = typeof part.body?.size === "number" && part.body.size >= 0 ? part.body.size : 0;
      const k = `${fileName}\u0000${mimeType}\u0000${size}`;
      const nth = seen.get(k) ?? 0;
      seen.set(k, nth + 1);
      out.push({ file: { ref: await mailFileRefOf({ fileName, mimeType, size }, nth), fileName, mimeType, size }, part });
    }
    return out;
  }

  /** New files as a draft's (their refs), after `before` ones: the same name, type and size count on from them. */
  async function newFileRefs(files: OutgoingFile[], before: MailDraftFile[]): Promise<MailDraftFile[]> {
    const seen = new Map<string, number>();
    for (const f of before) seen.set(`${f.fileName}\u0000${f.mimeType}\u0000${f.size}`, (seen.get(`${f.fileName}\u0000${f.mimeType}\u0000${f.size}`) ?? 0) + 1);
    const out: MailDraftFile[] = [];
    for (const f of files) {
      const fileName = sanitizeFileName(f.fileName) || "file";
      const mimeType = cleanMimeType(f.mimeType);
      const k = `${fileName}\u0000${mimeType}\u0000${f.bytes.length}`;
      const nth = seen.get(k) ?? 0;
      seen.set(k, nth + 1);
      out.push({ ref: await mailFileRefOf({ fileName, mimeType, size: f.bytes.length }, nth), fileName, mimeType, size: f.bytes.length });
    }
    return out;
  }

  /** users.drafts.get: the draft's message (format full: its words and files). */
  async function draftMessage(draftId: string, format: "full" | "minimal", ctx: RequestContext): Promise<Out<GMessage>> {
    const r = await client.get(client.path(["drafts", draftId], { format }), opts(ctx));
    if (!r.ok) return r.error.code === "NOT_FOUND" ? fail("NOT_FOUND", "That draft is not in Gmail any more (sent or deleted).") : r;
    const m = r.body?.message as GMessage | undefined;
    if (!m || typeof m.id !== "string" || !GMAIL_ID_RE.test(m.id) || typeof m.threadId !== "string" || !GMAIL_ID_RE.test(m.threadId)) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable draft.");
    return { ok: true, data: m };
  }

  /**
   * email_draft_save, and a send of a draft (sendDraftAs): the draft made (users.drafts.create) or brought up to date
   * (users.drafts.update) with `c`. It keeps its own files but `c.drop`, and takes `c.files` (a file already on it, the same
   * name, type and size, is not put on twice: an agent's file on its mirrored draft). All files together at most
   * MAX_MEDIA_BYTES. A new email's draft is a thread of its own, which Gmail may number anew with each save.
   */
  async function saveDraft(c: DraftContent, ctx: RequestContext): Promise<Out<MailDraftView & { messageId: string }>> {
    let kept: { file: MailDraftFile; bytes: Uint8Array }[] = [];
    const threadId = c.threadId;
    if (c.draftId) {
      const d = await draftMessage(c.draftId, "full", ctx);
      if (!d.ok) return d;
      if (c.threadId && d.data.threadId !== c.threadId) return fail("BAD_PARAMS", "That draft is in another email thread.");
      const drop = new Set(c.drop ?? []);
      let total = 0;
      for (const f of await draftFilesOf(d.data.payload)) {
        if (drop.has(f.file.ref)) continue;
        total += f.file.size;
        if (total > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "This draft's files are larger than an email may carry (25 MiB all together).");
        checkTime(ctx);
        const bytes = await partBytes(d.data.id!, f.part, ctx);
        if (!bytes) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable attachment. Try again.");
        kept.push({ file: { ...f.file, size: bytes.length }, bytes });
      }
    }
    const same = (f: OutgoingFile) => kept.some((k) => k.file.fileName === (sanitizeFileName(f.fileName) || "file") && k.file.mimeType === cleanMimeType(f.mimeType) && k.file.size === f.bytes.length);
    const added = (c.files ?? []).filter((f) => !same(f));
    const files: OutgoingFile[] = [...kept.map((k) => ({ fileName: k.file.fileName, mimeType: k.file.mimeType, bytes: k.bytes })), ...added];
    if (files.reduce((n, f) => n + f.bytes.length, 0) > MAX_MEDIA_BYTES) return fail("TOO_LARGE", "These files are larger than an email may carry (25 MiB all together).");
    let raw: string;
    let head: { targetId?: string; subject: string; to: string[]; cc: string[] };
    if (threadId) {
      const b = await buildReply(threadId, c.text, c.replyTo, ctx, false, undefined, c.all !== false, { ...(c.to ? { to: c.to } : {}), ...(c.cc ? { cc: c.cc } : {}), ...(c.bcc ? { bcc: c.bcc } : {}), ...(c.subject !== undefined ? { subject: c.subject } : {}), files, draft: true });
      if (!b.ok) return b;
      raw = b.data.raw;
      head = { targetId: b.data.head.targetId, subject: b.data.head.subject, to: addresses(b.data.head.to), cc: addresses(b.data.head.cc) };
    } else {
      try {
        raw = rawForGmail(buildMessage({ from: self(), to: (c.to ?? []).map((address) => ({ address })), cc: (c.cc ?? []).map((address) => ({ address })), ...(c.bcc?.length ? { bcc: c.bcc.map((address) => ({ address })) } : {}), subject: c.subject ?? "", text: c.text, date: new Date(now()), ...(files.length ? { attachments: files } : {}), draft: true }));
      } catch {
        return fail("BAD_PARAMS", "An address is not valid.");
      }
      head = { subject: c.subject ?? "", to: c.to ?? [], cc: c.cc ?? [] };
    }
    const message = { raw, ...(threadId ? { threadId } : {}) };
    const r = c.draftId ? await client.put(client.path(["drafts", c.draftId]), { id: c.draftId, message }, opts(ctx)) : await client.write(client.path(["drafts"]), { message }, opts(ctx));
    if (!r.ok) return r.error.code === "NOT_FOUND" ? fail("NOT_FOUND", "That draft is not in Gmail any more (sent or deleted).") : r;
    const draftId = r.body?.id;
    const msg = r.body?.message;
    if (typeof draftId !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(draftId) || typeof msg?.id !== "string" || !GMAIL_ID_RE.test(msg.id) || typeof msg?.threadId !== "string" || !GMAIL_ID_RE.test(msg.threadId))
      return fail("UNKNOWN_OUTCOME", "Gmail took the draft but its answer was unreadable. Look in Drafts before saving again.");
    keepWords(draftId, c.text);
    return {
      ok: true,
      data: {
        accountID: gmailAccountID(email),
        draftId,
        chatID: gmailChatID(email, msg.threadId),
        ...(head.targetId ? { replyToMessageID: head.targetId } : {}),
        to: head.to,
        cc: head.cc,
        bcc: c.bcc ?? [],
        subject: headerText(head.subject, 500),
        text: c.text,
        files: [...kept.map((k) => k.file), ...(await newFileRefs(added, kept.map((k) => k.file)))],
        updatedAt: new Date(now()).toISOString(),
        messageId: msg.id,
      },
    };
  }

  /** email_draft_get: a draft as the composer resumes it (the Markdown saved from here, unless Gmail's words changed since). */
  async function getDraft(draftId: string, ctx: RequestContext): Promise<Out<MailDraftView>> {
    const d = await draftMessage(draftId, "full", ctx);
    if (!d.ok) return d;
    const m = d.data;
    const t = await client.get(client.path(["threads", m.threadId!], { format: "metadata", metadataHeaders: ["Message-ID"] }), opts(ctx));
    if (!t.ok) return t;
    const real = threadMessages(t.body as GThread);
    const inReplyTo = header(m.payload, "In-Reply-To").trim();
    const replyTo = real.length ? (real.find((x) => header(x.payload, "Message-ID").trim() === inReplyTo) ?? real.at(-1)!).id : undefined;
    const plain = sanitizeText(messageBody(m.payload) ?? "");
    const saved = draftWords.get(draftId);
    const words = saved !== undefined && sameWords(emailMarkdownToText(saved), plain) ? saved : splitQuoted(plain).main.replace(/\s+$/, "");
    const at = Number(m.internalDate);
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
        subject: headerText(header(m.payload, "Subject"), 500),
        text: truncateText(words, MAX_SEND_TEXT_LENGTH).text,
        files: (await draftFilesOf(m.payload)).map((f) => f.file).slice(0, 20),
        updatedAt: new Date(Number.isFinite(at) && at > 0 ? at : now()).toISOString(),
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

  /** email_draft_delete (users.drafts.delete). false: it was not there any more. */
  async function deleteDraft(draftId: string, ctx: RequestContext): Promise<Out<boolean>> {
    const r = await client.del(client.path(["drafts", draftId]), opts(ctx));
    if (r.ok) return { ok: true, data: true };
    return r.error.code === "NOT_FOUND" ? { ok: true, data: false } : r;
  }

  /**
   * A send with mailDraftId: the draft brought up to `c` (saveDraft), then users.drafts.send, so Drafts keeps no copy of what
   * went. Task #356 review: gone from Gmail, it is never sent again as a new email without the owner's say: that draft is most
   * often gone because it went already (sent from Gmail, or by this send before an answer lost with a restart), and its own
   * files went with it. A reply whose thread has an email of the owner's sent since the draft was last saved here (or, not
   * known, lately): that email, as this send's (a retry is then the same send); otherwise NOT_FOUND, DRAFT_GONE_MESSAGE.
   */
  async function sendDraftAs(c: DraftContent & { draftId: string }, ctx: RequestContext): Promise<Out<{ id: string; threadId: string }>> {
    const saved = await saveDraft(c, ctx);
    if (!saved.ok) return saved.error.code === "NOT_FOUND" && saved.error.message.startsWith("That draft is not in Gmail") ? draftGone(c, ctx) : saved;
    const r = await client.write(client.path(["drafts", "send"]), { id: saved.data.draftId }, opts(ctx));
    if (!r.ok) return r.error.code === "NOT_FOUND" ? fail("UNKNOWN_OUTCOME", "Gmail lost the draft as it was being sent. Look in Sent before sending again.") : r;
    const id = r.body?.id;
    const tid = r.body?.threadId;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id) || typeof tid !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(tid)) return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check Sent before sending again.");
    draftWords.delete(saved.data.draftId);
    return { ok: true, data: { id, threadId: tid } };
  }

  /** sendDraftAs of a draft no longer in Gmail: the owner's email that took its place in its thread, or NOT_FOUND. */
  async function draftGone(c: DraftContent & { draftId: string }, ctx: RequestContext): Promise<Out<{ id: string; threadId: string }>> {
    if (c.threadId) {
      const since = draftSaved.get(c.draftId) ?? now() - DRAFT_GONE_LOOKBACK_MS;
      const t = await sentSince(c.threadId, since, ctx);
      if (t && t !== "gone" && t.sent) return { ok: true, data: { id: t.sent, threadId: c.threadId } };
    }
    return fail("NOT_FOUND", DRAFT_GONE_MESSAGE);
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

  return { email, client, sendAs, sentName, listThreads, threadIDs, unread, readThread, readCursor, search, markRead, modifyThread, labelThread, unsubscribe, draftReply, draftRecipientPreview, sendReply, compose, forward, attachment, emailHtml, profile, saveDraft, getDraft, draftOfThread, deleteDraft, sendDraftAs, mirrorState, recipients };
}
