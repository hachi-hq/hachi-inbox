// Catalogue actions implemented against the Beeper Client API. Callers pass params already checked
// with parseActionParams; every result is built from mapped data and shrunk to fit one frame.
import {
  BEEPER_MESSAGES_PAGE,
  MAX_PAGE_LIMIT,
  READ_CHAT_DEFAULT_LIMIT,
  isBeeperOwnAccount,
  makeError,
  parseActionResult,
  sanitizeLine,
  type Account,
  type ActionParams,
  type ActionResult,
  type ChatSummary,
  type ErrorBody,
  type ErrorCode,
  type ListReadMark,
  type MessageItem,
  type UploadInfo,
} from "@j-inbox/protocol";
import type { BeeperCall, BeeperClient, CallOptions } from "./beeper-client.ts";
import { skipChats, skipRead, skipScope, type SkipChats, type SkipRead } from "./skip-read.ts";
import { UploadError } from "./uploads.ts";
import { avatarsIn, chatPeople, mapAccount, mapChat, mapDraftChatRecipient, mapMessage, namesIn, selfAddressesIn, selfAvatarIn, selfIDsIn, type MapOptions } from "./beeper-map.ts";
import { createPreviewFiller } from "./preview-fill.ts";
import { activityMs } from "./gmail/map.ts";
import type { AssetAllowlist } from "./assets.ts";
import { IdempotencyCache, hashKey, type IdempotencyJournal } from "./idempotency.ts";
import { CursorExpired, CursorTooLong, RequestAborted, collect, decodePagerCursor, finishPage, fitToFrame, type BeeperPage, type PagerCursor } from "./pager.ts";

export type Outcome<T> = { ok: true; data: T; error?: undefined } | { ok: false; error: ErrorBody; data?: undefined };

class BeeperFailure extends Error {
  constructor(readonly body: ErrorBody) {
    super(body.code);
  }
}

const err = (code: ErrorCode, message: string): Outcome<never> => ({ ok: false, error: makeError(code, message) });
const must = (r: BeeperCall) => {
  if (!r.ok) throw new BeeperFailure(r.error);
  return r.body;
};
const isObj = (v: unknown): v is Record<string, any> => typeof v === "object" && v !== null && !Array.isArray(v);

/** Beeper sortKeys are numeric strings of any length: compare by length, then lexically. */
const sortKeyDesc = (a: any, b: any) => {
  const x = String(a?.sortKey ?? "");
  const y = String(b?.sortKey ?? "");
  return y.length - x.length || (y < x ? -1 : y > x ? 1 : 0);
};

function beeperPage(body: unknown): BeeperPage<any> {
  if (!isObj(body) || !Array.isArray(body.items)) throw new BeeperFailure(makeError("CHAT_SERVICE_DOWN", "The chat service sent an unexpected page."));
  return { items: body.items.filter(isObj), hasMore: body.hasMore === true, oldestCursor: typeof body.oldestCursor === "string" && body.oldestCursor ? body.oldestCursor : null };
}

/**
 * A Beeper chat a list may return: one that maps, and (task #508) that the list marks given (skipReadUpTo) do not leave out,
 * nor its own mark (skipReadChats, cloud-1). Read as the chat service gave it: a preview only the connector knows to be the
 * owner's (their other ids, a preview filled from history) is not taken for theirs here, so such a chat is listed and the cloud
 * leaves it out, as before.
 */
function listable(raw: unknown, skip: SkipRead | null, chats: SkipChats | null = null): boolean {
  const c = mapChat(raw);
  return c !== null && !skip?.skips(c) && !chats?.skips(c);
}

function cursorParam(raw: string | undefined, scope: string): PagerCursor | null | "bad" {
  if (raw === undefined) return null;
  return decodePagerCursor(raw, scope) ?? "bad";
}

async function guard<T>(fn: () => Promise<Outcome<T>>): Promise<Outcome<T>> {
  try {
    return await fn();
  } catch (e) {
    if (e instanceof BeeperFailure) return { ok: false, error: e.body };
    if (e instanceof UploadError) return { ok: false, error: e.body };
    if (e instanceof CursorTooLong) return err("TOO_LARGE", "The chat service's page cursor is too long to continue paging. Start again without a cursor or use a narrower filter.");
    if (e instanceof CursorExpired) return err("BAD_PARAMS", "The cursor expired because the list changed. Reload from the first page.");
    if (e instanceof RequestAborted) return err("TIMEOUT", "The request ran out of time or was cancelled.");
    return err("INTERNAL", "The connector failed while handling this request.");
  }
}

/**
 * Results that prove nothing reached Beeper or Gmail are not remembered, so the same key may run again.
 * A write only answers TIMEOUT when it was never dispatched (deadline passed first); a write that
 * was in flight when time ran out is UNKNOWN_OUTCOME. UPSTREAM_DOWN (task #374): Gmail was not reached,
 * or no token for it was had, before the email went (gmail/client.ts: one Gmail took and then failed is
 * UNKNOWN_OUTCOME); remembered, the page's Retry, and its tries by itself, got it back for an hour.
 * REAUTH_REQUIRED: Google refused J-Inbox's access before anything went (a 401, or no access token); remembered, the owner's
 * Retry after reconnecting Gmail got the old refusal back for an hour.
 */
const NOT_DONE = new Set<ErrorCode>(["CHAT_SERVICE_DOWN", "CHAT_SERVICE_UNAUTHORIZED", "RATE_LIMITED", "TIMEOUT", "UPSTREAM_DOWN", "REAUTH_REQUIRED"]);
/**
 * Refusals that prove nothing went and that the owner can mend, under a code that is otherwise remembered (hachi-bridged's
 * 409 for a chat whose account is not connected or is paused: CONFLICT, or NOT_SUPPORTED with a file). Not remembered, so
 * the owner's Retry with the same key runs again once the account is linked again. Only marked here, never on the wire.
 */
const UNSENT = new WeakSet<object>();
const unsent = <T extends object>(r: T): T => (UNSENT.add(r), r);

/**
 * Per-request context: one cancel/deadline signal shared by every Beeper call of the request, and
 * ("sync.v1") the page's opId for it (reqFrame.opId): the changes the request causes in inbox.db carry it.
 */
export type RequestContext = { signal?: AbortSignal; deadline?: number; opId?: string; requestID?: string; outlookVersion?: string };

/**
 * Context for one `req`: aborted on the cloud's `cancel` (pass its signal) and `marginMs` before
 * `timeoutMs` (use welcome.requestTimeoutMs), so the connector stops before the cloud gives up.
 */
export function requestContext(o: { timeoutMs: number; marginMs?: number; cancel?: AbortSignal; now?: () => number }): { signal: AbortSignal; deadline: number } {
  const margin = o.marginMs ?? Math.min(1000, Math.floor(o.timeoutMs / 10));
  const budget = Math.max(0, o.timeoutMs - margin);
  const timer = AbortSignal.timeout(Math.max(1, budget));
  return { signal: o.cancel ? AbortSignal.any([o.cancel, timer]) : timer, deadline: (o.now ?? Date.now)() + budget };
}

const isErrorBody = (v: unknown): v is ErrorBody => isObj(v) && typeof v.code === "string" && typeof v.message === "string";

