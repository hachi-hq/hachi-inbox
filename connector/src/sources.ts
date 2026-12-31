// Routes catalogue actions to their source: Beeper chats, or Gmail threads (ids "gmail:..."), and
// merges list_chats / unread_summary / search_messages over Beeper and every Gmail account
// newest-first (merge.ts). Rules (design/gmail-plan.md "Mixed lists"):
//   - network "Gmail" or only Gmail accountIDs/chatIDs: only Gmail is asked; another network or
//     only Beeper ids: only Beeper (exactly the Beeper-only behaviour and cursors as before);
//     no filter: both, merged, with a "jm." cursor.
//   - a source that fails is named in `failedSources` and the others still answer; when every
//     source failed the first failure is the answer.
// With no Gmail account on this computer everything is the Beeper path, unchanged.
import {
  APP_PAUSED_MESSAGE,
  OUTLOOK_NETWORK, isOutlookID, isMailID, parseOutlookChatID,
  GMAIL_NETWORK,
  MAX_MAIL_SIGNATURE_TEXT,
  MAX_UPLOAD_BYTES,
  READ_CHAT_DEFAULT_LIMIT,
  gmailAccountID,
  gmailChatID,
  makeError,
  parseGmailAccountID,
  parseGmailChatID,
  sanitizeLine,
  sanitizeText,
  truncateText,
  type ActionParams,
  type ActionResult,
  type ChatSummary,
  type ErrorBody,
  type MailDraftView,
  type MessageItem,
} from "@j-inbox/protocol";
import { createWriteDedupe, fileRefused, sendFingerprint, type BeeperActions, type Outcome, type RequestContext, type UploadSource } from "./actions.ts";
import { UploadError } from "./uploads.ts";
import type { AssetAllowlist } from "./assets.ts";
import { hashKey, type IdempotencyCache } from "./idempotency.ts";
import { MergeCursorStore, SourceFailure, mergeCollect, type FailedSource, type MergeItem, type MergeSource, type Merged } from "./merge.ts";
import { CursorExpired, CursorTooLong, RequestAborted, fitToFrame } from "./pager.ts";
import { skipRead, skipScope } from "./skip-read.ts";
import { activityMs } from "./gmail/map.ts";
import { compactGmailCursor, listFilterFor, type DraftContent, type GmailSource } from "./gmail/source.ts";
import type { OutgoingFile } from "./gmail/mime.ts";
import type { CopySave } from "./gmail/mirror-copy.ts";
import type { OutlookService, OutlookSource } from "./outlook/service.ts";
import type { GmailService } from "./gmail/service.ts";

const err = (code: ErrorBody["code"], message: string): Outcome<never> => ({ ok: false, error: makeError(code, message) });
const isGmailNetwork = (n: string | undefined) => n !== undefined && n.toLowerCase() === GMAIL_NETWORK.toLowerCase();
const shortId = (email: string) => "g" + hashKey(email).slice(0, 10);
/** Task #356: list_chats params without Gmail's own (mailFolder, mailInbox): what Beeper is asked. */
const withoutMail = <P extends { mailFolder?: unknown; mailInbox?: unknown }>(p: P): Omit<P, "mailFolder" | "mailInbox"> => {
  const { mailFolder: _f, mailInbox: _i, ...rest } = p;
  return rest;
};

type Selection = { beeper: boolean; gmail: GmailSource[]; outlook: OutlookSource[]; beeperAccountIDs?: string[]; beeperChatIDs?: string[]; gmailThreads?: Set<string> };

export type RouterOptions = {
  beeper: BeeperActions;
  outlook?: OutlookService | null;
  gmail: GmailService | null;
  assets?: AssetAllowlist;
  /** The same write-dedupe the Beeper actions use (createWriteDedupe with the on-disk journal). */
  idempotency?: IdempotencyCache<Outcome<unknown>>;
  /** The upload store: the file of an email (attachmentId), gone once sent. */
  uploads?: UploadSource;
  /**
   * Task #356 review: agents' drafts mirrored into Gmail's Drafts (gmail/mirror.ts): never resumed as the owner's (email_draft_get
   * by thread), and a send of one (send_message mailDraftId) runs after the mirror's own saves and stops the next ones.
   */
  mirrors?: { isMirror(draftId: string): boolean; sending<T extends { ok: boolean }>(draftId: string, work: (copy?: CopySave) => Promise<T>): Promise<T> };
};

async function guarded<T>(fn: () => Promise<Outcome<T>>): Promise<Outcome<T>> {
  try {
    return await fn();
  } catch (e) {
    if (e instanceof SourceFailure) return { ok: false, error: e.body };
    if (e instanceof UploadError) return { ok: false, error: e.body };
    if (e instanceof CursorTooLong) return err("TOO_LARGE", "A page cursor is too long to continue paging. Start again without a cursor.");
    if (e instanceof CursorExpired) return err("BAD_PARAMS", "The cursor expired because the list changed. Reload from the first page.");
    if (e instanceof RequestAborted) return err("TIMEOUT", "The request ran out of time or was cancelled.");
    return err("INTERNAL", "The connector failed while handling this request.");
  }
}

/** Task #121 (HAC-72): what a write to a paused account answers (hachi-bridged says the same). */
const PAUSED_MESSAGE = APP_PAUSED_MESSAGE;

