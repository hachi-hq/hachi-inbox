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
  gmailChatID,
  isDraftRecipientName,
  makeError,
  sanitizeText,
  truncateText,
  type ActionParams,
  type ActionResult,
  type ChatSummary,
  type ErrorBody,
  type MessageItem,
} from "@j-inbox/protocol";
import { createHash } from "node:crypto";
import { contactName } from "../contacts.ts";
import { SourceFailure, type MergeItem, type SourcePage } from "../merge.ts";
import { CursorTooLong, RequestAborted } from "../pager.ts";
import type { RequestContext } from "../actions.ts";
import type { GCall, GmailClient } from "./client.ts";
import { activityMs, charsetOfPart, forwardParts, header, htmlParts, inlineHtmlOf, isDraft, mapGmailMessage, mapGmailThread, messageBody, partsByContentId, threadMessages, type GMessage, type GPart, type GThread } from "./map.ts";
import { cidReferences, imageDataUri, inlineCidImages, shownIfDiffers } from "./email-html.ts";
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
/** Emails' HTML (their cid: pictures in) kept in memory, here on the Mac and nowhere else: opening and folding an email again costs no Gmail quota. */
const HTML_KEPT_ENTRIES = 8;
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
};

/** Gmail query and post-filter for list_chats params (network/accountIDs are routed before). */
export function listFilterFor(p: Partial<ActionParams<"list_chats">>): ListFilter {
  const q: string[] = [];
  const keeps: ((c: ChatSummary) => boolean)[] = [];
  let lowPriority: boolean | undefined;
  if (p.inbox === "primary") q.push(Q_PRIMARY), keeps.push((c) => !c.isArchived), (lowPriority = false);
  else if (p.inbox === "low-priority") q.push(Q_LOW_PRIORITY), keeps.push((c) => !c.isArchived), (lowPriority = true);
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
  return { q: q.join(" "), keep: (c) => keeps.every((k) => k(c)), ...(lowPriority === undefined ? {} : { lowPriority }) };
}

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
   * Threads matching `filter`, newest first, from the list position `cursor`: up to `limit` kept
   * chats, scanning at most a few Gmail pages. A merge source page.
   */
  async function listThreads(filter: ListFilter, cursor: string | null, limit: number, ctx: RequestContext): Promise<SourcePage<ChatSummary>> {
    const start = decodePos(cursor);
    if (!start) throw new SourceFailure(makeError("BAD_PARAMS", "cursor is not from this list."));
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
      const list = must(await client.get(client.path(["threads"], { q: filter.q || undefined, maxResults: String(pageSize), pageToken: pos.t ?? undefined }), opts(ctx)));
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
        const threadOf = new Map(chunk.map((id, k) => [id, got[k]!]));
        for (let j = 0; j < chunk.length; j++) {
          const idx = i + j;
          const after: Pos = idx + 1 < ids.length ? { t: pos.t, o: idx + 1 } : next ? { t: next, o: 0 } : { t: pos.t, o: ids.length };
          const urls: string[] = [];
          const t = threadOf.get(chunk[j]!);
          const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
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
    const page = await listThreads({ q: `is:unread ${Q_PRIMARY}`, keep: (c) => c.unreadCount > 0 && !c.isArchived, lowPriority: false }, null, limit, ctx);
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
    const r = await client.get(client.path(["threads", threadId], { format: "full" }), opts(ctx));
    if (!r.ok) return r;
    const t = r.body as GThread;
    const chatURLs: string[] = [];
    const chat = mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => chatURLs.push(u) });
    if (!chat) return fail("NOT_FOUND", "This email thread is empty or was deleted.");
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
    threads.forEach((chatID, i) => {
      const t = metas[i];
      const urls: string[] = [];
      const chat = t ? mapGmailThread(t, email, { photo: o.photo, onAsset: (u) => urls.push(u) }) : null;
      if (chat) chats.set(chatID, { chat: { ...chat, preview: null }, urls });
    });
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

  /** The reply-all message for a thread (to its newest message, or to `replyTo`); `all` false (task #181): to its sender only. */
  async function buildReply(threadId: string, text: string, replyTo: string | undefined, ctx: RequestContext, refuseIfDraft: boolean, attachment?: OutgoingFile, everyone = true): Promise<Out<{ raw: string }>> {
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
    const raw = rawForGmail(
      buildMessage({ from: self(), to, cc, subject: replySubject(base.subject || firstSubject), text, ...(refs.inReplyTo ? { inReplyTo: refs.inReplyTo } : {}), ...(refs.references ? { references: refs.references } : {}), date: new Date(now()), ...(attachment ? { attachment } : {}) }),
    );
    return { ok: true, data: { raw } };
  }

  async function draftReply(threadId: string, text: string, ctx: RequestContext): Promise<Out<null>> {
    const b = await buildReply(threadId, text, undefined, ctx, true);
    if (!b.ok) return b;
    const r = await client.write(client.path(["drafts"]), { message: { raw: b.data.raw, threadId } }, opts(ctx));
    return r.ok ? { ok: true, data: null } : r;
  }

  /** A reply-all in the thread (`all` false: to the sender only, task #181); with a file, multipart/mixed (still threaded). */
  async function sendReply(threadId: string, text: string, replyTo: string | undefined, ctx: RequestContext, attachment?: OutgoingFile, all = true): Promise<Out<{ id: string; threadId: string }>> {
    const b = await buildReply(threadId, text, replyTo, ctx, false, attachment, all);
    if (!b.ok) return b;
    const r = await client.write(client.path(["messages", "send"]), { raw: b.data.raw, threadId }, opts(ctx));
    if (!r.ok) return r;
    const id = r.body?.id;
    if (typeof id !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(id)) return fail("UNKNOWN_OUTCOME", "Gmail accepted the email but its answer was unreadable. Check the thread before sending again.");
    return { ok: true, data: { id, threadId: typeof r.body?.threadId === "string" ? r.body.threadId : threadId } };
  }

  async function compose(p: { to: string[]; cc?: string[]; subject: string; text?: string }, ctx: RequestContext, attachment?: OutgoingFile): Promise<Out<{ id: string; threadId: string }>> {
    let raw: string;
    try {
      raw = rawForGmail(buildMessage({ from: self(), to: p.to.map((a) => ({ address: a })), cc: (p.cc ?? []).map((a) => ({ address: a })), subject: p.subject, text: p.text ?? "", date: new Date(now()), ...(attachment ? { attachment } : {}) }));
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
  async function forward(threadId: string, messageId: string, p: { to: string[]; cc?: string[]; text?: string }, ctx: RequestContext, extra?: OutgoingFile): Promise<Out<{ id: string; threadId: string }>> {
    const m = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
    if (!m.ok) return m;
    const msg = m.body as GMessage;
    if (msg?.threadId !== threadId || isDraft(msg)) return fail("NOT_FOUND", "That message is not in this email thread.");
    const h = (n: string) => headerText(header(msg.payload, n), 2000);
    const files: OutgoingFile[] = [];
    let total = extra?.bytes.length ?? 0;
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
      raw = rawForGmail(buildMessage({ from: self(), to: p.to.map((a) => ({ address: a })), cc: (p.cc ?? []).map((a) => ({ address: a })), subject: forwardSubject(h("Subject")), text: body, plain: true, date: new Date(now()), ...(extra ? { attachment: extra } : {}), attachments: files }));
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
    const r = await client.get(client.path(["messages", messageId], { format: "full" }), opts(ctx));
    if (!r.ok) return r;
    const m = r.body as GMessage;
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

  async function profile(ctx: RequestContext): Promise<Out<{ emailAddress: string; historyId: string }>> {
    const r = await client.get(client.path(["profile"]), opts(ctx));
    if (!r.ok) return r;
    const e = r.body?.emailAddress;
    const h = r.body?.historyId;
    if (typeof e !== "string" || typeof h !== "string" || !/^\d{1,20}$/.test(h)) return fail("UPSTREAM_DOWN", "Gmail sent an unreadable profile.");
    return { ok: true, data: { emailAddress: e, historyId: h } };
  }

  return { email, client, sendAs, sentName, listThreads, threadIDs, unread, readThread, readCursor, search, markRead, modifyThread, draftReply, draftRecipientPreview, sendReply, compose, forward, attachment, emailHtml, profile };
}