/**
 * The write-dedupe cache the connector uses. Pass a FileIdempotencyJournal (under the user's
 * Application Support directory) in the service so keys survive restarts: a write in flight when
 * the process died then answers UNKNOWN_OUTCOME instead of being sent again.
 */
export function createWriteDedupe(o: { journal?: IdempotencyJournal; now?: () => number } = {}): IdempotencyCache<Outcome<unknown>> {
  return new IdempotencyCache<Outcome<unknown>>({
    now: o.now,
    journal: o.journal,
    remember: (r) => r.ok || !(NOT_DONE.has(r.error.code) || UNSENT.has(r)),
    conflict: () => err("CONFLICT", "This idempotencyKey was already used with different parameters. Use a new key for a different message."),
    interrupted: () => err("UNKNOWN_OUTCOME", "The connector restarted while this write was running. It may or may not have happened; check before trying again."),
    // Only ids and error codes go to disk; send/react results carry no message text, and the chat
    // id (often a phone number) and account id (an email address) are left out too: the caller
    // restores them from the request (withChatID, sources.ts compose_email).
    encode: (r) => (r.ok ? { ok: true, data: isObj(r.data) ? Object.fromEntries(Object.entries(r.data).filter(([k]) => k !== "chatID" && k !== "accountID")) : r.data } : { ok: false, error: r.error }),
    decode: (v) => (isObj(v) && v.ok === true && isObj(v.data) ? { ok: true, data: v.data } : isObj(v) && v.ok === false && isErrorBody(v.error) ? { ok: false, error: makeError(v.error.code as ErrorCode, v.error.message) } : undefined),
  });
}

/** A result replayed from the journal has no chatID (never written to disk): put the request's back. */
function withChatID<T>(chatID: string, r: Outcome<T>): Outcome<T> {
  return r.ok && isObj(r.data) && r.data.chatID === undefined ? { ok: true, data: { chatID, ...r.data } as T } : r;
}

/** Digest of the parameters a key stands for; a different digest under the same key is CONFLICT. */
const fingerprint = (parts: unknown[]) => hashKey(JSON.stringify(parts));

/**
 * The chat networks the owner can use: for each account the network its chats show (accounts say
 * "X", chats say "Twitter/X"), plus chat networks with no account at all (iMessage), plus the
 * remaining accounts' own networks. Sorted, unique, no "Unknown". Also the `hello.networks` list.
 * Beeper's own account (its Matrix login) is not a chat network the owner picks: chats of the
 * accounts in `own` (by id, never by a network's name) name no network here, though they stay in All chats.
 */
export function connectedNetworks(accounts: Account[], rawChats: unknown[], own: ReadonlySet<string> = new Set()): string[] {
  const byAccount = new Map<string, string>();
  for (const c of rawChats) {
    if (!isObj(c) || typeof c.accountID !== "string" || typeof c.network !== "string" || own.has(c.accountID)) continue;
    const n = sanitizeLine(c.network, 64);
    if (n && !byAccount.has(c.accountID)) byAccount.set(c.accountID, n);
  }
  const out = new Set<string>(byAccount.values());
  for (const a of accounts) if (!byAccount.has(a.accountID)) out.add(a.network);
  out.delete("Unknown");
  return [...out].sort().slice(0, 50);
}

/** Finished uploads by id (uploads.ts UploadStore): the file a send's attachmentId names. read() throws UploadError (NOT_FOUND) when it is gone. */
export type UploadSource = { read(id: string): UploadInfo & { bytes: Uint8Array }; delete(ids: readonly string[]): number };

/**
 * Beeper refused a send with a file (or the file itself): say so with Beeper's own reason. A 400 or
 * 422 means the chat's network does not take it (NOT_SUPPORTED); nothing was sent either way.
 */
export function fileRefused(r: { error: ErrorBody; detail?: string }, where = "The chat service"): Outcome<never> {
  const why = r.detail ? `: ${r.detail}` : "";
  if (r.error.code === "BAD_PARAMS" || r.error.code === "CONFLICT") return err("NOT_SUPPORTED", `${where} refused the file${why}. This chat's network may not take files like this one.`);
  if (r.error.code === "TOO_LARGE") return err("TOO_LARGE", `${where} refused the file as too large${why}.`);
  return { ok: false, error: r.error };
}

/** The idempotency digest of a send: unchanged for sends without a file (keys journaled before files existed stay valid). */
export function sendFingerprint(parts: unknown[], attachmentId: string | undefined): string {
  return fingerprint(attachmentId ? [...parts, attachmentId] : parts);
}

export type ActionsOptions = {
  /** Reported by status. */
  connectorVersion?: string;
  idempotency?: IdempotencyCache<Outcome<unknown>>;
  /** Limits for connector-side scans (defaults LIST_SCAN_MAX_PAGES / LIST_SCAN_BUDGET_MS). */
  scan?: { maxPages?: number; budgetMs?: number };
  /** get_media allowlist: every asset URL in a returned result is added here. */
  assets?: AssetAllowlist;
  /** The upload store: files send_message sends (attachmentId), gone once sent. */
  uploads?: UploadSource;
  /** How long to watch a chat after mark unread for Beeper archiving it on its own (keepInInbox; default 1.5 s, every 250 ms). */
  unreadWatch?: { windowMs?: number; everyMs?: number };
  /** The clock of how often a big group's whole participant list is read (tests). */
  now?: () => number;
  /**
   * The chats come from hachi-bridged, not Beeper: list_chats pinnedOnly is asked of it as its own filter (pinnedOnly on
   * GET /v1/chats and /v1/chats/search), so the owner's pins come whole and paged by it, however far below the newest chats
   * they are, instead of a scan of every chat for them that gives up after LIST_SCAN_MAX_PAGES pages.
   */
  bridged?: boolean;
  /** Task #508 (HAC-231): a list's bare preview found out after it went (preview-fill.ts late): agent-copy.ts keeps no copy of it. */
  listsChanged?: () => void;
};

/** A big group's whole participant list is read at most this often per chat (read_chat, wholeList). */
export const FULL_PARTICIPANTS_EVERY_MS = 10 * 60_000;
/** How long read_chat waits for that list; one that comes later is still learned, for the next read. */
export const FULL_PARTICIPANTS_WAIT_MS = 2_000;

/** Beeper's own archive after a mark unread comes within about 0.5 s (measured 2026-10-31): watch this long. */
export const UNREAD_WATCH_MS = 1_500;
const UNREAD_WATCH_EVERY_MS = 250;
/** An unarchive this soon after the connector marked the chat unread is watched too (the snooze's return: unread, then unarchive). */
const RECENT_UNREAD_MS = 5_000;
/** A reel's link as hachi-bridged gives it: https on Instagram's or Facebook's CDN, else null. */
export function cdnLink(raw: string): string | null {
  if (raw.length > 4096) return null;
  try {
    const u = new URL(raw);
    const host = u.hostname.toLowerCase();
    return u.protocol === "https:" && !u.username && !u.password && (host.endsWith(".cdninstagram.com") || host.endsWith(".fbcdn.net")) ? u.href : null;
  } catch {
    return null;
  }
}

/** hachi-bridged's resolve-media gives up after a minute; the request's own deadline (MEDIA_TIMEOUT_MS) ends it first. */
const RESOLVE_MEDIA_TIMEOUT_MS = 55_000;