export function createRouter(o: RouterOptions) {
  const outlook = o.outlook;
  // Replace the store when a reader is replaced or removed so an old in-flight
  // page cannot repopulate it with positions from that reader.
  let mergeCursors = new MergeCursorStore();
  const mail = <T>(id: string, fn: (s: OutlookSource) => T | Promise<T>): Promise<Outcome<T>> =>
    guarded(async () => outlook ? { ok: true, data: await fn(outlook.source(id)) } : err("NOT_SUPPORTED", "Outlook is unavailable on this connector."));
  const outlookAction = <T>(id: string, ctx: RequestContext, action: (s: OutlookSource) => Promise<T>) =>
    mail(id, (s) => s.account.write(async () => {
      await s.ready(ctx);
      return action(s);
    }, ctx.signal));
  const b = o.beeper;
  const gmail = o.gmail;
  const dedupe = o.idempotency ?? createWriteDedupe();
  const allow = (urls: string[] | undefined) => {
    if (o.assets) for (const u of urls ?? []) o.assets.add(u);
  };

  /** Which sources a list asks. accountIDs / chatIDs split by namespace; `network` picks one side. */
  function select(p: { network?: string; accountIDs?: string[]; chatIDs?: string[] }): Selection {
    const gOnly = isGmailNetwork(p.network);
    const outOnly = p.network?.toLowerCase() === OUTLOOK_NETWORK.toLowerCase();
    let sel: Selection = {
      beeper: !gOnly && !outOnly,
      gmail: (!p.network || gOnly) && gmail ? gmail.sources() : [],
      outlook: (!p.network || outOnly) && outlook ? outlook.sources() : [],
    };
    if (p.accountIDs) {
      const g = new Set(p.accountIDs.map(parseGmailAccountID).filter((x): x is string => x !== null));
      const others = p.accountIDs.filter((id) => !isMailID(id));
      sel = { ...sel, beeper: sel.beeper && others.length > 0, gmail: sel.gmail.filter((s) => g.has(s.email)), beeperAccountIDs: others, outlook: sel.outlook.filter((s) => p.accountIDs!.includes(s.box.accountID)) };
    }
    if (p.chatIDs) {
      const threads = new Set<string>();
      const emails = new Set<string>();
      for (const id of p.chatIDs) {
        const g = parseGmailChatID(id);
        if (g) threads.add(id), emails.add(g.email);
      }
      const others = p.chatIDs.filter((id) => !isMailID(id));
      sel = { ...sel, beeper: sel.beeper && others.length > 0, gmail: sel.gmail.filter((s) => emails.has(s.email)), beeperChatIDs: others, gmailThreads: threads, outlook: sel.outlook.filter((s) => p.chatIDs!.some((id) => parseOutlookChatID(id)?.accountID === s.box.accountID)) };
    }
    return sel;
  }

  const beeperOnly = (sel: Selection) => sel.beeper && !sel.gmail.length && !sel.outlook.length;

  function wrapBeeper<T>(fn: () => Promise<{ items: MergeItem<T>[]; hasMore: boolean; cursorAfter: (n: number) => string | null }>): () => Promise<{ items: MergeItem<T>[]; hasMore: boolean; cursorAfter: (n: number) => string | null }> {
    return async () => {
      try {
        return await fn();
      } catch (e) {
        if (e instanceof RequestAborted) throw e;
        const f = b.internals.toFailure(e);
        if (f) throw new SourceFailure(f);
        throw e;
      }
    };
  }

  function failuresOrError<T>(m: Merged<T>, asked: number): ErrorBody | null {
    return asked > 0 && m.failed.length === asked ? m.failed[0]!.error : null;
  }

  // One entry per source.
  const withFailed = (failed: FailedSource[]) => {
    const one = failed.filter((f, i) => failed.findIndex((g) => g.source === f.source && g.accountID === f.accountID) === i);
    return one.length ? { failedSources: one.slice(0, 51) } : {};
  };

  // ---------------------------------------------------------------- lists

  /**
   * list_chats over the sources the filters pick. With `source` (the web's quick first page of a
   * slow merged list): only that source is asked, the other one never is, and the answer has no
   * cursor (the merged list is paged instead).
   */
  async function list_chats(p0: Partial<ActionParams<"list_chats">>, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"list_chats">>> {
    const { source, pageLimit, ...p1 } = p0;
    if (source !== undefined && p1.cursor !== undefined) return err("BAD_PARAMS", "source is for the first page only: page the merged list with its cursor.");
    const sel = select(p1);
    if (source === "beeper" || source === "outlook" || p1.outlookFolder) sel.gmail = [];
    if (source === "beeper" || source === "gmail") sel.outlook = [];
    if (p1.mailFolder || p1.outlookFolder || source === "gmail" || source === "outlook") sel.beeper = false;
    // Task #508 (HAC-231): a page the cloud asks for itself (pageLimit, up to MAX_WALK_PAGE_LIMIT) is that many chats, asked of
    // every source as `limit` is. Not part of any cursor's scope (as limit is not): a next page may be asked either way. An
    // Outlook account too, since task #475's reader fix (every row built again after each Graph page).
    const p = pageLimit !== undefined ? { ...p1, limit: pageLimit } : p1;
    const firstOnly = (r: Outcome<ActionResult<"list_chats">>): Outcome<ActionResult<"list_chats">> => (source && r.ok ? { ok: true, data: { ...r.data, nextCursor: null } } : r);
    if (beeperOnly(sel)) return firstOnly(await b.list_chats({ ...withoutMail(p), ...(sel.beeperAccountIDs ? { accountIDs: sel.beeperAccountIDs } : {}) }, ctx));
    // Task #508 ("outlook-unread-list.v1"): a page with pageLimit is the cloud's own (its walk of the unread list): an Outlook
    // mailbox's unread list then ends where unread_summary's count does (outlook/reader.ts list `walk`).
    return firstOnly(await mergedList(p, sel, ctx, pageLimit !== undefined));
  }

  async function mergedList(p: Partial<ActionParams<"list_chats">>, sel: Selection, ctx: RequestContext, walk = false): Promise<Outcome<ActionResult<"list_chats">>> {
    return guarded(async (): Promise<Outcome<ActionResult<"list_chats">>> => {
      const limit = p.limit ?? 25;
      const beeperParams = { ...withoutMail(p), ...(sel.beeperAccountIDs ? { accountIDs: sel.beeperAccountIDs } : {}) };
      delete beeperParams.cursor;
      const sources: MergeSource<ChatSummary>[] = [];
      if (sel.beeper)
        sources.push({
          id: "b",
          rank: 0,
          failure: { source: "beeper" },
          fetch: (cursor, n) =>
            wrapBeeper(async () => {
              const { r, mapped, scope } = await b.internals.listChatsCollect({ ...beeperParams, ...(cursor ? { cursor } : {}), limit: n }, ctx);
              return {
                items: mapped.map((x) => ({ value: x.value, time: activityMs(x.value), key: x.value.id, urls: x.urls })),
                hasMore: r.hasMore,
                cursorAfter: (k) => b.internals.finishPage(r, k, scope).nextCursor,
                ...(r.horizon !== undefined ? { horizon: r.horizon } : {}),
              };
            })(),
        });
      sel.gmail.forEach((s, i) => {
        const filter = listFilterFor(p, s.email);
        sources.push({ id: shortId(s.email), rank: 1 + i, failure: { source: "gmail", accountID: gmailAccountID(s.email) }, fetch: (cursor, n) => s.listThreads(filter, cursor, n, ctx), compact: compactGmailCursor });
      });
      // Task #508 (cloud-1): an Outlook mailbox is never given the chats' own marks (skipReadChats). Its list asks Microsoft
      // Graph for more whenever what it has kept is fewer than a page (reader.ts page), so leaving chats out there would cost
      // Graph pages a list without the marks never asks for; and its cursor's scope is all its params. It lists as before,
      // and the cloud leaves those chats out itself. Its unread list in the cloud's walk ("outlook-unread-list.v1") asks Graph
      // for nothing, and is not given them either: it stays the chats unread_summary counts.
      const { skipReadChats: _chats, ...forOutlook } = p;
      sel.outlook.forEach((s, i) => sources.push({
        id: "o" + hashKey(s.box.accountID).slice(0, 10), rank: 1 + sel.gmail.length + i, failure: { source: "outlook", accountID: s.box.accountID },
        fetch: (cursor, n) => s.list(forOutlook, cursor, n, ctx, walk),
      }));
      if (!sources.length) return { ok: true, data: { items: [], hasMore: false, nextCursor: null } };
      // Task #356: a Gmail folder, and the Inbox setting it was read with, are the list too (as before without them).
      const mail = p.outlookFolder ? ["outlook", p.outlookFolder] : p.mailFolder !== undefined || p.mailInbox !== undefined ? [p.mailFolder ?? null, p.mailInbox ?? null] : [];
      // Task #508: the list marks it was read with are the list too (each source leaves out what they read: skip-read.ts).
      const scope = `merged\u0000list_chats\u0000${JSON.stringify([p.network?.toLowerCase() ?? null, p.accountIDs ?? null, p.unreadOnly ?? null, p.pinnedOnly ?? null, p.inbox ?? null, p.type ?? null, p.query ?? null, ...mail])}${skipScope(skipRead(p.skipReadUpTo))}`;
      const m = await mergeCollect(sources, p.cursor ?? null, limit, scope, sel.outlook.length ? mergeCursors : undefined);
      if (m === "bad") return err("BAD_PARAMS", "cursor is not from this list (other filters or another action).");
      const all = failuresOrError(m, sources.length);
      if (all) return { ok: false, error: all };
      const build = (n: number) => ({ items: m.taken.slice(0, n).map((t) => t.item.value), ...m.finish(n), ...withFailed(m.failed) });
      const n = fitToFrame(m.taken.length, build);
      if (m.taken.length && n === 0) return err("TOO_LARGE", "A single chat is too large to send.");
      for (const t of m.taken.slice(0, n)) allow(t.item.urls);
      return { ok: true, data: build(n) };
    });
  }

  async function unread_summary(p: Partial<ActionParams<"unread_summary">>, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"unread_summary">>> {
    const sources = [...(gmail?.sources() ?? []), ...(outlook?.sources() ?? [])];
    if (!sources.length) return b.unread_summary(p, ctx);
    return guarded(async () => {
      const limit = p.limit ?? 50;
      const failed: FailedSource[] = [];
      const parts = await Promise.all([
        (async () => {
          try {
            const r = await b.internals.unreadCollect(ctx, p.skipReadUpTo);
            return { rank: 0, items: r.all.map((x) => ({ value: x.value, time: activityMs(x.value), key: x.value.id, urls: x.urls })), truncated: r.hasMore };
          } catch (e) {
            if (e instanceof RequestAborted) throw e;
            failed.push({ source: "beeper", error: b.internals.toFailure(e) ?? makeError("INTERNAL", "The chat service failed while listing.") });
            return null;
          }
        })(),
        ...sources.map(async (s, i) => {
          try {
            // Task #508: each without the chats the list marks already read (Gmail: not even listed, after: in its query).
            const r = await s.unread(limit, ctx, p.skipReadUpTo);
            return { rank: 1 + i, items: r.items, truncated: r.truncated };
          } catch (e) {
            if (e instanceof RequestAborted) throw e;
            failed.push({ ...("box" in s ? { source: "outlook" as const, accountID: s.box.accountID } : { source: "gmail" as const, accountID: gmailAccountID(s.email) }), error: e instanceof SourceFailure ? e.body : makeError("INTERNAL", "Email failed while listing.") });
            return null;
          }
        }),
      ]);
      const ok = parts.filter((x): x is NonNullable<typeof x> => x !== null);
      if (!ok.length) return { ok: false, error: failed[0]!.error };
      const all = ok.flatMap((x) => x.items.map((it) => ({ ...it, rank: x.rank }))).sort((a, c) => c.time - a.time || a.rank - c.rank);
      const truncatedAny = ok.some((x) => x.truncated);
      const totalUnreadMessages = all.reduce((sum, c) => sum + c.value.unreadCount, 0);
      const build = (n: number) => ({
        totalUnreadChats: all.length,
        totalUnreadMessages: Math.min(totalUnreadMessages, 1_000_000_000),
        items: all.slice(0, n).map((x) => x.value),
        truncated: n < all.length || truncatedAny,
        ...withFailed(failed),
      });
      const n = fitToFrame(Math.min(limit, all.length), build);
      for (const x of all.slice(0, n)) allow(x.urls);
      return { ok: true, data: build(n) };
    });
  }

  async function search_messages(p: ActionParams<"search_messages">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"search_messages">>> {
    const sel = select(p);
    if (beeperOnly(sel)) return b.search_messages({ ...p, ...(sel.beeperAccountIDs ? { accountIDs: sel.beeperAccountIDs } : {}), ...(sel.beeperChatIDs ? { chatIDs: sel.beeperChatIDs } : {}) }, ctx);
    return guarded(async (): Promise<Outcome<ActionResult<"search_messages">>> => {
      const limit = p.limit ?? 20;
      const chats = new Map<string, { chat: ChatSummary; urls: string[] }>();
      const beeperParams: ActionParams<"search_messages"> = { ...p, ...(sel.beeperAccountIDs ? { accountIDs: sel.beeperAccountIDs } : {}), ...(sel.beeperChatIDs ? { chatIDs: sel.beeperChatIDs } : {}) };
      delete beeperParams.cursor;
      const sources: MergeSource<MessageItem>[] = [];
      if (sel.beeper)
        sources.push({
          id: "b",
          rank: 0,
          failure: { source: "beeper" },
          fetch: (cursor, n) =>
            wrapBeeper(async () => {
              const { r, items, chatsOf, scope } = await b.internals.searchCollect({ ...beeperParams, ...(cursor ? { cursor } : {}), limit: n }, ctx);
              for (const [id, c] of chatsOf) if (c) chats.set(id, { chat: c.value, urls: c.urls });
              return { items: items.map((x) => ({ value: x.value, time: Date.parse(x.value.timestamp), key: `${x.value.chatID}\u0000${x.value.id}`, urls: x.urls })), hasMore: r.hasMore, cursorAfter: (k) => b.internals.finishPage(r, k, scope).nextCursor };
            })(),
        });
      const terms = [`(${p.query})`];
      if (p.sender === "me") terms.push("from:me");
      if (p.sender === "others") terms.push("-from:me");
      if (p.dateAfter) terms.push(`after:${Math.floor(Date.parse(p.dateAfter) / 1000)}`);
      if (p.dateBefore) terms.push(`before:${Math.ceil(Date.parse(p.dateBefore) / 1000)}`);
      const q = terms.join(" ");
      const threadKeep = sel.gmailThreads && sel.gmailThreads.size ? (m: MessageItem) => sel.gmailThreads!.has(m.chatID) : () => true;
      // Task #508 (audit inbox-3): a search in given Gmail threads reads those threads only (gmail/source.ts search).
      const threadsKept = sel.gmailThreads && sel.gmailThreads.size ? (chatID: string) => sel.gmailThreads!.has(chatID) : undefined;
      sel.gmail.forEach((s, i) =>
        sources.push({ id: shortId(s.email), rank: 1 + i, failure: { source: "gmail", accountID: gmailAccountID(s.email) }, fetch: (cursor, n) => s.search(q, threadKeep, cursor, n, ctx, chats, threadsKept) }),
      );
      sel.outlook.forEach((s, i) => sources.push({
        id: "o" + hashKey(s.box.accountID).slice(0, 10), rank: 1 + sel.gmail.length + i, failure: { source: "outlook", accountID: s.box.accountID },
        fetch: (cursor, n) => s.search(p, cursor, n, ctx, chats),
      }));
      if (!sources.length) return { ok: true, data: { items: [], chats: {}, hasMore: false, nextCursor: null } };
      const scope = `merged\u0000search_messages\u0000${JSON.stringify([p.query, p.chatIDs ?? null, p.accountIDs ?? null, p.network?.toLowerCase() ?? null, p.sender ?? null, p.dateAfter ?? null, p.dateBefore ?? null])}`;
      const m = await mergeCollect(sources, p.cursor ?? null, limit, scope, sel.outlook.length ? mergeCursors : undefined);
      if (m === "bad") return err("BAD_PARAMS", "cursor is not from this search.");
      const all = failuresOrError(m, sources.length);
      if (all) return { ok: false, error: all };
      const chatsFor = (n: number) => {
        const out: Record<string, ChatSummary> = {};
        for (const t of m.taken.slice(0, n)) {
          const c = chats.get(t.item.value.chatID);
          if (c) out[t.item.value.chatID] = { ...c.chat, preview: null };
        }
        return out;
      };
      const build = (n: number) => ({ items: m.taken.slice(0, n).map((t) => t.item.value), chats: chatsFor(n), ...m.finish(n), ...withFailed(m.failed) });
      const n = fitToFrame(m.taken.length, build);
      if (m.taken.length && n === 0) return err("TOO_LARGE", "A single message is too large to send.");
      for (const t of m.taken.slice(0, n)) {
        allow(t.item.urls);
        allow(chats.get(t.item.value.chatID)?.urls);
      }
      return { ok: true, data: build(n) };
    });
  }

  // ---------------------------------------------------------------- one Gmail chat

  /** An email's file from the upload store (read() throws NOT_FOUND when it is gone). */
  function emailFile(id: string | undefined): Outcome<OutgoingFile> | null {
    if (!id) return null;
    if (!o.uploads) return err("NOT_SUPPORTED", "This connector cannot send files.");
    return { ok: true, data: outgoing(o.uploads, id) };
  }

  function outgoing(uploads: UploadSource, id: string): OutgoingFile {
    const { fileName, mimeType, bytes } = uploads.read(id);
    const source = uploads.requestOf?.(id);
    return { fileName, mimeType, bytes, ...(source ? { source } : {}) };
  }

  /** Task #356: several files of one email (attachmentIds) from the upload store, all together at most MAX_UPLOAD_BYTES. */
  function emailFiles(ids: readonly string[] | undefined): Outcome<OutgoingFile[]> {
    if (!ids?.length) return { ok: true, data: [] };
    if (!o.uploads) return err("NOT_SUPPORTED", "This connector cannot send files.");
    const out: OutgoingFile[] = [];
    let total = 0;
    for (const id of new Set(ids)) {
      const f = outgoing(o.uploads, id);
      total += f.bytes.length;
      if (total > MAX_UPLOAD_BYTES) return err("TOO_LARGE", `These files are larger than an email may carry (${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB all together).`);
      out.push(f);
    }
    return { ok: true, data: out };
  }

  /** The Gmail account of an accountID (gmail:<address>), or an error. */
  function gmailAccount(accountID: string, write = false): { s: GmailSource; email: string } | Outcome<never> {
    const email = parseGmailAccountID(accountID);
    const s = email && gmail ? gmail.source(email) : null;
    if (!email || !s) return err("NOT_FOUND", "No such Gmail account on this computer. Use an accountID from status.accounts (gmail:<address>).");
    if (write && gmail!.paused(email)) return err("CONFLICT", PAUSED_MESSAGE);
    return { s, email };
  }

  /** The Gmail account and thread of a chatID, or an error (unknown account: NOT_FOUND). */
  function gmailChat(chatID: string, write = false): { s: GmailSource; threadId: string } | Outcome<never> {
    const g = parseGmailChatID(chatID);
    const s = g && gmail ? gmail.source(g.email) : null;
    if (!g || !s) return err("NOT_FOUND", "No such email thread on this computer (the Gmail account may have been removed).");
    if (write && gmail!.paused(g.email)) return err("CONFLICT", PAUSED_MESSAGE);
    return { s, threadId: g.threadId };
  }

  async function read_chat(p: ActionParams<"read_chat">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"read_chat">>> {
    if (isOutlookID(p.chatID)) return mail(p.chatID, async (s) => {
      const page = await s.read(p, ctx);
      for (const m of page.items) for (const a of m.attachments ?? []) if (a.url) o.assets?.add(a.url);
      return page;
    });
    if (!isMailID(p.chatID)) return b.read_chat(p, ctx);
    const g = gmailChat(p.chatID);
    if ("ok" in g) return g;
    return guarded(async () => {
      const r = await g.s.readThread(g.threadId, p.cursor, p.limit ?? READ_CHAT_DEFAULT_LIMIT, ctx);
      if (!r.ok) return r;
      const { chat, items, offsets, urls, chatURLs } = r.data;
      // items are oldest first; a smaller page keeps the newest ones.
      const build = (n: number) => {
        const kept = items.slice(items.length - n);
        // A message that could not be mapped still counts as read past (never a cursor that repeats).
        const nextOffset = offsets.from + (n === items.length ? offsets.slice : n);
        const hasMore = nextOffset < offsets.total;
        return { chat, items: kept, hasMore, nextCursor: hasMore ? g.s.readCursor(g.threadId, nextOffset) : null };
      };
      const n = fitToFrame(items.length, build);
      if (items.length && n === 0) return err("TOO_LARGE", "A single email is too large to send.");
      allow(chatURLs);
      for (const u of urls.slice(urls.length - n)) allow(u);
      return { ok: true, data: build(items.length ? n : 0) };
    });
  }

  /**
   * Task #634: a thread's reads and unreads one after the other, in the order asked: marking one unread reads it first, so a
   * read asked right after it (an agent's draft in the thread on screen, with reads told to the apps) would be done before it.
   */
  const marking = new Map<string, Promise<unknown>>();
  function mark_read(p: Partial<ActionParams<"mark_read">> & { chatID: string }, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"mark_read">>> {
    if (!isOutlookID(p.chatID) && !isMailID(p.chatID)) return b.mark_read(p, ctx);
    const go = () => markMail(p, ctx);
    const run = (marking.get(p.chatID) ?? Promise.resolve()).then(go, go);
    marking.set(p.chatID, run);
    const over = () => void (marking.get(p.chatID) === run && marking.delete(p.chatID));
    run.then(over, over);
    return run;
  }

  async function markMail(p: Partial<ActionParams<"mark_read">> & { chatID: string }, ctx: RequestContext): Promise<Outcome<ActionResult<"mark_read">>> {
    if (isOutlookID(p.chatID)) return outlookAction(p.chatID, ctx, (s) => s.actions.markRead(p, ctx.signal));
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    const read = p.read !== false;
    return guarded(async () => {
      const r = await g.s.markRead(g.threadId, read, p.messageID, ctx);
      return r.ok ? { ok: true, data: { chatID: p.chatID, read } } : r;
    });
  }

  async function archive(p: Partial<ActionParams<"archive">> & { chatID: string }, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"archive">>> {
    if (isOutlookID(p.chatID)) return outlookAction(p.chatID, ctx, (s) => s.actions.archive(p, ctx.signal));
    if (!isMailID(p.chatID)) return b.archive(p, ctx);
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    const archived = p.archived !== false;
    return guarded(async () => {
      const r = await g.s.modifyThread(g.threadId, archived ? [] : ["INBOX"], archived ? ["INBOX"] : [], ctx);
      return r.ok ? { ok: true, data: { chatID: p.chatID, archived } } : r;
    });
  }

  /** Task #356: star, trash, spam and their way back, on a Gmail thread. */
  async function email_label(p: ActionParams<"email_label">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"email_label">>> {
    if (isOutlookID(p.chatID)) return outlookAction(p.chatID, ctx, (s) => s.actions.label(p, ctx.signal));
    if (!p.chatID.startsWith("gmail:")) return err("NOT_SUPPORTED", "Only email threads have Gmail labels.");
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    return guarded(async () => {
      const r = await g.s.labelThread(g.threadId, p.op, ctx);
      return r.ok ? { ok: true, data: { chatID: p.chatID, op: p.op, mailLabels: r.data.labels } } : r;
    });
  }

  /** Task #356: unsubscribe from an email's list, from this computer (it holds the Gmail token). */
  async function email_unsubscribe(p: ActionParams<"email_unsubscribe">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"email_unsubscribe">>> {
    if (!p.chatID.startsWith("gmail:")) return err("NOT_SUPPORTED", "Only email can be unsubscribed from.");
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    return guarded(async () => {
      const r = await g.s.unsubscribe(g.threadId, p.messageID, p.via, ctx);
      return r.ok ? { ok: true, data: { chatID: p.chatID, messageID: p.messageID, via: r.data.via } } : r;
    });
  }

  async function pin_chat(p: ActionParams<"pin_chat">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"pin_chat">>> {
    if (!isMailID(p.chatID)) return b.pin_chat(p, ctx);
    return err("NOT_SUPPORTED", "Email threads cannot be pinned.");
  }

  async function draft_reply(p: ActionParams<"draft_reply">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"draft_reply">>> {
    if (isOutlookID(p.chatID)) return mail(p.chatID, async (s) => {
      const { messageID } = await s.drafts.prepare({ accountID: s.box.accountID, chatID: p.chatID }, ctx);
      await s.drafts.save({ chatID: p.chatID, replyToMessageID: messageID, text: p.text }, ctx);
      return { chatID: p.chatID, draftSet: true as const };
    });
    if (!isMailID(p.chatID)) return err("NOT_SUPPORTED", "A chat has no draft on this computer. Drafts for chats are kept in Hachi.");
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    return guarded(async () => {
      const r = await g.s.draftReply(g.threadId, p.text, ctx);
      return r.ok ? { ok: true, data: { chatID: p.chatID, draftSet: true as const } } : r;
    });
  }

  async function draft_recipient_preview(p: ActionParams<"draft_recipient_preview">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"draft_recipient_preview">>> {
    if (isOutlookID(p.chatID)) return mail(p.chatID, (s) => s.preview(p.chatID, ctx));
    if (!isMailID(p.chatID)) return b.draft_recipient_preview(p, ctx);
    const g = gmailChat(p.chatID);
    if ("ok" in g) return { ok: true, data: { recipient: null, app: null } };
    return { ok: true, data: await g.s.draftRecipientPreview(g.threadId, ctx) };
  }

  async function send_message(p: ActionParams<"send_message">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"send_message">>> {
    if (isOutlookID(p.chatID)) return mail(p.chatID, async (s) => {
      const { chatID, pendingMessageID } = await s.drafts.send("send_message", p, ctx);
      return { chatID, pendingMessageID };
    });
    if (!isMailID(p.chatID)) {
      // Task #356: an email's own (Bcc, a reply's recipients, a Gmail draft, several files): no chat app has them.
      if (p.to || p.cc || p.bcc || p.mailDraftId || p.dropFiles || p.attachmentIds) return err("NOT_SUPPORTED", "Only an email has recipients, Bcc, drafts in Gmail or several files.");
      return b.send_message(p, ctx, o.uploads);
    }
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    const run = () =>
      guarded(async (): Promise<Outcome<ActionResult<"send_message">>> => {
        const file = emailFile(p.attachmentId);
        if (file && !file.ok) return file;
        const files = emailFiles(p.attachmentIds);
        if (!files.ok) return files;
        const uploads = [...(p.attachmentId ? [p.attachmentId] : []), ...(p.attachmentIds ?? [])];
        const extra = { ...(p.to ? { to: p.to, cc: p.cc ?? [] } : p.cc ? { cc: p.cc } : {}), ...(p.bcc?.length ? { bcc: p.bcc } : {}), ...(files.data.length ? { files: files.data } : {}) };
        // Task #356: a Gmail draft goes as that very draft, with all this send says. Gone from Gmail: never sent anew here
        // without the owner's say (sendDraftAs: NOT_FOUND). An agent's mirrored draft goes after the mirror's saves, and
        // they stop (DraftMirror.sendAs).
        const draftId = p.mailDraftId;
        const viaDraft = draftId
          ? (copy?: CopySave) => g.s.sendDraftAs({ threadId: g.threadId, draftId, ...(p.replyToMessageID ? { replyTo: p.replyToMessageID } : {}), all: p.replyAll !== false, ...(p.to ? { to: p.to, cc: p.cc ?? [] } : p.cc ? { cc: p.cc } : {}), ...(p.bcc ? { bcc: p.bcc } : {}), text: p.text ?? "", ...(p.dropFiles ? { drop: p.dropFiles } : {}), ...(p.draftVersion ? { version: p.draftVersion } : {}), files: [...(file ? [file.data] : []), ...files.data] }, ctx, p.draftUnsettled === true, copy)
          : null;
        const r = draftId && viaDraft ? await (o.mirrors ? o.mirrors.sending(draftId, viaDraft) : viaDraft()) : await g.s.sendReply(g.threadId, p.text ?? "", p.replyToMessageID, ctx, file?.data, p.replyAll !== false, extra);
        if (!r.ok) return uploads.length ? fileRefused(r, "Gmail") : r;
        if (uploads.length) o.uploads?.delete(uploads);
        return { ok: true, data: { chatID: p.chatID, pendingMessageID: r.data.id } };
      });
    if (!p.idempotencyKey) return run();
    const key = `send_message\u0000${p.chatID}\u0000${p.idempotencyKey}`;
    // Task #356: the new params count only when given (keys journaled before them stay valid).
    const more = [...(p.to ? [["to", p.to, p.cc ?? []]] : p.cc ? [["cc", p.cc]] : []), ...(p.bcc ? [["bcc", p.bcc]] : []), ...(p.attachmentIds ? [["files", p.attachmentIds]] : []), ...(p.mailDraftId ? [["draft", p.mailDraftId, p.dropFiles ?? []]] : [])];
    return (dedupe.run(key, run, { fingerprint: sendFingerprint([p.text, p.replyToMessageID ?? null, ...(p.replyAll === false ? ["sender-only"] : []), ...more], p.attachmentId) }) as Promise<Outcome<ActionResult<"send_message">>>)
      .then((r) => (r.ok && (r.data as { chatID?: string }).chatID === undefined ? { ok: true as const, data: { ...r.data, chatID: p.chatID } } : r))
      .catch(() => err("INTERNAL", "The connector could not record this write, so it was not sent."));
  }

  async function react(p: ActionParams<"react">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"react">>> {
    if (!isMailID(p.chatID)) return b.react(p, ctx);
    return err("NOT_SUPPORTED", "Email has no reactions. Reply instead.");
  }

  async function edit_message(p: ActionParams<"edit_message">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"edit_message">>> {
    if (!isMailID(p.chatID)) return b.edit_message(p, ctx);
    return err("NOT_SUPPORTED", "A sent email cannot be edited.");
  }

  async function unsend_message(p: Parameters<typeof b.unsend_message>[0], ctx: RequestContext = {}): Promise<Outcome<ActionResult<"unsend_message">>> {
    if (!isMailID(p.chatID)) return b.unsend_message(p, ctx);
    return err("NOT_SUPPORTED", "A sent email cannot be taken back.");
  }

  async function start_chat(p: ActionParams<"start_chat">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"start_chat">>> {
    if (!isMailID(p.accountID)) return b.start_chat(p, ctx);
    return err("NOT_SUPPORTED", "Write a new email with compose_email.");
  }

  async function resolve_media(p: ActionParams<"resolve_media">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"resolve_media">>> {
    if (!isMailID(p.chatID)) return b.resolve_media(p, ctx);
    return err("NOT_SUPPORTED", "Email has no shared posts to fetch.");
  }

  async function reel_stream(p: ActionParams<"reel_stream">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"reel_stream">>> {
    if (!isMailID(p.chatID)) return b.reel_stream(p, ctx);
    return err("NOT_SUPPORTED", "Email has no reels.");
  }

  /** Task #181: forward one email of a thread as a new email (its files go along). */
  async function forward_email(p: ActionParams<"forward_email">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"forward_email">>> {
    if (isOutlookID(p.chatID)) return mail(p.chatID, (s) => s.drafts.send("forward_email", p, ctx));
    if (p.mailDraftId) return err("NOT_SUPPORTED", "This draft is not an Outlook forward.");
    const g = gmailChat(p.chatID, true);
    if ("ok" in g) return g;
    const email = parseGmailChatID(p.chatID)!.email;
    const accountID = `gmail:${email}`;
    const run = () =>
      guarded(async (): Promise<Outcome<ActionResult<"forward_email">>> => {
        const file = emailFile(p.attachmentId);
        if (file && !file.ok) return file;
        const files = emailFiles(p.attachmentIds);
        if (!files.ok) return files;
        const r = await g.s.forward(g.threadId, p.messageID, p, ctx, file?.data, files.data);
        if (!r.ok) return file || files.data.length ? fileRefused(r, "Gmail") : r;
        if (p.attachmentId) o.uploads?.delete([p.attachmentId]);
        if (p.attachmentIds) o.uploads?.delete(p.attachmentIds);
        return { ok: true, data: { accountID, chatID: gmailChatID(email, r.data.threadId), pendingMessageID: r.data.id } };
      });
    if (!p.idempotencyKey) return run();
    const key = `forward_email\u0000${p.chatID}\u0000${p.idempotencyKey}`;
    const more = [...(p.bcc ? [["bcc", p.bcc]] : []), ...(p.attachmentIds ? [["files", p.attachmentIds]] : [])];
    return (dedupe.run(key, run, { fingerprint: sendFingerprint([p.messageID, p.to, p.cc ?? [], p.text, ...more], p.attachmentId) }) as Promise<Outcome<ActionResult<"forward_email">>>)
      .then((r) => {
        // Replayed from the on-disk journal (ids only): a new thread's id is its first message's id.
        if (!r.ok || (r.data as { chatID?: string }).chatID !== undefined) return r;
        const id = (r.data as { pendingMessageID: string }).pendingMessageID;
        return { ok: true as const, data: { accountID, chatID: gmailChatID(email, id), pendingMessageID: id } };
      })
      .catch(() => err("INTERNAL", "The connector could not record this write, so it was not sent."));
  }

  async function compose_email(p: ActionParams<"compose_email">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"compose_email">>> {
    if (isOutlookID(p.accountID)) return mail(p.accountID, (s) => s.drafts.send("compose_email", p, ctx));
    const email = parseGmailAccountID(p.accountID);
    const s = email && gmail ? gmail.source(email) : null;
    if (!email || !s) return err("NOT_FOUND", "No such Gmail account on this computer. Use an accountID from status.accounts (gmail:<address>).");
    if (gmail!.paused(email)) return err("CONFLICT", PAUSED_MESSAGE);
    const run = () =>
      guarded(async (): Promise<Outcome<ActionResult<"compose_email">>> => {
        const file = emailFile(p.attachmentId);
        if (file && !file.ok) return file;
        const files = emailFiles(p.attachmentIds);
        if (!files.ok) return files;
        const uploads = [...(p.attachmentId ? [p.attachmentId] : []), ...(p.attachmentIds ?? [])];
        // Task #356: a Gmail draft goes as that very draft, with all this send says; gone from Gmail, NOT_FOUND
        // (sendDraftAs): never a new email without the owner's say, nor without the draft's own files.
        const r = p.mailDraftId ? await s.sendDraftAs({ draftId: p.mailDraftId, to: p.to, cc: p.cc ?? [], bcc: p.bcc ?? [], subject: p.subject, text: p.text ?? "", ...(p.dropFiles ? { drop: p.dropFiles } : {}), ...(p.draftVersion ? { version: p.draftVersion } : {}), files: [...(file ? [file.data] : []), ...files.data] }, ctx, p.draftUnsettled === true) : await s.compose(p, ctx, file?.data, files.data);
        if (!r.ok) return uploads.length ? fileRefused(r, "Gmail") : r;
        if (uploads.length) o.uploads?.delete(uploads);
        return { ok: true, data: { accountID: p.accountID, chatID: gmailChatID(email, r.data.threadId), pendingMessageID: r.data.id } };
      });
    if (!p.idempotencyKey) return run();
    const key = `compose_email\u0000${p.accountID}\u0000${p.idempotencyKey}`;
    const more = [...(p.bcc ? [["bcc", p.bcc]] : []), ...(p.attachmentIds ? [["files", p.attachmentIds]] : []), ...(p.mailDraftId ? [["draft", p.mailDraftId, p.dropFiles ?? []]] : [])];
    return (dedupe.run(key, run, { fingerprint: sendFingerprint([p.to, p.cc ?? [], p.subject, p.text, ...more], p.attachmentId) }) as Promise<Outcome<ActionResult<"compose_email">>>)
      .then((r) => {
        // Replayed from the on-disk journal (ids only): a new thread's id is its first message's id.
        if (!r.ok || (r.data as { chatID?: string }).chatID !== undefined) return r;
        const id = (r.data as { pendingMessageID: string }).pendingMessageID;
        return { ok: true as const, data: { accountID: p.accountID, chatID: gmailChatID(email, id), pendingMessageID: id } };
      })
      .catch(() => err("INTERNAL", "The connector could not record this write, so it was not sent."));
  }

  /**
   * Task #356: a Gmail draft saved from the composer: a reply in a thread (chatID) or a new email (accountID). Its new files
   * (attachmentIds) are the draft's from now on: their uploads are used up.
   */
  async function email_draft_save(p: ActionParams<"email_draft_save">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"email_draft_save">>> {
    if (isOutlookID(p.accountID ?? p.chatID!)) return mail(p.accountID ?? p.chatID!, (s) => s.drafts.save(p, ctx));
    const where = p.chatID ? gmailChat(p.chatID, true) : gmailAccount(p.accountID!, true);
    if ("ok" in where) return where;
    const threadId = "threadId" in where ? where.threadId : undefined;
    return guarded(async (): Promise<Outcome<ActionResult<"email_draft_save">>> => {
      const files = emailFiles(p.attachmentIds);
      if (!files.ok) return files;
      const c: DraftContent = {
        ...(threadId ? { threadId } : {}),
        ...(p.draftId ? { draftId: p.draftId } : {}),
        ...(p.replyToMessageID ? { replyTo: p.replyToMessageID } : {}),
        all: p.replyAll !== false,
        ...(p.to ? { to: p.to } : {}),
        ...(p.cc ? { cc: p.cc } : {}),
        ...(p.bcc ? { bcc: p.bcc } : {}),
        ...(p.subject !== undefined ? { subject: p.subject } : {}),
        text: p.text ?? "",
        ...(p.dropFiles ? { drop: p.dropFiles } : {}),
        ...(p.draftVersion ? { version: p.draftVersion } : {}),
        files: files.data,
      };
      const r = await where.s.saveDraft(c, ctx, p.draftUnsettled === true);
      if (!r.ok) return files.data.length ? fileRefused(r, "Gmail") : r;
      if (p.attachmentIds) o.uploads?.delete(p.attachmentIds);
      return { ok: true, data: draftAnswer(r.data, p.withVersion) };
    });
  }

  /** Task #633: a page of before gets the draft without what it does not know (withVersion). */
  function draftAnswer(view: MailDraftView, withVersion: true | undefined): MailDraftView {
    if (withVersion) return view;
    const { version: _version, moreFiles: _more, ...rest } = view;
    return { ...rest, files: view.files.map(({ source: _source, ...f }) => f) };
  }

  /** Task #356: a Gmail draft as the composer resumes it, by id or a thread's newest. */
  async function email_draft_get(p: ActionParams<"email_draft_get">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"email_draft_get">>> {
    if (isOutlookID(p.accountID ?? p.chatID!)) return mail(p.accountID ?? p.chatID!, (s) => s.drafts.get(p, ctx));
    const where = p.chatID ? gmailChat(p.chatID) : gmailAccount(p.accountID!);
    if ("ok" in where) return where;
    return guarded(async (): Promise<Outcome<ActionResult<"email_draft_get">>> => {
      let draftId = p.draftId;
      if (!draftId) {
        const d = await where.s.draftOfThread((where as { threadId: string }).threadId, ctx, o.mirrors ? (id) => o.mirrors!.isMirror(id) : undefined);
        if (!d.ok) return d;
        draftId = d.data;
      }
      const r = await where.s.getDraft(draftId, ctx);
      return r.ok ? { ok: true, data: draftAnswer(r.data, p.withVersion) } : r;
    });
  }

  /** Task #356: a Gmail draft the owner discarded. */
  async function email_draft_delete(p: ActionParams<"email_draft_delete">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"email_draft_delete">>> {
    if (isOutlookID(p.accountID)) return mail(p.accountID, (s) => s.drafts.delete(p, ctx));
    const a = gmailAccount(p.accountID, true);
    if ("ok" in a) return a;
    return guarded(async (): Promise<Outcome<ActionResult<"email_draft_delete">>> => {
      const r = await a.s.deleteDraft(p.draftId, ctx, p.draftVersion);
      return r.ok ? { ok: true, data: { accountID: p.accountID, draftId: p.draftId, deleted: r.data } } : r;
    });
  }

  /** Task #507: an email account's signature as text, for the page to show before a send. Gmail's own; Outlook has none to read. */
  async function mail_signature(p: ActionParams<"mail_signature">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"mail_signature">>> {
    if (isOutlookID(p.accountID)) return outlook?.has(p.accountID) ? { ok: true, data: { accountID: p.accountID, text: "" } } : err("NOT_FOUND", "No such Outlook mailbox.");
    const a = gmailAccount(p.accountID);
    if ("ok" in a) return a;
    return guarded(async (): Promise<Outcome<ActionResult<"mail_signature">>> => ({ ok: true, data: { accountID: p.accountID, text: truncateText(sanitizeText(await a.s.signatureWords(ctx)), MAX_MAIL_SIGNATURE_TEXT).text } }));
  }

  /** Task #356: recipient suggestions from every Gmail account here (or one), the best first. */
  async function mail_recipients(p: ActionParams<"mail_recipients">, _ctx: RequestContext = {}): Promise<Outcome<ActionResult<"mail_recipients">>> {
    const limit = p.limit ?? 8;
    let sources: (GmailSource | OutlookSource)[] = [...(gmail?.sources() ?? []), ...(outlook?.sources() ?? [])];
    if (p.accountID && isOutlookID(p.accountID)) {
      if (!outlook?.has(p.accountID)) return err("NOT_FOUND", "No such Outlook mailbox.");
      sources = [outlook.source(p.accountID)];
    } else if (p.accountID) {
      const a = gmailAccount(p.accountID);
      if ("ok" in a) return a;
      sources = [a.s];
    }
    const best = new Map<string, ReturnType<GmailSource["recipients"]>[number]>();
    for (const s of sources) for (const r of s.recipients(p.query, limit)) {
      const had = best.get(r.address);
      if (!had || had.score < r.score) best.set(r.address, had?.name && !r.name ? { ...r, name: had.name } : r);
    }
    const items = [...best.values()].sort((a, b) => b.score - a.score || a.address.localeCompare(b.address)).slice(0, limit).map(({ score: _s, ...r }) => r);
    return { ok: true, data: { items } };
  }

  const outlook_connect = (p: ActionParams<"outlook_connect">, ctx: RequestContext = {}) => guarded(async () => {
    if (!outlook) return err("NOT_SUPPORTED", "Outlook needs protected storage.");
    const previous = outlook.statusAccounts();
    const data = await outlook.connect(p, ctx);
    if (previous.some((a) => a.accountID === data.accountID)) mergeCursors = new MergeCursorStore();
    return { ok: true, data };
  });

  const outlook_prepare = (p: ActionParams<"outlook_prepare">, ctx: RequestContext = {}) =>
    mail(p.accountID, (s) => s.drafts.prepare(p, ctx));
  const outlook_folders = (p: ActionParams<"outlook_folders">, ctx: RequestContext = {}) =>
    mail(p.accountID, async (s) => { await s.ready(ctx); return s.sync.folders(); });
  const outlook_move = (p: ActionParams<"outlook_move">, ctx: RequestContext = {}) =>
    outlookAction(p.chatID, ctx, (s) => s.actions.move(p, ctx.signal));

  async function gmail_connect(p: ActionParams<"gmail_connect">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"gmail_connect">>> {
    if (!gmail) return err("NOT_ALLOWED", "This connector cannot run Gmail accounts.");
    return guarded(() => gmail.connect(p.email, p.refreshToken, ctx));
  }

  async function remove_account(p: ActionParams<"remove_account">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"remove_account">>> {
    if (isOutlookID(p.accountID)) return mail(p.accountID, () => {
      const data = outlook!.remove(p.accountID, ctx.opId);
      mergeCursors = new MergeCursorStore();
      return data;
    });
    const email = parseGmailAccountID(p.accountID);
    if (!email) return b.remove_account(p, ctx);
    if (!gmail) return err("NOT_FOUND", "No such Gmail account on this computer.");
    return guarded(async () => {
      const r = await gmail.remove(email);
      return r.ok ? { ok: true, data: { accountID: p.accountID, removed: true as const, scope: "all-devices" as const, affectedAccountIDs: [p.accountID] } } : r;
    });
  }

  async function set_account_paused(p: ActionParams<"set_account_paused">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"set_account_paused">>> {
    if (isOutlookID(p.accountID)) return mail(p.accountID, () => {
      const data = outlook!.pause(p.accountID, p.paused);
      mergeCursors = new MergeCursorStore();
      return data;
    });
    const email = parseGmailAccountID(p.accountID);
    if (!email) return b.set_account_paused(p, ctx);
    if (!gmail?.setPaused(email, p.paused)) return err("NOT_FOUND", "No such Gmail account on this computer.");
    return { ok: true, data: { accountID: p.accountID, paused: p.paused } };
  }

  async function status(p: Partial<ActionParams<"status">> = {}, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"status">>> {
    const r = await b.status(p, ctx);
    const extra = [...(gmail?.statusAccounts() ?? []), ...(outlook?.statusAccounts() ?? [])];
    if (!extra.length) return r;
    if (!r.ok) return { ok: true, data: { online: true, connectorVersion: null, lastSeenAt: new Date().toISOString(), beeper: { reachable: false, version: null }, accounts: extra, networks: [...new Set(extra.map((a) => a.network))] } };
    const networks = [...new Set([...(r.data.networks ?? []), ...extra.map((a) => a.network)])].map((n) => sanitizeLine(n, 64)).sort();
    return { ok: true, data: { ...r.data, accounts: [...r.data.accounts.slice(0, 50 - extra.length), ...extra], networks: networks.slice(0, 50) } };
  }

  return { status, list_chats, unread_summary, read_chat, search_messages, draft_reply, draft_recipient_preview, send_message, react, edit_message, unsend_message, start_chat, resolve_media, reel_stream, mark_read, archive, pin_chat, email_label, email_unsubscribe, email_draft_save, email_draft_get, email_draft_delete, mail_recipients, mail_signature, remove_account, set_account_paused, compose_email, forward_email, gmail_connect, outlook_connect, outlook_prepare, outlook_move, outlook_folders };
}

export type Router = ReturnType<typeof createRouter>;