const pause = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms);
    signal?.addEventListener("abort", () => (clearTimeout(t), resolve()), { once: true });
  });

/** A mapped value plus the asset URLs it carries, so only URLs that are actually returned get allowed. */
type WithAssets<T> = { value: T; urls: string[] };
function tracked<T>(map: (raw: unknown, o: MapOptions & { onAsset: (u: string) => void }) => T | null, raw: unknown, extra: MapOptions = {}): WithAssets<T> | null {
  const urls: string[] = [];
  const value = map(raw, { ...extra, onAsset: (u) => urls.push(u) });
  return value === null ? null : { value, urls };
}

/** Task #508 (HAC-231): the most chats hachi-bridged's GET /v1/chats gives a call (bridged/internal/api/chats.go, chatPage). */
const BRIDGED_CHATS_PER_CALL = 200;
/** The most messages hachi-bridged's /v1/chats/{id}/messages answers in one call (its `limit`, 1 to 100; 20 without one). */
const BRIDGED_MESSAGES_PER_CALL = 100;
/**
 * Task #508 (HAC-231, review): how long a page bigger than a caller's goes on reading the chat app's pages past a caller's most
 * (collect's enough). Review of audit inbox-1: and how long a page with the chats' own marks (skipReadChats) goes on past where
 * it would have stopped without them, here and in Gmail's lists (gmail/source.ts listThreads).
 */
export const WALK_PAGE_MORE_MS = 1_000;

export function createActions(client: BeeperClient, opts: ActionsOptions = {}) {
  const dedupe = opts.idempotency ?? createWriteDedupe();
  const scan = opts.scan ?? {};
  // The owner's user IDs, numbers and emails seen so far (bounded): mark the owner's reactions and messages, in
  // every chat (iMessage signs the owner's messages from another of the owner's numbers as someone else's).
  const selfIDs = new Set<string>();
  const selfAddresses = new Set<string>();
  // Names and pictures seen for user IDs (bounded, newest kept): Beeper lists only 20 of a big group's people with the
  // chat list (100 with the chat), so a sender may be named or pictured only in another chat or a message read before.
  const names = new Map<string, string>();
  const avatars = new Map<string, string>();
  // The owner's own picture per account (newest seen kept): beside the owner's messages in a chat whose list leaves the owner out.
  const selfAvatars = new Map<string, string>();
  const keep = (m: Map<string, string>, k: string, v: string, max = 4096) => {
    m.delete(k);
    m.set(k, v);
    if (m.size > max) m.delete(m.keys().next().value!);
  };
  const learn = (raw: unknown) => {
    for (const a of selfAddressesIn(raw)) if (selfAddresses.size < 64 || selfAddresses.has(a)) selfAddresses.add(a);
    for (const id of selfIDsIn(raw, selfAddresses)) if (selfIDs.size < 64 || selfIDs.has(id)) selfIDs.add(id);
    for (const [id, name] of namesIn(raw)) keep(names, id, name);
    for (const [id, url] of avatarsIn(raw)) keep(avatars, id, url);
    const own = selfAvatarIn(raw);
    if (own) keep(selfAvatars, own[0], own[1], 256);
  };
  const mine: MapOptions = { selfIDs, selfAddresses, names, avatars, selfAvatars };
  const now = opts.now ?? Date.now;

  // A big group's whole participant list (GET /v1/chats/{id}?maxParticipantCount=-1), for read_chat: only when the
  // chat's own list is cut short (hasMore) and a message on the page is from someone it leaves out whom the connector
  // has no picture for; then not again for those senders in that chat, and for a new one at most every
  // FULL_PARTICIPANTS_EVERY_MS; one read at a time per chat. What it brings is learned (names, pictures). Bounded: 512 chats.
  const fullLists = new Map<string, { at: number; looked: Set<string> }>();
  const fullReads = new Map<string, Promise<Record<string, any> | null>>();
  function wholeList(rawChat: Record<string, any>, rawMessages: readonly Record<string, any>[]): Promise<Record<string, any> | null> | null {
    if (rawChat.type !== "group" || rawChat.participants?.hasMore !== true || typeof rawChat.id !== "string") return null;
    const chatID: string = rawChat.id;
    const listed = new Set<unknown>(Array.isArray(rawChat.participants.items) ? rawChat.participants.items.map((u: unknown) => (isObj(u) ? u.id : undefined)) : []);
    const unknown = new Set<string>();
    for (const m of rawMessages) {
      const id = m.senderID;
      if (typeof id === "string" && m.isSender !== true && !selfIDs.has(id) && !listed.has(id) && !avatars.has(id)) unknown.add(id);
    }
    if (!unknown.size) return null;
    // A read of it on the way: this one waits for it too.
    const reading = fullReads.get(chatID);
    if (reading) return reading;
    const was = fullLists.get(chatID);
    if (![...unknown].some((id) => !was?.looked.has(id)) || (was && now() - was.at < FULL_PARTICIPANTS_EVERY_MS)) return null;
    const looked = was && was.looked.size < 4096 ? was.looked : new Set<string>();
    for (const id of unknown) looked.add(id);
    fullLists.delete(chatID);
    fullLists.set(chatID, { at: now(), looked });
    if (fullLists.size > 512) fullLists.delete(fullLists.keys().next().value!);
    const read = client
      .get(`${client.chatPath(chatID)}?maxParticipantCount=-1`, { signal: AbortSignal.timeout(30_000) })
      .then(
        (r) => {
          if (!r.ok || !isObj(r.body)) return null;
          learn(r.body);
          return r.body;
        },
        () => null,
      )
      .finally(() => fullReads.delete(chatID));
    fullReads.set(chatID, read);
    return read;
  }

  const chatsQuery = (q: Record<string, string | string[] | undefined>) => {
    const u = new URLSearchParams();
    for (const [k, v] of Object.entries(q)) for (const x of Array.isArray(v) ? v : v === undefined ? [] : [v]) u.append(k, x);
    return u;
  };

  const callOpts = (ctx: RequestContext): CallOptions => ({ signal: ctx.signal });
  // Previews Beeper sends with only who and when (a reaction, a photo, an unsent message): what they were, from the chat's history.
  const previews = createPreviewFiller({
    ...mine,
    late: opts.listsChanged,
    history: async (chatID, signal) => {
      const r = await client.get(client.chatPath(chatID, "messages"), { signal });
      if (!r.ok || !isObj(r.body) || !Array.isArray(r.body.items)) return null;
      for (const m of r.body.items) learn(m);
      return r.body.items;
    },
  });
  const allow = (items: WithAssets<unknown>[], n: number) => {
    if (!opts.assets) return;
    for (const it of items.slice(0, n)) for (const u of it.urls) opts.assets.add(u);
  };

  /** The Beeper part of list_chats: collected (not yet frame-fitted) chats with their asset URLs. Throws BeeperFailure and pager errors. */
  async function listChatsCollect(p: Partial<ActionParams<"list_chats">>, ctx: RequestContext = {}) {
    // GET /v1/chats returns ChatWithPreview; /v1/chats/search returns Chat without `preview`. The
    // primary inbox (with or without unreadOnly) is read from /v1/chats and filtered here, so the
    // default lists show the last message. Text queries, chat types and the other inboxes need search.
    const primary = p.inbox === "primary" && p.query === undefined && (p.type === undefined || p.type === "any");
    // Task #508: the chats the owner's list marks already read are left out here (keep), never asked of Beeper or hachi-bridged.
    const skip = skipRead(p.skipReadUpTo);
    // Task #508 (cloud-1): and the chats their own marks read (skipReadChats), likewise; never part of the scope (skip-read.ts).
    const chats = skipChats(p.skipReadChats);
    // The endpoint is part of the scope: a cursor from the other endpoint is not resumable here. So are the list marks (task #508).
    const scope = `list_chats\u0000${JSON.stringify([p.network?.toLowerCase() ?? null, p.accountIDs ?? null, p.unreadOnly ?? null, p.pinnedOnly ?? null, p.inbox ?? null, p.type ?? null, p.query ?? null])}${primary ? "\u0000chats" : ""}${skipScope(skip)}`;
    const cursor = cursorParam(p.cursor, scope);
    if (cursor === "bad") throw new BeeperFailure(makeError("BAD_PARAMS", "cursor is not from this list (other filters or another action)."));
    const limit = p.limit ?? 25;
    const search = !primary && (p.query !== undefined || p.inbox !== undefined || (p.type !== undefined && p.type !== "any") || p.unreadOnly === true);
    const unreadOnly = primary && p.unreadOnly === true;
    const network = p.network?.toLowerCase();
    // hachi-bridged lists the pins alone itself, complete (opts.bridged); Beeper has no such filter, and the pages are scanned
    // for them (keep, below). An older hachi-bridged ignores the parameter, as any it does not know: the same scan, whose
    // answer says it did not reach the end (hasMore, with a cursor that goes on) when the pins are further down than it looked.
    const pinFilter = p.pinnedOnly === true && opts.bridged === true;
    // Likewise the main inbox and its unread chats (task #508): hachi-bridged takes search's inbox and unreadOnly on /v1/chats
    // too, meaning what keep (below) does, so they come alone, paged by it, instead of every chat read to find them. Beeper is
    // never sent them; an older hachi-bridged ignores them, and keep filters its pages as ever.
    const inboxFilter = primary && opts.bridged === true;
    // Task #508 (HAC-231, review): a page bigger than a caller's (pageLimit: the cloud's walk of an agent's unread chats) asks
    // hachi-bridged for up to that many chats a call (it takes up to BRIDGED_CHATS_PER_CALL), not 50: one call for a page of 200
    // it filters itself. Beeper is asked 50 as ever. A page it does not filter (Beeper, an older hachi-bridged) goes on past a
    // caller's most only within WALK_PAGE_MORE_MS (collect's enough): the cloud waits only a few seconds for such a page.
    const big = limit > MAX_PAGE_LIMIT;
    const perCall = big && opts.bridged === true ? String(Math.min(limit, BRIDGED_CHATS_PER_CALL)) : "50";
    const fits = (c: any) =>
      (!network || String(c.network ?? "").toLowerCase() === network) &&
      (!p.pinnedOnly || c.isPinned === true) &&
      (!primary || (c.isArchived !== true && c.isLowPriority !== true)) &&
      (!unreadOnly || Number(c.unreadCount) > 0 || c.isMarkedUnread === true);
    // Task #508 (review of audit inbox-1): a chat its own mark left out (skipReadChats) counts as kept for when the page stops
    // (collect's enough), so a page with the marks stops at the chat app's page a page without them stops at, and only has
    // fewer chats (the room waits only a few seconds for its walk's pages). Past WALK_PAGE_MORE_MS, a caller's page too (an
    // agent's unread list): within it, the page goes on to fill itself with chats unread in HACHI.
    const markedOut = chats ? { also: (c: any) => fits(c) && listable(c, skip) && !listable(c, skip, chats) } : null;
    const enough = big ? { items: MAX_PAGE_LIMIT, ms: WALK_PAGE_MORE_MS, ...markedOut } : markedOut ? { items: limit, ms: WALK_PAGE_MORE_MS, ...markedOut } : null;
    const scanWith = (filtered: boolean) =>
      collect({
        cursor,
        limit,
        ...(enough ? { enough } : {}),
        fetchPage: async (b) => {
          const q = chatsQuery({
            limit: perCall,
            accountIDs: p.accountIDs,
            ...(search ? { query: p.query, inbox: p.inbox, type: p.type, unreadOnly: p.unreadOnly ? "true" : undefined } : {}),
            ...(filtered ? { inbox: "primary", unreadOnly: unreadOnly ? "true" : undefined } : {}),
            ...(pinFilter ? { pinnedOnly: "true" } : {}),
            ...(b ? { cursor: b, direction: "before" } : {}),
          });
          return beeperPage(must(await client.get(`/v1/chats${search ? "/search" : ""}?${q}`, callOpts(ctx))));
        },
        keep: (c) => fits(c) && listable(c, skip, chats),
        keyOf: (c) => String(c.id),
        // Beeper lists chats newest activity first: a scan cut short knows how far back it looked.
        timeOf: (c) => (typeof c.lastActivity === "string" ? Date.parse(c.lastActivity) : Number.NaN),
        ...scan,
        ...ctx,
      });
    // The chat a cursor from the newest page ends on may have left the filter since (read or archived, as an agent does with
    // the chats of an Unread page before it asks for the next one): the filtered list no longer has it to go on after, and the
    // cursor would expire. The whole list still has it, where it was: that scan goes on after it, as before the filter.
    const r = await scanWith(inboxFilter).catch((e) => {
      if (!inboxFilter || !(e instanceof CursorExpired)) throw e;
      return scanWith(false);
    });
    for (const c of r.items) learn(c);
    const mapped = r.items.map((c) => tracked(mapChat, c, mine)!);
    await previews.fill(mapped, ctx);
    return { r, mapped, scope };
  }

  async function list_chats(p: Partial<ActionParams<"list_chats">>, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"list_chats">>> {
    return guard(async () => {
      const { r, mapped, scope } = await listChatsCollect(p, ctx);
      const build = (n: number) => ({ ...finishPage(r, n, scope), items: mapped.slice(0, n).map((x) => x.value) as ChatSummary[] });
      const n = fitToFrame(mapped.length, build);
      if (mapped.length && n === 0) return err("TOO_LARGE", "A single chat is too large to send.");
      allow(mapped, n);
      return { ok: true, data: build(n) };
    });
  }

  /**
   * The Beeper part of unread_summary: every unread chat of the main inbox found within the scan budget, the previews of the
   * `shown` an answer can return filled. Task #508: without those its list marks (`skipReadUpTo`) already read.
   */
  async function unreadCollect(shown: number, ctx: RequestContext = {}, skipReadUpTo?: readonly ListReadMark[]) {
    const skip = skipRead(skipReadUpTo);
    // /v1/chats carries `preview` (the latest message); /v1/chats/search does not.
    // hachi-bridged takes search's inbox and unreadOnly on /v1/chats too (task #508), meaning what keep (below) does: there
    // the main inbox's unread chats come alone, paged by it, instead of every chat read to find them (a scan that, past
    // LIST_SCAN_MAX_PAGES pages or its time, left the older unread chats out). Beeper's /v1/chats has neither parameter and
    // is never sent them (opts.bridged, as pinnedOnly); an older hachi-bridged ignores them, and keep filters its pages as ever.
    const unreadOnly = opts.bridged === true ? { inbox: "primary", unreadOnly: "true" } : {};
    const r = await collect({
      cursor: null,
      limit: Number.MAX_SAFE_INTEGER,
      fetchPage: async (b) => beeperPage(must(await client.get(`/v1/chats?${chatsQuery({ limit: "50", ...unreadOnly, ...(b ? { cursor: b, direction: "before" } : {}) })}`, callOpts(ctx)))),
      // Beeper's inbox view: archived and low-priority chats are not "unread" for the owner.
      keep: (c) => (Number(c.unreadCount) > 0 || c.isMarkedUnread === true) && c.isArchived !== true && c.isLowPriority !== true && listable(c, skip),
      keyOf: (c) => String(c.id),
      ...scan,
      ...ctx,
    });
    for (const c of r.items) learn(c);
    const all = r.items.map((c) => tracked(mapChat, c, mine)!);
    // A bare preview is filled from its chat's history, a read each, and the answer waits up to 1.5 s for them: only for the
    // chats an answer can return (task #508 brings every unread chat, hundreds in a full inbox, and an answer shows `shown`
    // at most). Those are the first `shown` in this order (unread_summary) and the first `shown` newest first (sources.ts,
    // merged with mail by activityMs in a stable sort, so ties keep this order); in practice the same chats.
    const newest = [...all].sort((a, c) => activityMs(c.value) - activityMs(a.value));
    await previews.fill([...new Set([...all.slice(0, shown), ...newest.slice(0, shown)])], ctx);
    return { all, hasMore: r.hasMore };
  }

  async function unread_summary(p: Partial<ActionParams<"unread_summary">>, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"unread_summary">>> {
    return guard(async () => {
      const limit = p.limit ?? 50;
      const { all, hasMore } = await unreadCollect(limit, ctx, p.skipReadUpTo);
      const totalUnreadMessages = all.reduce((sum, c) => sum + c.value.unreadCount, 0);
      const build = (n: number) => ({
        totalUnreadChats: all.length,
        totalUnreadMessages: Math.min(totalUnreadMessages, 1_000_000_000),
        items: all.slice(0, n).map((x) => x.value) as ChatSummary[],
        truncated: n < all.length || hasMore,
      });
      const n = fitToFrame(Math.min(limit, all.length), build);
      allow(all, n);
      return { ok: true, data: build(n) };
    });
  }

  async function read_chat(p: ActionParams<"read_chat">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"read_chat">>> {
    return guard(async () => {
      const scope = `read_chat\u0000${p.chatID}`;
      const cursor = cursorParam(p.cursor, scope);
      if (cursor === "bad") return err("BAD_PARAMS", "cursor is not from this chat.");
      const base = client.chatPath(p.chatID, "messages");
      const wanted = p.limit ?? READ_CHAT_DEFAULT_LIMIT;
      // Task #508 (audit inbox-5): hachi-bridged's /messages takes `limit` (1 to 100, since its first version), so there the
      // first call asks for the page a caller wants: one local call, not two for the default 30 or three for the inbox's 50.
      // Never fewer than Beeper's 20, and a call after it (hidden messages left the page short) is 20 as ever. A cursor that
      // points into a page (k) reads that page whole: its message is then in it whatever size the page was read with (20
      // before this, a caller's other limit since), so nothing is repeated. Beeper's /messages has no such parameter,
      // answers 20 a call, and is never sent one (opts.bridged, as pinnedOnly).
      const firstSize = typeof cursor?.k === "string" ? BRIDGED_MESSAGES_PER_CALL : Math.min(BRIDGED_MESSAGES_PER_CALL, Math.max(BEEPER_MESSAGES_PAGE, wanted));
      const fetchPage = async (b: string | null, size = BEEPER_MESSAGES_PAGE) => {
        const q = chatsQuery({ ...(opts.bridged === true ? { limit: String(size) } : {}), ...(b ? { cursor: b, direction: "before" } : {}) }).toString();
        const page = beeperPage(must(await client.get(q ? `${base}?${q}` : base, callOpts(ctx))));
        // Page order is unspecified: walk newest first.
        return { ...page, items: [...page.items].sort(sortKeyDesc) };
      };
      // The chat and the first history page at once: one round trip to Beeper instead of two.
      const firstB = cursor?.b ?? null;
      let first: Promise<BeeperPage<any>> | null = fetchPage(firstB, firstSize);
      first.catch(() => {});
      const chatCall = client.get(client.chatPath(p.chatID), callOpts(ctx));
      const collected = collect({
        cursor,
        limit: wanted,
        fetchPage: (b) => {
          const f = first;
          first = null;
          return f && b === firstB ? f : fetchPage(b);
        },
        keep: (m) => mapMessage(m) !== null,
        keyOf: (m) => String(m.id),
        ...scan,
        ...ctx,
      });
      collected.catch(() => {});
      // The chat's own failure (NOT_FOUND for an unknown chat) is the answer, whatever the history did.
      const rawChat = must(await chatCall);
      learn(rawChat);
      const chatT = tracked(mapChat, rawChat, mine);
      if (!chatT) return err("CHAT_SERVICE_DOWN", "The chat service sent an unexpected chat.");
      const chat = chatT.value;
      const r = await collected;
      for (const m of r.items) learn(m);
      // A big group's senders it does not list: its whole list, if it comes in time (else it is there for the next read).
      let listed: unknown = rawChat;
      const whole = wholeList(rawChat, r.items);
      if (whole) {
        const wait = Math.min(FULL_PARTICIPANTS_WAIT_MS, ctx.deadline !== undefined ? Math.max(0, ctx.deadline - Date.now() - 500) : Number.POSITIVE_INFINITY);
        let timer: ReturnType<typeof setTimeout> | undefined;
        listed = (await Promise.race([whole, new Promise<null>((resolve) => (timer = setTimeout(() => resolve(null), wait)))])) ?? rawChat;
        clearTimeout(timer);
      }
      const people = chatPeople(listed);
      const newestFirst = r.items.map((m) => tracked(mapMessage, m, { ...mine, ...people })!);
      const build = (n: number) => ({ chat, ...finishPage(r, n, scope), items: newestFirst.slice(0, n).map((x) => x.value).reverse() as MessageItem[] });
      const n = fitToFrame(newestFirst.length, build);
      if (newestFirst.length && n === 0) return err("TOO_LARGE", "A single message is too large to send.");
      allow([chatT], 1);
      allow(newestFirst, n);
      return { ok: true, data: build(n) };
    });
  }

  async function draft_reply(p: ActionParams<"draft_reply">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"draft_reply">>> {
    return guard(async () => {
      const current = must(await client.get(client.chatPath(p.chatID), callOpts(ctx)));
      // Never clear or replace what the owner may be typing.
      if (isObj(current) && typeof current.draft?.text === "string" && current.draft.text.length > 0)
        return err("CONFLICT", "The chat already has a draft. J-Inbox never replaces it; ask the owner to send or clear it.");
      // An aborted signal (deadline passed during the GET) means the PATCH is never dispatched.
      must(await client.write("PATCH", client.chatPath(p.chatID), { draft: { text: p.text } }, callOpts(ctx)));
      return { ok: true, data: { chatID: p.chatID, draftSet: true as const } };
    });
  }

  async function draft_recipient_preview(p: ActionParams<"draft_recipient_preview">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"draft_recipient_preview">>> {
    const r = await client.get(client.chatPath(p.chatID), callOpts(ctx));
    return { ok: true, data: mapDraftChatRecipient(r.ok ? r.body : null, p.chatID) };
  }

  /** A file from the upload store, uploaded to Beeper for one message: the message's attachment, or why not. */
  async function beeperAttachment(id: string, ctx: RequestContext, files: UploadSource | undefined): Promise<Outcome<{ uploadID: string; fileName: string; mimeType: string }>> {
    if (!files) return err("NOT_SUPPORTED", "This connector cannot send files.");
    const f = files.read(id);
    const form = new FormData();
    form.set("file", new Blob([f.bytes as Uint8Array<ArrayBuffer>], { type: f.mimeType }), f.fileName);
    form.set("fileName", f.fileName);
    form.set("mimeType", f.mimeType);
    const up = await client.upload("/v1/assets/upload", form, callOpts(ctx));
    if (!up.ok) return fileRefused(up);
    const b = isObj(up.body) ? up.body : {};
    if (typeof b.error === "string" && b.error) return err("NOT_SUPPORTED", `The chat service could not take the file: ${sanitizeLine(b.error, 200)}.`);
    if (typeof b.uploadID !== "string" || !b.uploadID || b.uploadID.length > 512) return err("CHAT_SERVICE_DOWN", "The chat service took the file but sent no upload id.");
    return { ok: true, data: { uploadID: b.uploadID, fileName: f.fileName, mimeType: f.mimeType } };
  }

  /** `files`: the upload store attachmentId is read from (the router passes the dispatcher's). */
  async function send_message(p: ActionParams<"send_message">, ctx: RequestContext = {}, files: UploadSource | undefined = opts.uploads): Promise<Outcome<ActionResult<"send_message">>> {
    const run = () =>
      guard(async (): Promise<Outcome<ActionResult<"send_message">>> => {
        // A file goes to Beeper first (POST /v1/assets/upload), then the message names it (one per message).
        const file = p.attachmentId ? await beeperAttachment(p.attachmentId, ctx, files) : null;
        if (file && !file.ok) return file;
        const payload = { ...(p.text !== undefined ? { text: p.text } : {}), ...(p.replyToMessageID ? { replyToMessageID: p.replyToMessageID } : {}), ...(file ? { attachment: file.data } : {}) };
        const sent = await client.write("POST", client.chatPath(p.chatID, "messages"), payload, callOpts(ctx));
        // Not the file's fault, with one or without: said as hachi-bridged said it (PAUSED in the owner's words), never as a file refused.
        if (!sent.ok && sent.accountUnavailable) return unsent({ ok: false as const, error: sent.error });
        if (!sent.ok && file) return fileRefused(sent);
        const body = must(sent);
        const result = parseActionResult("send_message", { chatID: isObj(body) && typeof body.chatID === "string" ? body.chatID : p.chatID, pendingMessageID: isObj(body) ? body.pendingMessageID : undefined });
        // Beeper accepted the send but its answer is unreadable: the message may be out.
        if (p.attachmentId) files?.delete([p.attachmentId]);
        if (!result.ok) return err("UNKNOWN_OUTCOME", "The chat service accepted the message but its answer was unreadable. Check the chat before sending again.");
        return { ok: true, data: result.value };
      });
    if (!p.idempotencyKey) return run();
    const key = `send_message\u0000${p.chatID}\u0000${p.idempotencyKey}`;
    return (dedupe.run(key, run, { fingerprint: sendFingerprint([p.text, p.replyToMessageID ?? null], p.attachmentId) }) as Promise<Outcome<ActionResult<"send_message">>>).then((r) => withChatID(p.chatID, r)).catch(() =>
      err("INTERNAL", "The connector could not record this write, so it was not sent."),
    );
  }

  async function status(_p: Partial<ActionParams<"status">> = {}, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"status">>> {
    return guard(async () => {
      const base = { online: true, lastSeenAt: new Date().toISOString(), connectorVersion: opts.connectorVersion ?? null };
      // Three independent reads at once (one round trip); the answer is decided in the same order as before.
      const [info, acc, chatsCall] = await Promise.all([client.get("/v1/info", callOpts(ctx)), client.get("/v1/accounts", callOpts(ctx)), client.get(`/v1/chats?${chatsQuery({ limit: "50" })}`, callOpts(ctx))]);
      if (!info.ok && info.error.code !== "CHAT_SERVICE_UNAUTHORIZED") return { ok: true, data: { ...base, beeper: { reachable: false, version: null }, accounts: [], networks: [] } };
      const v = info.ok && isObj(info.body) && isObj(info.body.app) && typeof info.body.app.version === "string" ? sanitizeLine(info.body.app.version, 64) : "";
      const version = v || null;
      if (!acc.ok && acc.error.code === "CHAT_SERVICE_UNAUTHORIZED") return { ok: true, data: { ...base, beeper: { reachable: true, version, tokenValid: false }, accounts: [], networks: [] } };
      const rawAccounts = must(acc);
      const rawList: unknown[] = Array.isArray(rawAccounts) ? rawAccounts : isObj(rawAccounts) && Array.isArray(rawAccounts.items) ? rawAccounts.items : [];
      // Beeper's own account is neither a chat account to list nor a network to offer (chat-login.v1).
      const own = new Set(rawList.filter((a): a is Record<string, any> => isObj(a) && isBeeperOwnAccount(a) && typeof a.accountID === "string").map((a) => a.accountID as string));
      for (const a of rawList) learn(a);
      const accounts = rawList.filter((a) => !(isObj(a) && isBeeperOwnAccount(a))).map(mapAccount).filter((a: Account | null): a is Account => a !== null).slice(0, 50);
      const chats = beeperPage(must(chatsCall)).items;
      const data = { ...base, beeper: { reachable: true, version, tokenValid: true }, accounts, networks: connectedNetworks(accounts, chats, own) };
      const checked = parseActionResult("status", data);
      return checked.ok ? { ok: true, data: checked.value } : err("INTERNAL", "The chat service sent an unexpected status.");
    });
  }

  /** The Beeper part of search_messages: collected messages with their raw chats. Throws BeeperFailure and pager errors. */
  async function searchCollect(p: ActionParams<"search_messages">, ctx: RequestContext = {}) {
    const network = p.network?.toLowerCase();
    const scope = `search_messages\u0000${JSON.stringify([p.query, p.chatIDs ?? null, p.accountIDs ?? null, network ?? null, p.sender ?? null, p.dateAfter ?? null, p.dateBefore ?? null])}`;
    const cursor = cursorParam(p.cursor, scope);
    if (cursor === "bad") throw new BeeperFailure(makeError("BAD_PARAMS", "cursor is not from this search."));
    const rawChats = new Map<string, unknown>();
    const r = await collect({
      cursor,
      limit: p.limit ?? 20,
      fetchPage: async (b) => {
        const q = chatsQuery({
          query: p.query,
          chatIDs: p.chatIDs,
          accountIDs: p.accountIDs,
          sender: p.sender,
          dateAfter: p.dateAfter,
          dateBefore: p.dateBefore,
          limit: "20",
          ...(b ? { cursor: b, direction: "before" } : {}),
        });
        const body = must(await client.get(`/v1/messages/search?${q}`, callOpts(ctx)));
        const page = beeperPage(body);
        if (isObj(body) && isObj(body.chats)) for (const [id, c] of Object.entries(body.chats)) if (rawChats.size < 5000) rawChats.set(id, c);
        return page;
      },
      keep: (m) => {
        if (mapMessage(m) === null) return false;
        const c = rawChats.get(String(m.chatID));
        if (!c || mapChat(c) === null) return false;
        return !network || String((c as any).network ?? "").toLowerCase() === network;
      },
      keyOf: (m) => `${String(m.chatID)}\u0000${String(m.id)}`,
      ...scan,
      ...ctx,
    });
    for (const m of r.items) learn(m);
    const items = r.items.map((m) => tracked(mapMessage, m, { ...mine, ...chatPeople(rawChats.get(String(m.chatID))) })!);
    const chatsOf = new Map<string, WithAssets<ChatSummary>>();
    for (const m of items) if (!chatsOf.has(m.value.chatID)) chatsOf.set(m.value.chatID, tracked(mapChat, rawChats.get(m.value.chatID), mine)!);
    return { r, items, chatsOf, scope };
  }

  async function search_messages(p: ActionParams<"search_messages">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"search_messages">>> {
    return guard(async () => {
      const { r, items, chatsOf, scope } = await searchCollect(p, ctx);
      const firstChats = (n: number) => {
        const out: Record<string, ChatSummary> = {};
        for (const m of items.slice(0, n)) out[m.value.chatID] = chatsOf.get(m.value.chatID)!.value;
        return out;
      };
      const build = (n: number) => ({ ...finishPage(r, n, scope), items: items.slice(0, n).map((x) => x.value) as MessageItem[], chats: firstChats(n) });
      const n = fitToFrame(items.length, build);
      if (items.length && n === 0) return err("TOO_LARGE", "A single message is too large to send.");
      allow(items, n);
      allow(Object.keys(firstChats(n)).map((id) => chatsOf.get(id)!), Number.MAX_SAFE_INTEGER);
      return { ok: true, data: build(n) };
    });
  }

  async function react(p: ActionParams<"react">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"react">>> {
    const run = () =>
      guard(async (): Promise<Outcome<ActionResult<"react">>> => {
        if (p.remove) {
          must(await client.write("DELETE", client.chatPath(p.chatID, "messages", p.messageID, "reactions", p.reactionKey), undefined, callOpts(ctx)));
          return { ok: true, data: { chatID: p.chatID, messageID: p.messageID, reactionKey: p.reactionKey, removed: true as const } };
        }
        must(await client.write("POST", client.chatPath(p.chatID, "messages", p.messageID, "reactions"), { reactionKey: p.reactionKey }, callOpts(ctx)));
        return { ok: true, data: { chatID: p.chatID, messageID: p.messageID, reactionKey: p.reactionKey } };
      });
    if (!p.idempotencyKey) return run();
    const key = `react\u0000${p.chatID}\u0000${p.idempotencyKey}`;
    return (dedupe.run(key, run, { fingerprint: fingerprint([p.messageID, p.reactionKey, p.remove ? "remove" : "add"]) }) as Promise<Outcome<ActionResult<"react">>>).then((r) => withChatID(p.chatID, r)).catch(() =>
      err("INTERNAL", "The connector could not record this write, so it was not sent."),
    );
  }

  /**
   * hachi-bridged fetches a shared reel's or post's own media (its resolve-media), which can take a while: Instagram's
   * answer, then the video itself. The message then comes again through the ws as any change does; the answer says only
   * whether it now has a video.
   */
  async function resolve_media(p: ActionParams<"resolve_media">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"resolve_media">>> {
    return guard(async () => {
      const m = must(await client.write("POST", client.chatPath(p.chatID, "messages", p.messageID, "resolve-media"), undefined, { signal: ctx.signal, timeoutMs: RESOLVE_MEDIA_TIMEOUT_MS }));
      const video = isObj(m) && Array.isArray(m.attachments) && m.attachments.some((a: unknown) => isObj(a) && a.type === "video");
      return { ok: true, data: { chatID: p.chatID, messageID: p.messageID, video } };
    });
  }

  /**
   * hachi-bridged's reel-stream: a shared reel's playable link on Instagram's CDN, looked up with the owner's session
   * (nothing downloaded). The link is checked again here: https, on Instagram's or Facebook's CDN only.
   */
  async function reel_stream(p: ActionParams<"reel_stream">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"reel_stream">>> {
    return guard(async () => {
      const r = must(await client.write("POST", client.chatPath(p.chatID, "messages", p.messageID, "reel-stream"), undefined, callOpts(ctx)));
      const link = isObj(r) && typeof r.url === "string" ? cdnLink(r.url) : null;
      if (!link) return err("NOT_FOUND", "This message shares no reel to play.");
      const width = isObj(r) && Number.isInteger(r.width) && r.width > 0 ? { width: r.width as number } : {};
      const height = isObj(r) && Number.isInteger(r.height) && r.height > 0 ? { height: r.height as number } : {};
      const mime = isObj(r) && typeof r.mimeType === "string" && /^video\/[a-z0-9.+-]+$/.test(r.mimeType) ? { mimeType: r.mimeType } : {};
      const expiresAt = isObj(r) && typeof r.expiresAt === "string" && !Number.isNaN(Date.parse(r.expiresAt)) ? { expiresAt: new Date(r.expiresAt).toISOString() } : {};
      return { ok: true, data: { chatID: p.chatID, messageID: p.messageID, url: link, ...mime, ...width, ...height, ...expiresAt } };
    });
  }

  // Chats this connector marked unread lately (bounded), for an unarchive right after (the snooze's return).
  const recentUnread = new Map<string, number>();
  const noteUnread = (chatID: string) => {
    recentUnread.delete(chatID);
    recentUnread.set(chatID, Date.now());
    while (recentUnread.size > 500) recentUnread.delete(recentUnread.keys().next().value!);
  };

  /**
   * Real Beeper (WhatsApp, measured 2026-10-31) archives a chat about 0.5 s after it was marked
   * unread, so it would vanish from the inbox it was meant to stand out in. Watch the chat for a
   * short while and un-archive it once if Beeper did. Within the request's deadline; failures of
   * the watch never fail the action (the owner's change itself went through).
   */
  async function keepInInbox(chatID: string, ctx: RequestContext): Promise<void> {
    const windowMs = opts.unreadWatch?.windowMs ?? UNREAD_WATCH_MS;
    const every = Math.max(10, opts.unreadWatch?.everyMs ?? UNREAD_WATCH_EVERY_MS);
    const end = Math.min(Date.now() + windowMs, ctx.deadline !== undefined ? ctx.deadline - 2 * every : Number.POSITIVE_INFINITY);
    while (Date.now() + every <= end && !ctx.signal?.aborted) {
      await pause(every, ctx.signal);
      if (ctx.signal?.aborted) return;
      const r = await client.get(client.chatPath(chatID), callOpts(ctx));
      if (!r.ok) return;
      if (isObj(r.body) && r.body.isArchived === true) {
        await client.write("POST", client.chatPath(chatID, "archive"), { archived: false }, callOpts(ctx));
        return;
      }
    }
  }

  async function mark_read(p: Partial<ActionParams<"mark_read">> & { chatID: string }, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"mark_read">>> {
    return guard(async () => {
      const read = p.read !== false;
      // Unread: was the chat in the inbox? Only then is it kept there (an archived one stays archived).
      const before = read ? null : must(await client.get(client.chatPath(p.chatID), callOpts(ctx)));
      must(await client.write("POST", client.chatPath(p.chatID, read ? "read" : "unread"), p.messageID ? { messageID: p.messageID } : {}, callOpts(ctx)));
      if (!read) {
        noteUnread(p.chatID);
        if (!(isObj(before) && before.isArchived === true)) await keepInInbox(p.chatID, ctx);
      }
      return { ok: true, data: { chatID: p.chatID, read } };
    });
  }

  /** One page of GET /v1/chats as it is, mapped, previews included: what the To do tracker walks. Throws when Beeper cannot answer. */
  async function chatsPage(cursor: string | null, ctx: RequestContext = {}): Promise<{ items: ChatSummary[]; next: string | null }> {
    const page = beeperPage(must(await client.get(`/v1/chats?${chatsQuery({ limit: "50", ...(cursor ? { cursor, direction: "before" } : {}) })}`, callOpts(ctx))));
    for (const c of page.items) learn(c);
    return { items: page.items.map((c) => mapChat(c, mine)).filter((c): c is ChatSummary => c !== null), next: page.hasMore && page.items.length ? page.oldestCursor : null };
  }

  async function archive(p: Partial<ActionParams<"archive">> & { chatID: string }, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"archive">>> {
    return guard(async () => {
      const archived = p.archived !== false;
      must(await client.write("POST", client.chatPath(p.chatID, "archive"), { archived }, callOpts(ctx)));
      // Marked unread a moment ago (a snooze coming back: unread, then unarchive): Beeper's own
      // archive may still come. Watched after answering (its own short window, not the request's):
      // the caller's next step must not wait for it.
      const unreadAt = recentUnread.get(p.chatID);
      if (!archived && unreadAt !== undefined && Date.now() - unreadAt < RECENT_UNREAD_MS) void keepInInbox(p.chatID, {}).catch(() => {});
      else if (archived) recentUnread.delete(p.chatID);
      return { ok: true, data: { chatID: p.chatID, archived } };
    });
  }

  /**
   * hachi-bridged's pin (pin.v1): the owner pins a chat to the top of their lists, or unpins it. A flag kept by
   * hachi-bridged on this computer (the network is not told), sent again at once as a chat change, so inbox.db and
   * the pages' replicas follow. Beeper has no such route (it answers 404, NOT_FOUND): the hello says pin.v1 only on
   * hachi-bridged. The answer is the flag as the chat now has it.
   */
  async function pin_chat(p: ActionParams<"pin_chat">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"pin_chat">>> {
    return guard(async () => {
      const c = must(await client.write("POST", client.chatPath(p.chatID, "pin"), { pinned: p.pinned }, callOpts(ctx)));
      const pinned = isObj(c) && typeof c.isPinned === "boolean" ? c.isPinned : p.pinned;
      return { ok: true, data: { chatID: p.chatID, pinned } };
    });
  }

  /** Owner-only (the cloud refuses agents). Removes the account's bridge login, like Beeper's "Remove account". */
  async function remove_account(p: ActionParams<"remove_account">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"remove_account">>> {
    return guard(async () => {
      const enc = encodeURIComponent;
      const raw = must(await client.get(`/v1/accounts/${enc(p.accountID)}`, callOpts(ctx)));
      const acc = mapAccount(raw);
      const bridgeID = isObj(raw) && isObj(raw.bridge) && typeof raw.bridge.id === "string" ? raw.bridge.id : null;
      const loginID = isObj(raw) && typeof raw.loginID === "string" ? raw.loginID : null;
      if (!acc?.removable || !bridgeID || !loginID) return err("NOT_ALLOWED", "This account can't be removed from J-Inbox.");
      const login = must(await client.get(`/v1/bridges/${enc(bridgeID)}/logins/${enc(loginID)}`, callOpts(ctx)));
      const scopes: unknown[] = isObj(login) && Array.isArray(login.removeScopes) ? login.removeScopes : [];
      const scope = scopes.includes("all-devices") ? "all-devices" : scopes.includes("current-device") ? "current-device" : null;
      if (!scope) return err("NOT_ALLOWED", "This account can't be removed here.");
      const out = must(await client.write("POST", `/v1/bridges/${enc(bridgeID)}/logins/${enc(loginID)}/remove`, { scope }, callOpts(ctx)));
      const affected = isObj(out) && Array.isArray(out.affectedAccountIDs) ? out.affectedAccountIDs.filter((x: unknown): x is string => typeof x === "string" && x.length > 0 && x.length <= 256) : [];
      return { ok: true, data: { accountID: p.accountID, removed: true as const, scope, affectedAccountIDs: (affected.length ? affected : [p.accountID]).slice(0, 50) } };
    });
  }

  /** Task #121 (HAC-72): only the cloud sends it. Pauses or resumes the account's bridge login (kept signed in, disconnected). */
  async function set_account_paused(p: ActionParams<"set_account_paused">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"set_account_paused">>> {
    return guard(async () => {
      const enc = encodeURIComponent;
      const raw = must(await client.get(`/v1/accounts/${enc(p.accountID)}`, callOpts(ctx)));
      const bridgeID = isObj(raw) && isObj(raw.bridge) && typeof raw.bridge.id === "string" ? raw.bridge.id : null;
      const loginID = isObj(raw) && typeof raw.loginID === "string" ? raw.loginID : null;
      if (!bridgeID || !loginID) return err("NOT_ALLOWED", "This account can't be paused.");
      must(await client.write("POST", `/v1/bridges/${enc(bridgeID)}/logins/${enc(loginID)}/${p.paused ? "pause" : "resume"}`, {}, callOpts(ctx)));
      return { ok: true, data: { accountID: p.accountID, paused: p.paused } };
    });
  }

  return {
    status,
    list_chats,
    unread_summary,
    read_chat,
    search_messages,
    draft_reply,
    draft_recipient_preview,
    send_message,
    react,
    resolve_media,
    reel_stream,
    mark_read,
    archive,
    pin_chat,
    remove_account,
    set_account_paused,
    /** Building blocks for lists merged with other sources (sources.ts). They throw instead of answering. */
    internals: { listChatsCollect, unreadCollect, searchCollect, chatsPage, finishPage, toFailure },
  };
}

/** A thrown Beeper or pager failure as the error body a merged list reports for this source. */
export function toFailure(e: unknown): ErrorBody | null {
  if (e instanceof BeeperFailure) return e.body;
  if (e instanceof CursorTooLong) return makeError("TOO_LARGE", "The chat service's page cursor is too long to continue paging. Start again without a cursor or use a narrower filter.");
  if (e instanceof CursorExpired) return makeError("BAD_PARAMS", "The cursor expired because the list changed. Reload from the first page.");
  return null;
}

export type BeeperActions = ReturnType<typeof createActions>;
